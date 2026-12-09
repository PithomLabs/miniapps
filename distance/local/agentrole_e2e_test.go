package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapps/distance/core/digests"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

var e2eSeq int64

func e2eMK(t *testing.T, prefix string) string {
	t.Helper()
	e2eSeq++
	return fmt.Sprintf("%s_%s_%d", prefix, strings.ReplaceAll(t.Name(), "/", "_"), e2eSeq)
}

// e2eReport mirrors the agent's stdout report JSON (shape pinned by
// the entrypoint; decode only what this test asserts).
type e2eReport struct {
	RunID     string `json:"run_id"`
	Outcome   string `json:"outcome"`
	Reason    string `json:"reason"`
	Finished  bool   `json:"finished"`
	Turns     int    `json:"turns"`
	ToolCalls int    `json:"tool_calls"`
}

// TestLifecycleAgentRoleE2E proves the normal R3 startup path end
// to end with real processes and a real database: the serve
// launcher starts a Core server (agent API mounted), seeds one
// drainable run, launches ONE agent invocation through serve
// --role agent (no DSN in its environment — the DB-free property,
// enforced by stripping DISTANCE_DATABASE_URL), and the run
// converges to done with exactly one booking, one effect, one
// River job, and one receipt — all linked to the seeded
// conversation.
func TestLifecycleAgentRoleE2E(t *testing.T) {
	dsn := testDSNLifecycle(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, err := distancedb.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()
	s := store.New(pool)

	// Seed one drainable run (mirrors the API suite's
	// seed/activate/pin sequence — same stores, same digests).
	tn, ct, cv, rn := e2eSeedRun(t, ctx, s, pool)

	serveBin, agentBin := buildServe(t), buildAgent(t)
	ui := startRole(t, serveBin, dsn, RoleUI, testUIPort)
	core := startRole(t, serveBin, dsn, RoleCore, testCorePort)
	defer func() { _ = ui.Kill(); _ = core.Kill() }()
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	assertCoreAPIMounted(t, testCorePort, testUIPort)

	// Scripted model: one booking tool call, then final text.
	slot := fmt.Sprintf("room-a@%s", time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339))
	script := []map[string]any{
		{"text": "", "calls": []map[string]any{
			{"name": "book", "input": map[string]any{
				"slot": slot, "contact_ref": ct, "idempotency_key": "e2e-key-1",
			}},
		}, "tokens_in": 10, "tokens_out": 20, "stop": "tool_use"},
		{"text": "Booked.", "calls": []map[string]any{},
			"tokens_in": 5, "tokens_out": 5, "stop": "complete"},
	}
	raw, err := json.Marshal(script)
	if err != nil {
		t.Fatalf("script: %v", err)
	}
	scriptPath := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(scriptPath, raw, 0o600); err != nil {
		t.Fatalf("script write: %v", err)
	}

	// One agent invocation through the launcher. The child env
	// strips DISTANCE_DATABASE_URL: a DSN-requiring agent fails
	// here, not silently later.
	cmd := exec.CommandContext(ctx, serveBin,
		"--role", "agent",
		"--agent-bin", agentBin,
		"--core-url", fmt.Sprintf("http://127.0.0.1:%d", testCorePort),
		"--tenant", tn,
		"--bootstrap-env", "DISTANCE_AGENT_BOOTSTRAP",
		"--", "--model-script", scriptPath, "--max-turns", "5",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "DISTANCE_DATABASE_URL=") {
			continue
		}
		cmd.Env = append(cmd.Env, e)
	}
	cmd.Env = append(cmd.Env, "DISTANCE_AGENT_BOOTSTRAP="+testBootstrap)
	if err := cmd.Run(); err != nil {
		t.Fatalf("agent role exit: %v\nstderr: %s", err, stderr.String())
	}
	var rep e2eReport
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &rep); err != nil {
		t.Fatalf("report decode: %v\nstdout: %s", err, stdout.String())
	}
	if rep.RunID != rn || rep.Outcome != "done" || !rep.Finished {
		t.Fatalf("report = %+v, want run %s outcome done finished", rep, rn)
	}
	if rep.Turns < 1 || rep.ToolCalls != 1 {
		t.Fatalf("report = %+v, want >=1 turns and exactly 1 tool call", rep)
	}

	// Converged artifacts, all scoped to the seeded run/conv.
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_runs
		WHERE id = $1 AND tenant_id = $2`, rn, tn).Scan(&status); err != nil {
		t.Fatalf("run status: %v", err)
	}
	if status != "succeeded" {
		t.Fatalf("run status = %q, want succeeded", status)
	}
	count := func(q, arg string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q, arg).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM agent_turns WHERE run_id = $1`, rn); n < 1 {
		t.Fatalf("agent_turns = %d, want >= 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM turn_checkpoints WHERE run_id = $1`, rn); n < 1 {
		t.Fatalf("turn_checkpoints = %d, want >= 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM effects WHERE conversation_id = $1 AND kind = 'book'`, cv); n != 1 {
		t.Fatalf("book effects = %d, want exactly 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM bookings WHERE conversation_id = $1`, cv); n != 1 {
		t.Fatalf("bookings = %d, want exactly 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM audit_receipts WHERE id LIKE $1`, "rcp_"+rn+"%"); n != 1 {
		t.Fatalf("receipts = %d, want exactly 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM river_job WHERE args::text LIKE $1`, "%"+cv+"%"); n != 1 {
		t.Fatalf("river jobs = %d, want exactly 1", n)
	}
	// The completing turn posted usage (progress path ran).
	var usage string
	if err := pool.QueryRow(ctx, `SELECT usage::text FROM agent_runs
		WHERE id = $1 AND tenant_id = $2`, rn, tn).Scan(&usage); err != nil {
		t.Fatalf("run usage: %v", err)
	}
	if usage == "" || usage == "{}" {
		t.Fatalf("run usage = %q, want posted actuals", usage)
	}
}

// e2eSeedRun creates tenant/project/contact/conversation/run and
// moves the run to drainable state (active_agent + running +
// pinned corpus digests). Returns tenant, contact, conversation,
// run IDs.
func e2eSeedRun(t *testing.T, ctx context.Context, s *store.Store, p *pgxpool.Pool) (tn, ct, cv, rn string) {
	t.Helper()
	tn, pr, ct := e2eMK(t, "tn"), e2eMK(t, "pr"), e2eMK(t, "ct")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
		t.Fatal(err)
	}
	cv = e2eMK(t, "cv")
	if _, err := s.CreateConversation(ctx, tn, cv, pr, ct); err != nil {
		t.Fatal(err)
	}
	rn = e2eMK(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn, rn, cv, 0, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := s.WithTx(tx)
	if _, err := ts.LockConversation(ctx, tn, cv); err != nil {
		t.Fatal(err)
	}
	pol, kb, polRef, kbRef, ver, err := digests.DefaultPins()
	if err != nil {
		t.Fatal(err)
	}
	pins := store.DigestPins{Policy: pol, Knowledge: kb,
		PolicyRef: polRef, KnowledgeRef: kbRef,
		PolicyID: e2eMK(t, "pb"), KnowledgeID: e2eMK(t, "kp"), Version: ver}
	if err := ts.PinDefaultsAndSnapshot(ctx, tn, cv, rn, pins); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return tn, ct, cv, rn
}
