package local

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// TestLifecycleUIConversation proves the WP1 conversation path end
// to end with real processes and a real database: browser → UI →
// Core intake (pending run) → [WP2-gap step: running transition] →
// scripted agent (respond proposal) → page + SSE show both sides.
//
// The running transition below is the ONE documented shortcut:
// intake creates pending runs and the P4 dispatch worker (which
// marks running + wakes) is not yet wired into serve — WP2 wires
// it with the real Waker and this step disappears. Everything else
// in this drill is the real path (real UI relay, real intake
// attaching to the seeded funded demo conversation, real agent
// binary, real DB, UI env DSN-stripped).
func TestLifecycleUIConversation(t *testing.T) {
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
	demo, err := seed.SeedDemo(ctx, pool)
	if err != nil {
		t.Fatalf("demo seed: %v", err)
	}
	s := store.New(pool)

	serveBin, agentBin := buildServe(t), buildAgent(t)
	uiP := startRole(t, serveBin, dsn, RoleUI, testUIPort)
	core := startRole(t, serveBin, dsn, RoleCore, testCorePort)
	defer func() { _ = uiP.Kill(); _ = core.Kill() }()
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	uiBase := fmt.Sprintf("http://127.0.0.1:%d", testUIPort)

	// Browser: visit (mint session), send first message.
	jar := &cookieJar{}
	page := browserGet(t, jar, uiBase+"/")
	if !strings.Contains(page, "Reference Miniapp") {
		t.Fatalf("page missing title")
	}
	msgsBefore, err := s.ListMessages(ctx, demo.Tenant, seed.DemoConvID)
	if err != nil {
		t.Fatal(err)
	}
	runsBefore, err := s.ListAgentRunsByConversation(ctx, demo.Tenant, seed.DemoConvID)
	if err != nil {
		t.Fatal(err)
	}
	// Resume cursor just after pre-drill history (shared-DB safe:
	// only this drill's rows stream below).
	cursor := "m="
	if len(msgsBefore) > 0 {
		last := msgsBefore[len(msgsBefore)-1]
		cursor += last.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID
	} else {
		cursor += "|"
	}
	cursor += ";r="
	if len(runsBefore) > 0 {
		last := runsBefore[len(runsBefore)-1]
		cursor += last.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID
	} else {
		cursor += "|"
	}
	acc := browserSend(t, jar, uiBase+"/send", "", "do i need an appointment?")
	cv, _ := acc["conversation_id"].(string)
	msgID, _ := acc["message_id"].(string)
	runID, _ := acc["run_id"].(string)
	if cv == "" || msgID == "" || runID == "" || acc["dispatched"] != true {
		t.Fatalf("acceptance: %+v", acc)
	}
	if cv != seed.DemoConvID {
		t.Fatalf("intake forked %s instead of attaching to demo conv", cv)
	}
	// Durable truth: message + pending run + funded run ledger
	// (demo conv remainder — the agent must not budget-pause).
	msg, err := s.GetMessage(ctx, demo.Tenant, msgID)
	if err != nil || msg.Body != "do i need an appointment?" || msg.Direction != store.MsgIn {
		t.Fatalf("message: %+v %v", msg, err)
	}
	rn, err := s.GetAgentRun(ctx, demo.Tenant, runID)
	if err != nil || rn.Status != store.RunPending {
		t.Fatalf("run: %+v %v", rn, err)
	}
	lg, err := s.GetLedger(ctx, demo.Tenant, "lg_run_"+runID)
	if err != nil || lg.CapMinor != seed.DemoLedgerCap {
		t.Fatalf("run ledger: %+v %v", lg, err)
	}
	// [WP2-gap step] dispatch worker's exact running effect.
	if err := s.UpdateAgentRun(ctx, demo.Tenant, runID, store.RunRunning, nil, ""); err != nil {
		t.Fatalf("running flip: %v", err)
	}

	// Scripted agent: one respond call, then final text.
	script := []map[string]any{
		{"text": "", "calls": []map[string]any{
			{"name": "respond", "input": map[string]any{
				"channel": "web", "body": "Yes — I can book one for you.",
				"idempotency_key": "ui-e2e-r1",
			}},
		}, "tokens_in": 10, "tokens_out": 20, "stop": "tool_use"},
		{"text": "done.", "calls": []map[string]any{},
			"tokens_in": 5, "tokens_out": 5, "stop": "complete"},
	}
	raw, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(scriptPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, serveBin,
		"--role", "agent",
		"--agent-bin", agentBin,
		"--core-url", fmt.Sprintf("http://127.0.0.1:%d", testCorePort),
		"--tenant", demo.Tenant,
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
	// Converged: run succeeded, proposal message durable (exactly
	// two rows added this drill: the user message + the proposal).
	rn2, err := s.GetAgentRun(ctx, demo.Tenant, runID)
	if err != nil || rn2.Status != "succeeded" {
		t.Fatalf("run status: %+v %v", rn2, err)
	}
	msgsAfter, err := s.ListMessages(ctx, demo.Tenant, cv)
	if err != nil || len(msgsAfter) != len(msgsBefore)+2 {
		t.Fatalf("messages: %d (was %d)", len(msgsAfter), len(msgsBefore))
	}
	last := msgsAfter[len(msgsAfter)-1]
	if last.Direction != store.MsgOut || last.ProposalRef == nil ||
		last.Body != "Yes — I can book one for you." {
		t.Fatalf("proposal message: %+v", last)
	}
	// Page shows both sides; the event stream replays them.
	page2 := browserGet(t, jar, uiBase+"/")
	if !strings.Contains(page2, "do i need an appointment?") ||
		!strings.Contains(page2, "Yes — I can book one for you.") {
		t.Fatalf("page missing conversation sides")
	}
	got := browserEvents(t, jar, uiBase+"/events?conv="+cv+"&cursor="+cursor, 3)
	var sawIn, sawOut, sawDone bool
	for _, line := range got {
		if strings.Contains(line, "do i need an appointment?") {
			sawIn = true
		}
		if strings.Contains(line, "Yes — I can book one for you.") {
			sawOut = true
		}
		if strings.Contains(line, `"status":"succeeded"`) {
			sawDone = true
		}
	}
	if !sawIn || !sawOut || !sawDone {
		t.Fatalf("stream missing events: %q", got)
	}
}

// cookieJar is a minimal test cookie store (no publicsuffix, no
// expiry — the drill server is one origin).
type cookieJar struct {
	cookies []*http.Cookie
}

func (j *cookieJar) store(resp *http.Response) {
	for _, c := range resp.Cookies() {
		found := false
		for i, old := range j.cookies {
			if old.Name == c.Name {
				j.cookies[i] = c
				found = true
			}
		}
		if !found {
			j.cookies = append(j.cookies, c)
		}
	}
}

func (j *cookieJar) apply(req *http.Request) {
	for _, c := range j.cookies {
		req.AddCookie(c)
	}
}

func (j *cookieJar) csrf() string {
	for _, c := range j.cookies {
		if c.Name == "csrf" {
			return c.Value
		}
	}
	return ""
}

// browserGet GETs a page, storing cookies.
func browserGet(t *testing.T, jar *cookieJar, url string) string {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	jar.apply(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	jar.store(resp)
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: %d", url, resp.StatusCode)
	}
	return string(raw)
}

// browserSend POSTs /send with the CSRF header, storing cookies.
func browserSend(t *testing.T, jar *cookieJar, url, conv, body string) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"conversation_id": conv, "body": body})
	req, err := http.NewRequest("POST", url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	jar.apply(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", jar.csrf())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	jar.store(resp)
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 {
		t.Fatalf("POST %s: %d %+v", url, resp.StatusCode, out)
	}
	return out
}

// browserEvents reads data lines until n arrive (then closes).
func browserEvents(t *testing.T, jar *cookieJar, url string, n int) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	jar.apply(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			out = append(out, d)
			if len(out) == n {
				return out
			}
		}
	}
	t.Fatalf("stream ended after %d/%d data lines", len(out), n)
	return nil
}
