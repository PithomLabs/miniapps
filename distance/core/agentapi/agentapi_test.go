package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/PithomLabs/miniapps/distance/core/adapters"
	"github.com/PithomLabs/miniapps/distance/core/digests"
	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
	fakecalendar "github.com/PithomLabs/miniapps/distance/fakes/calendar"
)

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
)

// testPool migrates once per package run (db.Migrate covers SQL +
// River + Kernel) and shares the pool; tests isolate by tenant.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := db.Migrate(ctx, dsn); err != nil {
			poolErr = err
			return
		}
		pool, poolErr = pgxpool.New(ctx, dsn)
	})
	if poolErr != nil {
		t.Fatalf("pool: %v", poolErr)
	}
	return pool
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

var mkSeq int64

// mk mints unique test IDs (tenant-safe: no shared-PK collisions).
func mk(t *testing.T, prefix string) string {
	t.Helper()
	mkSeq++
	return fmt.Sprintf("%s_%s_%d", prefix, strings.ReplaceAll(t.Name(), "/", "_"), mkSeq)
}

var testBootstrap = []byte("test-bootstrap-credential-32bytes!")

// testServer builds the API with a seeded availability fixture.
func testServer(t *testing.T, p *pgxpool.Pool, ttl time.Duration) (*Server, *FakeAvailability) {
	t.Helper()
	client, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	avail := NewFakeAvailability(nil)
	srv, err := New(Config{
		Pool: p, River: client, BootstrapToken: testBootstrap,
		Avail: avail, ClaimTTL: ttl, MsgCap: 100, MaxBody: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv, avail
}

// seedRun creates tenant/project/contact/conversation/run fixtures
// and returns IDs (conversation left in created state; callers
// transition as needed).
func seedRun(t *testing.T, s *store.Store, p *pgxpool.Pool) (tn, pr, ct, cv, rn string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct = mk(t, "tn"), mk(t, "pr"), mk(t, "ct")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
		t.Fatal(err)
	}
	cv = mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tn, cv, pr, ct); err != nil {
		t.Fatal(err)
	}
	rn = mk(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn, rn, cv, 0, nil); err != nil {
		t.Fatal(err)
	}
	return tn, pr, ct, cv, rn
}

// activateRun moves a seeded run to drainable state (active_agent
// conv + running run + pinned digests).
func activateRun(t *testing.T, s *store.Store, p *pgxpool.Pool, tn, cv, rn string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SnapshotRunDigests(ctx, tn, rn, "pol-test", "kb-test"); err != nil {
		t.Fatal(err)
	}
}

// doPost JSON-encodes body (nil sends empty), sets bearer, and runs
// the handler, returning status + decoded JSON map.
func doPost(t *testing.T, h http.Handler, url, bearer string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, url, &buf)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func doGet(t *testing.T, h http.Handler, url, bearer string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// pinDefaults pins a conversation to the versioned corpus defaults
// and snapshots one run (mirrors the intake path incl. pack rows).
func pinDefaults(t *testing.T, p *pgxpool.Pool, s *store.Store, tn, cv, rn string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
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
	polID := mk(t, "pb")
	kbID := mk(t, "kp")
	pins := store.DigestPins{Policy: pol, Knowledge: kb,
		PolicyRef: polRef, KnowledgeRef: kbRef,
		PolicyID: polID, KnowledgeID: kbID, Version: ver}
	if err := ts.PinDefaultsAndSnapshot(ctx, tn, cv, rn, pins); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// drain claims one run through the API and returns run + token.
func drain(t *testing.T, h http.Handler, tn string) (string, string) {
	t.Helper()
	code, out := doPost(t, h, "/v1/drain", string(testBootstrap),
		map[string]any{"tenant": tn, "claimed_by": "t-agent"})
	if code != 200 {
		t.Fatalf("drain: %d %+v", code, out)
	}
	run, _ := out["run_id"].(string)
	tok, _ := out["token"].(string)
	if run == "" || len(tok) != 80 {
		t.Fatalf("drain shape: %+v", out)
	}
	return run, tok
}

// mkEnvelope builds a valid v1 envelope for (run, tool call).
func TestDrainHappy(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	tn, _, _, cv, rn := seedRun(t, s, p)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	pinDefaults(t, p, s, tn, cv, rn)
	_, kb, err := digests.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	code, out := doPost(t, srv.Routes(), "/v1/drain", string(testBootstrap),
		map[string]any{"tenant": tn, "claimed_by": "t-agent"})
	if code != 200 {
		t.Fatalf("drain: %d %+v", code, out)
	}
	if out["run_id"] != rn || out["epoch"] != float64(1) {
		t.Fatalf("drain shape: %+v", out)
	}
	tok, _ := out["token"].(string)
	if len(tok) != 80 {
		t.Fatalf("token shape: %q", tok)
	}
	cx, _ := out["context"].(map[string]any)
	kn, _ := cx["knowledge"].(map[string]any)
	if kn["digest"] != kb || kn["content"] == "" {
		t.Fatalf("knowledge not served verified: %+v", cx["knowledge"])
	}

	// Second drain finds nothing (sole run claimed).
	if code, _ := doPost(t, srv.Routes(), "/v1/drain", string(testBootstrap),
		map[string]any{"tenant": tn}); code != 404 {
		t.Fatalf("second drain: %d (want 404)", code)
	}
}

func TestContextServesCheckpoint(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	in := map[string]any{"slot": "s", "contact_ref": "c", "idempotency_key": "k"}
	openTurn(t, h, base, tok, "ctx-key-1", map[string]any{"plan": "p"}, []map[string]any{{"tool": "book", "input": in}})
	code, out := doGet(t, h, base+"/context", tok)
	if code != 200 {
		t.Fatalf("context: %d", code)
	}
	cv2, _ := out["conversation"].(map[string]any)
	if cv2["project_id"] == "" || cv2["id"] == "" {
		t.Fatalf("conversation: %+v", out["conversation"])
	}
	cp, _ := out["checkpoint"].([]any)
	if len(cp) != 1 {
		t.Fatalf("checkpoint: %+v", out["checkpoint"])
	}
	row, _ := cp[0].(map[string]any)
	if row["attempt_key"] != "ctx-key-1" || row["tool_call_id"] == "" || row["tool"] != "book" {
		t.Fatalf("row: %+v", row)
	}
	if row["input"] == "" || row["intent"] == "" || row["turn_seq"] != float64(1) {
		t.Fatalf("row content: %+v", row)
	}
	_ = srv
}

func TestDrainAuth(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	h := srv.Routes()
	for name, bearer := range map[string]string{
		"missing": "",
		"wrong":   "wrong-bootstrap-credential-00xy!",
		"short":   "short",
	} {
		if code, _ := doPost(t, h, "/v1/drain", bearer,
			map[string]any{"tenant": "tn"}); code != 401 {
			t.Fatalf("%s: %d (want 401)", name, code)
		}
	}
}

func TestDrainEligibility(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	ctx, cancel := ctxTest()
	defer cancel()
	drainAs := func(tn string) int {
		code, _ := doPost(t, h, "/v1/drain", string(testBootstrap),
			map[string]any{"tenant": tn})
		return code
	}
	// Pending (pre-gate): never drained.
	tn, _, _, cv, _ := seedRun(t, s, p)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if code := drainAs(tn); code != 404 {
		t.Fatalf("pending: %d (want 404)", code)
	}
	// Stale generation: never drained.
	tn2, _, _, cv2, rn2 := seedRun(t, s, p)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent', generation = 1
		WHERE id = $1 AND tenant_id = $2`, cv2, tn2); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn2, rn2, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SnapshotRunDigests(ctx, tn2, rn2, "p", "k"); err != nil {
		t.Fatal(err)
	}
	if code := drainAs(tn2); code != 404 {
		t.Fatalf("stale: %d (want 404)", code)
	}
	// Inactive conversation: never drained.
	tn3, _, _, _, rn3 := seedRun(t, s, p)
	if err := s.UpdateAgentRun(ctx, tn3, rn3, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SnapshotRunDigests(ctx, tn3, rn3, "p", "k"); err != nil {
		t.Fatal(err)
	}
	if code := drainAs(tn3); code != 404 {
		t.Fatalf("created-state: %d (want 404)", code)
	}
}

func TestClaimFencing(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, cv, rn := seedRun(t, s, p)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	pinDefaults(t, p, s, tn, cv, rn)
	run, tok := drain(t, h, tn)
	url := "/v1/t/" + tn + "/runs/" + run + "/context"
	if code, _ := doGet(t, h, url, tok); code != 200 {
		t.Fatalf("valid: %d", code)
	}
	// Well-formed but wrong rand: uniform 403 (no oracle).
	badTok := "0000000000000001" + strings.Repeat("ab", 32)
	if code, _ := doGet(t, h, url, badTok); code != 403 {
		t.Fatalf("bad token: %d (want 403)", code)
	}
	// Malformed shapes: 401 (negative/zero epoch, non-hex, short).
	for name, tok := range map[string]string{
		"epoch0": "0000000000000000" + strings.Repeat("ab", 32),
		"neg":    strings.Repeat("ab", 40),
		"nonhex": strings.Repeat("zz", 40),
		"short":  "abcd",
	} {
		if code, _ := doGet(t, h, url, tok); code != 401 {
			t.Fatalf("%s: %d (want 401)", name, code)
		}
	}
	tnB, _, _, _, _ := seedRun(t, s, p)
	badTenantURL := "/v1/t/" + tnB + "/runs/" + run + "/context"
	if code, _ := doGet(t, h, badTenantURL, tok); code != 403 {
		t.Fatalf("cross-tenant: %d (want 403)", code)
	}
	if code, _ := doGet(t, h, url, ""); code != 401 {
		t.Fatalf("missing: %d (want 401)", code)
	}
}

func TestTakeoverFencing(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv, rn := seedRun(t, s, p)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	pinDefaults(t, p, s, tn, cv, rn)
	run, tok := drain(t, h, tn)
	base := "/v1/t/" + tn + "/runs/" + run
	// Human takeover mid-claim.
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1, state = 'active_human'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	// Fenced everywhere it matters; history appends still land.
	if code, _ := doGet(t, h, base+"/context", tok); code != 403 {
		t.Fatalf("context post-takeover: %d (want 403)", code)
	}
	if code, _ := doPost(t, h, base+"/turns", tok, map[string]any{
		"attempt_key": "a", "intent": map[string]any{}, "model_ref": "m"}); code != 403 {
		t.Fatalf("turns post-takeover: %d (want 403)", code)
	}
	if code, _ := doPost(t, h, base+"/heartbeat", tok, nil); code != 403 {
		t.Fatalf("heartbeat post-takeover: %d (want 403 = stop signal)", code)
	}
	if code, _ := doPost(t, h, base+"/events", tok, map[string]any{
		"event_id": "e1", "kind": "note", "payload": map[string]any{}}); code != 200 {
		t.Fatalf("history event post-takeover: %d (want 200 recorded)", code)
	}
	// ...but recorded history enables nothing: proposals stay fenced
	// and no business rows appear (asserted in proposal tests; here
	// the run row itself is untouched).
	got, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil || got.Status != store.RunRunning {
		t.Fatalf("run moved: %+v %v", got, err)
	}
}

func TestClaimExpiry(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, 50*time.Millisecond)
	s := store.New(p)
	h := srv.Routes()
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv, rn := seedRun(t, s, p)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	pinDefaults(t, p, s, tn, cv, rn)
	run, tok := drain(t, h, tn)
	time.Sleep(150 * time.Millisecond)
	url := "/v1/t/" + tn + "/runs/" + run + "/context"
	if code, _ := doGet(t, h, url, tok); code != 403 {
		t.Fatalf("expired: %d (want 403)", code)
	}
	// Reclaim issues epoch 2; the old token stays dead.
	run2, tok2 := drain(t, h, tn)
	if run2 != run {
		t.Fatalf("reclaim drifted: %s vs %s", run2, run)
	}
	if code, _ := doGet(t, h, url, tok); code != 403 {
		t.Fatalf("old token post-reclaim: %d (want 403)", code)
	}
	if code, _ := doGet(t, h, url, tok2); code != 200 {
		t.Fatalf("new token: %d (want 200)", code)
	}
}

func mkEnvelope(t *testing.T, tn string, run, conv, tc string, gen int, tool v1.Tool, input any, key, pol, kb string, expiry time.Time) []byte {
	t.Helper()
	in, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	// Budget envelope: the agent asserts remaining turns + wall
	// (shape-validated here; ENFORCEMENT against the run snapshot
	// is D-P5-07's budgets card, not D-P5-02).
	raw, err := json.Marshal(map[string]any{
		"contract": "distance-agent-runtime/v1", "tenant": tn,
		"project": "p", "conversation_id": conv, "run_id": run,
		"generation": gen, "tool_call_id": tc, "idempotency_key": key,
		"expires_at": expiry.UTC().Format(time.RFC3339),
		"budget_remaining": map[string]any{"turns": 9,
			"wall_deadline": expiry.UTC().Format(time.RFC3339)},
		"digests": map[string]any{"knowledge": kb, "policy": pol},
		"tool":    string(tool), "input": json.RawMessage(in),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// setupClaimed seeds a running, pinned run and claims it through the
// API; returns tenant, contact, conversation, run, token.
func setupClaimed(t *testing.T, s *store.Store, p *pgxpool.Pool, h http.Handler) (tn, ct, cv, rn, tok string) {
	t.Helper()
	tn, _, ct, cv, rn = seedRun(t, s, p)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	pinDefaults(t, p, s, tn, cv, rn)
	run, tok := drain(t, h, tn)
	if run != rn {
		t.Fatalf("drained %s, seeded %s", run, rn)
	}
	return tn, ct, cv, rn, tok
}

// openTurn opens one turn and returns turn_seq + the first assigned
// tool-call ID.
func openTurn(t *testing.T, h http.Handler, base, tok, key string, intent map[string]any, calls []map[string]any) (int64, string) {
	t.Helper()
	code, out := doPost(t, h, base+"/turns", tok, map[string]any{
		"attempt_key": key, "intent": intent, "model_ref": "m1", "calls": calls})
	if code != 200 {
		t.Fatalf("open turn: %d %+v", code, out)
	}
	seq, _ := out["turn_seq"].(float64)
	as, _ := out["assignments"].([]any)
	if len(as) == 0 {
		t.Fatalf("no assignments: %+v", out)
	}
	a0, _ := as[0].(map[string]any)
	tc, _ := a0["tool_call_id"].(string)
	if tc == "" {
		t.Fatalf("empty tool_call_id: %+v", out)
	}
	return int64(seq), tc
}

// expireClaim forces the run's claim into the past (kill simulation
// without sleeping).
func expireClaim(t *testing.T, p *pgxpool.Pool, rn string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := p.Exec(ctx, `UPDATE agent_claims SET expires_at = now() - interval '1 minute'
		WHERE run_id = $1`, rn); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, p *pgxpool.Pool, q string, args ...any) int64 {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	var n int64
	if err := p.QueryRow(ctx, q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTurnLifecycle(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	slot := "room@" + time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339)
	intent := map[string]any{"plan": "book it"}
	calls := []map[string]any{{"tool": "book",
		"input": map[string]any{"slot": slot, "contact_ref": "ct"}}}
	seq, tc := openTurn(t, h, base, tok, "k1", intent, calls)
	if seq != 1 {
		t.Fatalf("seq = %d (want 1)", seq)
	}
	// Identical resubmit converges on the same checkpoint.
	seq2, tc2 := openTurn(t, h, base, tok, "k1", intent, calls)
	if seq2 != seq || tc2 != tc {
		t.Fatalf("resubmit drifted: %d/%s vs %d/%s", seq2, tc2, seq, tc)
	}
	// Same key, different intent or calls: conflict, original kept.
	if code, _ := doPost(t, h, base+"/turns", tok, map[string]any{
		"attempt_key": "k1", "intent": map[string]any{"plan": "other"},
		"model_ref": "m1", "calls": calls}); code != 409 {
		t.Fatalf("intent conflict: %d (want 409)", code)
	}
	other := []map[string]any{{"tool": "book",
		"input": map[string]any{"slot": slot, "contact_ref": "zz"}}}
	if code, _ := doPost(t, h, base+"/turns", tok, map[string]any{
		"attempt_key": "k1", "intent": intent,
		"model_ref": "m1", "calls": other}); code != 409 {
		t.Fatalf("calls conflict: %d (want 409)", code)
	}
	// Malformed opens fail closed.
	for name, body := range map[string]any{
		"no key":   map[string]any{"intent": intent, "model_ref": "m1"},
		"no model": map[string]any{"attempt_key": "k9", "intent": intent},
		"bad tool": map[string]any{"attempt_key": "k9", "intent": intent,
			"model_ref": "m1", "calls": []map[string]any{{"tool": "nuke", "input": map[string]any{}}}},
		"bad input": map[string]any{"attempt_key": "k9", "intent": intent,
			"model_ref": "m1", "calls": []map[string]any{{"tool": "book", "input": "nope"}}},
	} {
		if code, _ := doPost(t, h, base+"/turns", tok, body); code != 400 {
			t.Fatalf("%s: %d (want 400)", name, code)
		}
	}
	// Original checkpoint intact after all conflicts.
	ctx, cancel := ctxTest()
	defer cancel()
	cp, err := s.GetToolCheckpoint(ctx, tn, rn, tc)
	if err != nil || cp.Tool != "book" {
		t.Fatalf("checkpoint lost: %+v %v", cp, err)
	}
}

func TestTurnReclaimRecovery(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	intent := map[string]any{"plan": "p"}
	calls := []map[string]any{{"tool": "escalate",
		"input": map[string]any{"reason": "why"}}}
	seq, tc := openTurn(t, h, base, tok, "rk", intent, calls)
	// Record one completed outcome, then "kill" the agent.
	if code, _ := doPost(t, h, base+"/tool-results", tok, map[string]any{
		"tool_call_id": tc, "outcome": "ok", "receipt_id": "r1"}); code != 200 {
		t.Fatalf("record: %d", code)
	}
	expireClaim(t, p, rn)
	_, tok2 := drain(t, h, tn)
	// Replacement replays the same attempt key: recovers the SAME
	// turn + assignments instead of minting a new turn.
	seq2, tc2 := openTurn(t, h, base, tok2, "rk", intent, calls)
	if seq2 != seq || tc2 != tc {
		t.Fatalf("reclaim drifted: %d/%s vs %d/%s", seq2, tc2, seq, tc)
	}
	// Conflicting content for the recorded identity is refused.
	if code, _ := doPost(t, h, base+"/turns", tok2, map[string]any{
		"attempt_key": "rk", "intent": map[string]any{"plan": "changed"},
		"model_ref": "m1", "calls": calls}); code != 409 {
		t.Fatalf("reclaim conflict: %d (want 409)", code)
	}
	// Completed outcome survived the reclaim.
	if code, out := doPost(t, h, base+"/tool-results", tok2, map[string]any{
		"tool_call_id": tc, "outcome": "ok", "receipt_id": "r1"}); code != 200 || out["applied"] != false {
		t.Fatalf("outcome lost: %d %+v", code, out)
	}
}

func TestHeartbeatRenew(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	ctx, cancel := ctxTest()
	defer cancel()
	before, err := s.GetClaim(ctx, tn, rn)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	code, out := doPost(t, h, "/v1/t/"+tn+"/runs/"+rn+"/heartbeat", tok, nil)
	if code != 200 {
		t.Fatalf("heartbeat: %d %+v", code, out)
	}
	after, err := s.GetClaim(ctx, tn, rn)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ExpiresAt.After(before.ExpiresAt) {
		t.Fatalf("no renewal: %v -> %v", before.ExpiresAt, after.ExpiresAt)
	}
	if after.Epoch != before.Epoch {
		t.Fatalf("epoch moved on renew: %d -> %d", before.Epoch, after.Epoch)
	}
	// Expired heartbeat is the stop signal.
	expireClaim(t, p, rn)
	if code, _ := doPost(t, h, "/v1/t/"+tn+"/runs/"+rn+"/heartbeat", tok, nil); code != 403 {
		t.Fatalf("expired heartbeat: %d (want 403)", code)
	}
}

func TestProgress(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	ctx, cancel := ctxTest()
	defer cancel()
	before, _ := s.GetClaim(ctx, tn, rn)
	time.Sleep(1100 * time.Millisecond)
	usage := map[string]any{"model_calls": 3, "input_tokens": 100,
		"output_tokens": 50, "tool_calls": 1, "usd_micro": 7}
	code, _ := doPost(t, h, "/v1/t/"+tn+"/runs/"+rn+"/progress", tok, usage)
	if code != 200 {
		t.Fatalf("progress: %d", code)
	}
	after, _ := s.GetClaim(ctx, tn, rn)
	if !after.ExpiresAt.After(before.ExpiresAt) {
		t.Fatal("progress did not renew the claim")
	}
	got, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(got.Usage, &recorded); err != nil || recorded["model_calls"] != float64(3) {
		t.Fatalf("usage not recorded: %s %v", string(got.Usage), err)
	}
	if code, _ := doPost(t, h, "/v1/t/"+tn+"/runs/"+rn+"/progress", tok,
		map[string]any{"model_calls": -1}); code != 400 {
		t.Fatalf("negative usage: %d (want 400)", code)
	}
}

func TestToolResults(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	_, tc := openTurn(t, h, base, tok, "tr", map[string]any{},
		[]map[string]any{{"tool": "book", "input": map[string]any{"slot": "s"}}})
	if code, _ := doPost(t, h, base+"/tool-results", tok, map[string]any{
		"tool_call_id": "tc_9_9", "outcome": "ok"}); code != 404 {
		t.Fatalf("unknown tc: %d (want 404)", code)
	}
	code, out := doPost(t, h, base+"/tool-results", tok, map[string]any{
		"tool_call_id": tc, "outcome": "ok", "receipt_id": "rr"})
	if code != 200 || out["applied"] != true || out["outcome"] != "ok" {
		t.Fatalf("record: %d %+v", code, out)
	}
	// First outcome wins; repeats converge without overwriting.
	code, out = doPost(t, h, base+"/tool-results", tok, map[string]any{
		"tool_call_id": tc, "outcome": "refused", "receipt_id": "rr2"})
	if code != 200 || out["applied"] != false || out["outcome"] != "ok" {
		t.Fatalf("repeat: %d %+v (want first-wins)", code, out)
	}
	for name, body := range map[string]any{
		"bad outcome": map[string]any{"tool_call_id": tc, "outcome": "maybe"},
		"no tc":       map[string]any{"outcome": "ok"},
	} {
		if code, _ := doPost(t, h, base+"/tool-results", tok, body); code != 400 {
			t.Fatalf("%s: %d (want 400)", name, code)
		}
	}
}

func TestEvents(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	code, out := doPost(t, h, base+"/events", tok, map[string]any{
		"event_id": "e1", "kind": "note", "payload": map[string]any{"m": 1}})
	if code != 200 || out["applied"] != true {
		t.Fatalf("record: %d %+v", code, out)
	}
	code, out = doPost(t, h, base+"/events", tok, map[string]any{
		"event_id": "e1", "kind": "note", "payload": map[string]any{"m": 1}})
	if code != 200 || out["applied"] != false {
		t.Fatalf("repeat: %d %+v", code, out)
	}
	for name, body := range map[string]any{
		"bad kind": map[string]any{"event_id": "e2", "kind": "launch", "payload": map[string]any{}},
		"no id":    map[string]any{"kind": "note", "payload": map[string]any{}},
		"bad body": map[string]any{"event_id": "e2", "kind": "note", "payload": 42},
	} {
		if code, _ := doPost(t, h, base+"/events", tok, body); code != 400 {
			t.Fatalf("%s: %d (want 400)", name, code)
		}
	}
}

func TestAvailability(t *testing.T) {
	p := testPool(t)
	srv, avail := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	winStart := time.Now().UTC().Truncate(time.Second).Add(3 * time.Hour)
	*avail = *NewFakeAvailability(map[string][]Window{
		"room": {{Start: winStart, End: winStart.Add(time.Hour)}},
	})
	from := winStart.Add(-time.Hour).Format(time.RFC3339)
	to := winStart.Add(2 * time.Hour).Format(time.RFC3339)
	url := "/v1/t/" + tn + "/runs/" + rn + "/availability?resource=room&from=" + from + "&to=" + to
	code, out := doGet(t, h, url, tok)
	if code != 200 {
		t.Fatalf("check: %d %+v", code, out)
	}
	windows, _ := out["windows"].([]any)
	if len(windows) != 1 {
		t.Fatalf("windows: %+v", out["windows"])
	}
	// Journal proves the read stayed in scope (own tenant/resource).
	jr := avail.Journal()
	if len(jr) != 1 || jr[0].Tenant != tn || jr[0].Resource != "room" {
		t.Fatalf("journal: %+v", jr)
	}
	// Unknown resource: empty, not an error.
	code, out = doGet(t, h, "/v1/t/"+tn+"/runs/"+rn+"/availability?resource=void&from="+from+"&to="+to, tok)
	if code != 200 {
		t.Fatalf("void: %d", code)
	}
	for name, q := range map[string]string{
		"no resource": "?from=" + from + "&to=" + to,
		"bad from":    "?resource=room&from=soon&to=" + to,
		"to<=from":    "?resource=room&from=" + to + "&to=" + from,
	} {
		if code, _ := doGet(t, h, "/v1/t/"+tn+"/runs/"+rn+"/availability"+q, tok); code != 400 {
			t.Fatalf("%s: %d (want 400)", name, code)
		}
	}
	_ = srv
}

// runDigests returns the run's pinned policy + knowledge digests.
func runDigests(t *testing.T, s *store.Store, tn, rn string) (pol, kb string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	rn2, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil {
		t.Fatal(err)
	}
	if rn2.PolicyDigest == nil || rn2.KnowledgeDigest == nil {
		t.Fatalf("run not snapshotted: %+v", rn2)
	}
	return *rn2.PolicyDigest, *rn2.KnowledgeDigest
}

// propose posts one envelope and returns status + body.
func propose(t *testing.T, h http.Handler, base, tok, tc string, env []byte) (int, map[string]any) {
	t.Helper()
	return doPost(t, h, base+"/proposals", tok, map[string]any{
		"tool_call_id": tc, "envelope": json.RawMessage(env)})
}

func TestProposeBook(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	in := map[string]any{"slot": "room@" + start.Format(time.RFC3339), "contact_ref": ct, "idempotency_key": "ik-book"}
	_, tc := openTurn(t, h, base, tok, "pb", map[string]any{}, []map[string]any{{"tool": "book", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	key := effectKey(rn, tc)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in, key, pol, kb, time.Now().UTC().Add(30*time.Second))
	code, out := propose(t, h, base, tok, tc, env)
	if code != 200 {
		t.Fatalf("propose: %d %+v", code, out)
	}
	efID, _ := out["effect_id"].(string)
	rcID, _ := out["receipt_id"].(string)
	if efID == "" || rcID == "" || out["status"] != "pending" {
		t.Fatalf("shape: %+v", out)
	}
	// All four durable rows exist and agree.
	ctx, cancel := ctxTest()
	defer cancel()
	ef, err := s.GetEffectByKey(ctx, tn, key)
	if err != nil || ef.ID != efID || ef.Status != store.EffectPending {
		t.Fatalf("effect: %+v %v", ef, err)
	}
	if ef.SubjectType != "booking" || ef.SubjectID == "" {
		t.Fatalf("subject: %+v", ef)
	}
	bk, err := s.GetBooking(ctx, tn, ef.SubjectID)
	if err != nil || bk.Resource != "room" || !bk.SlotStart.Equal(start) {
		t.Fatalf("booking: %+v %v", bk, err)
	}
	if n := countRows(t, p, `SELECT count(*) FROM river_job WHERE strpos(args::text, $1) > 0`, efID); n != 1 {
		t.Fatalf("river jobs: %d (want 1)", n)
	}
	if _, err := s.GetReceipt(ctx, tn, rcID); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	_ = srv
}

func TestProposeBookValidation(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	future := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	pol, kb := runDigests(t, s, tn, rn)
	try := func(name, slot, contact string, want int) {
		t.Helper()
		in := map[string]any{"slot": slot, "contact_ref": contact, "idempotency_key": "ik-pv-" + name}
		_, tc := openTurn(t, h, base, tok, "pv-"+name, map[string]any{},
			[]map[string]any{{"tool": "book", "input": in}})
		env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in,
			effectKey(rn, tc), pol, kb, time.Now().UTC().Add(30*time.Second))
		if code, _ := propose(t, h, base, tok, tc, env); code != want {
			t.Fatalf("%s: %d (want %d)", name, code, want)
		}
	}
	try("past", "room@"+past, ct, 400)
	try("no-at", "roomsoon", ct, 400)
	try("bad-resource", "ro!om@"+future, ct, 400)
	try("bad-ts", "room@next-friday", ct, 400)
	try("contact", "room@"+future, "ct_impostor", 400)
	_ = srv
}

func TestProposeCrossChecks(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	in := map[string]any{"slot": "room@" + time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339), "contact_ref": ct, "idempotency_key": "ik-px"}
	_, tc := openTurn(t, h, base, tok, "px", map[string]any{}, []map[string]any{{"tool": "book", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	key := effectKey(rn, tc)
	fresh := time.Now().UTC().Add(30 * time.Second)
	good := func() []byte {
		return mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in, key, pol, kb, fresh)
	}
	mutate := func(mutate func(m map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal(good(), &m); err != nil {
			t.Fatal(err)
		}
		mutate(m)
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// Every cross-checked field disagrees -> 409 (never accepted).
	for name, env := range map[string][]byte{
		"tenant": mutate(func(m map[string]any) { m["tenant"] = "tn_impostor" }),
		"run":    mutate(func(m map[string]any) { m["run_id"] = "rn_impostor" }),
		"conv":   mutate(func(m map[string]any) { m["conversation_id"] = "cv_impostor" }),
		"tc":     mutate(func(m map[string]any) { m["tool_call_id"] = "tc_9_9" }),
		"gen":    mutate(func(m map[string]any) { m["generation"] = float64(7) }),
		"kb":     mutate(func(m map[string]any) { m["digests"].(map[string]any)["knowledge"] = kb[:len(kb)-2] + "ff" }),
		"policy": mutate(func(m map[string]any) { m["digests"].(map[string]any)["policy"] = pol[:len(pol)-2] + "ff" }),
		"key":    mutate(func(m map[string]any) { m["idempotency_key"] = "agent-minted" }),
	} {
		if code, _ := propose(t, h, base, tok, tc, env); code != 409 {
			t.Fatalf("%s: %d (want 409)", name, code)
		}
	}
	// Expired envelope: 400. Unknown tool call: 404. Content
	// conflict vs checkpoint: 409.
	stale := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in, key, pol, kb, time.Now().UTC().Add(-time.Hour))
	if code, _ := propose(t, h, base, tok, tc, stale); code != 400 {
		t.Fatalf("expired: %d (want 400)", code)
	}
	tc404 := "tc_9_9"
	env404 := mkEnvelope(t, tn, rn, cv, tc404, 0, v1.ToolBook, in, effectKey(rn, tc404), pol, kb, fresh)
	if code, _ := propose(t, h, base, tok, tc404, env404); code != 404 {
		t.Fatalf("unknown tc: %d (want 404)", code)
	}
	other := map[string]any{"slot": "room@" + time.Now().UTC().Add(3*time.Hour).Format(time.RFC3339), "contact_ref": ct, "idempotency_key": "ik-px"}
	envConflict := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, other, key, pol, kb, fresh)
	if code, _ := propose(t, h, base, tok, tc, envConflict); code != 409 {
		t.Fatalf("content: %d (want 409)", code)
	}
	// None of the refused attempts wrote anything.
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := s.GetEffectByKey(ctx, tn, key); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused attempt wrote an effect: %v", err)
	}
	_ = srv
}

func TestProposeBookIdempotent(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	in := map[string]any{"slot": "room@" + time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339), "contact_ref": ct, "idempotency_key": "ik-pi"}
	_, tc := openTurn(t, h, base, tok, "pi", map[string]any{}, []map[string]any{{"tool": "book", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	key := effectKey(rn, tc)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in, key, pol, kb, time.Now().UTC().Add(30*time.Second))
	code, first := propose(t, h, base, tok, tc, env)
	if code != 200 {
		t.Fatalf("first: %d %+v", code, first)
	}
	code, second := propose(t, h, base, tok, tc, env)
	if code != 200 || second["effect_id"] != first["effect_id"] || second["receipt_id"] != first["receipt_id"] {
		t.Fatalf("resubmit: %d %+v vs %+v", code, second, first)
	}
	if n := countRows(t, p, `SELECT count(*) FROM effects WHERE tenant_id = $1 AND idempotency_key = $2`, tn, key); n != 1 {
		t.Fatalf("effects: %d (want 1)", n)
	}
	// Concurrent duplicates converge on the same single effect.
	const racers = 8
	var wg sync.WaitGroup
	type res struct {
		code int
		ef   string
	}
	out := make([]res, racers)
	for i := range out {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, _ := json.Marshal(map[string]any{
				"tool_call_id": tc, "envelope": json.RawMessage(env)})
			req := httptest.NewRequest(http.MethodPost, base+"/proposals", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+tok)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var m map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &m)
			ef, _ := m["effect_id"].(string)
			out[i] = res{rec.Code, ef}
		}(i)
	}
	wg.Wait()
	for i, r := range out {
		if r.code != 200 || r.ef != first["effect_id"] {
			t.Fatalf("racer %d: %d %q (want 200 %q)", i, r.code, r.ef, first["effect_id"])
		}
	}
	if n := countRows(t, p, `SELECT count(*) FROM effects WHERE tenant_id = $1 AND idempotency_key = $2`, tn, key); n != 1 {
		t.Fatalf("effects after race: %d (want 1)", n)
	}
	_ = srv
}

func TestProposeRespond(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	in := map[string]any{"channel": "chat", "thread_ref": "th", "body": "hello there", "idempotency_key": "ik-pr"}
	_, tc := openTurn(t, h, base, tok, "pr", map[string]any{}, []map[string]any{{"tool": "respond", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolRespond, in, effectKey(rn, tc), pol, kb, time.Now().UTC().Add(30*time.Second))
	code, out := propose(t, h, base, tok, tc, env)
	if code != 200 {
		t.Fatalf("propose: %d %+v", code, out)
	}
	msgID, _ := out["message_id"].(string)
	ref, _ := out["proposal_ref"].(string)
	if msgID == "" || ref != "pr_"+rn+"_"+tc || out["receipt_id"] == "" {
		t.Fatalf("shape: %+v", out)
	}
	// Pending + undelivered: the row exists, nothing enqueues
	// delivery (no jobs reference this run at all).
	ctx, cancel := ctxTest()
	defer cancel()
	m, err := s.GetMessage(ctx, tn, msgID)
	if err != nil || m.Status == nil || *m.Status != "pending" || m.Body != "hello there" {
		t.Fatalf("message: %+v %v", m, err)
	}
	if n := countRows(t, p, `SELECT count(*) FROM river_job WHERE strpos(args::text, $1) > 0`, rn); n != 0 {
		t.Fatalf("respond enqueued %d jobs (want 0)", n)
	}
	// Resubmit converges on the same message, still pending.
	code, again := propose(t, h, base, tok, tc, env)
	if code != 200 || again["message_id"] != msgID {
		t.Fatalf("resubmit: %d %+v", code, again)
	}
	// Same tool-call identity, different body: conflict (the
	// recorded pending message keeps its original content).
	other := map[string]any{"channel": "chat", "thread_ref": "th", "body": "changed", "idempotency_key": "ik-pr"}
	envOther := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolRespond, other, effectKey(rn, tc), pol, kb, time.Now().UTC().Add(30*time.Second))
	if code, _ := propose(t, h, base, tok, tc, envOther); code != 409 {
		t.Fatalf("body conflict: %d (want 409)", code)
	}
	_ = srv
}

func TestProposeEscalate(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	in := map[string]any{"reason": "human needed"}
	_, tc := openTurn(t, h, base, tok, "pe", map[string]any{}, []map[string]any{{"tool": "escalate", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolEscalate, in, effectKey(rn, tc), pol, kb, time.Now().UTC().Add(30*time.Second))
	code, out := propose(t, h, base, tok, tc, env)
	if code != 200 {
		t.Fatalf("propose: %d %+v", code, out)
	}
	if out["receipt_id"] == "" || out["state"] != store.ConvNeedsOwner {
		t.Fatalf("shape: %+v", out)
	}
	ctx, cancel := ctxTest()
	defer cancel()
	conv, err := s.GetConversation(ctx, tn, cv)
	if err != nil || conv.State != store.ConvNeedsOwner {
		t.Fatalf("transition: %+v %v", conv, err)
	}
	// NOTE: the escalation moved the conversation out of
	// active_agent, so this claim is now fenced — including for
	// the resubmit. Convergence after escalation belongs to a
	// fresh claim on a re-armed conversation (P6 lifecycle), not
	// to this API: the resubmit must REFUSE, not sneak through.
	if code, _ := propose(t, h, base, tok, tc, env); code != 403 {
		t.Fatalf("resubmit post-escalation: %d (want 403)", code)
	}
	_ = srv
}

func TestFinish(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	// Done: applied, terminal, empty reason.
	code, out := doPost(t, h, base+"/finish", tok, map[string]any{"outcome": "done", "reason": ""})
	if code != 200 || out["applied"] != true || out["status"] != store.RunSucceeded || out["stop_reason"] != "" {
		t.Fatalf("done: %d %+v", code, out)
	}
	ctx, cancel := ctxTest()
	defer cancel()
	got, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil || got.Status != store.RunSucceeded {
		t.Fatalf("row: %+v %v", got, err)
	}
	// Repeat converges (first outcome wins, no overwrite).
	code, out = doPost(t, h, base+"/finish", tok, map[string]any{"outcome": "stopped", "reason": "late"})
	if code != 200 || out["applied"] != false || out["status"] != store.RunSucceeded || out["stop_reason"] != "" {
		t.Fatalf("repeat: %d %+v", code, out)
	}
	// Terminal runs never re-drain.
	expireClaim(t, p, rn)
	if code, _ := doPost(t, h, "/v1/drain", string(testBootstrap), map[string]any{"tenant": tn}); code != 404 {
		t.Fatalf("drain terminal: %d (want 404)", code)
	}
	_ = srv
}

func TestFinishStopped(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, _, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	code, out := doPost(t, h, base+"/finish", tok, map[string]any{"outcome": "stopped", "reason": "max_turns"})
	if code != 200 || out["applied"] != true || out["stop_reason"] != "max_turns" {
		t.Fatalf("stopped: %d %+v", code, out)
	}
	// Contract hygiene: done+reason, stopped-reasonless, unknown
	// outcome, and overlong reasons all refuse.
	tn2, _, _, rn2, tok2 := setupClaimed(t, s, p, h)
	base2 := "/v1/t/" + tn2 + "/runs/" + rn2
	for name, body := range map[string]any{
		"done+reason": map[string]any{"outcome": "done", "reason": "x"},
		"no reason":   map[string]any{"outcome": "stopped", "reason": ""},
		"unknown":     map[string]any{"outcome": "finished", "reason": "x"},
		"empty":       map[string]any{},
		"long":        map[string]any{"outcome": "stopped", "reason": strings.Repeat("x", 257)},
	} {
		if code, _ := doPost(t, h, base2+"/finish", tok2, body); code != 400 {
			t.Fatalf("%s: %d (want 400)", name, code)
		}
	}
	// Nothing recorded by the refused attempts.
	ctx, cancel := ctxTest()
	defer cancel()
	got, err := s.GetAgentRun(ctx, tn2, rn2)
	if err != nil || got.Status != store.RunRunning {
		t.Fatalf("row moved: %+v %v", got, err)
	}
	_ = srv
}

func TestFinishRevokesAgency(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	// Checkpoint one book call BEFORE finishing (ammunition for a
	// post-finish proposal attempt).
	in := map[string]any{"slot": "room@" + time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339),
		"contact_ref": ct, "idempotency_key": "ik-rev"}
	_, tc := openTurn(t, h, base, tok, "rev", map[string]any{}, []map[string]any{{"tool": "book", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in,
		effectKey(rn, tc), pol, kb, time.Now().UTC().Add(30*time.Second))
	// Finish (done). The unexpired token must lose ALL agency now.
	if code, _ := doPost(t, h, base+"/finish", tok, map[string]any{"outcome": "done", "reason": ""}); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	// Every ordinary op refuses — writes AND reads (uniform
	// fail-closed; only finish-retry converges).
	from := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	to := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	gets := []string{"/context", "/availability?resource=room&from=" + from + "&to=" + to}
	for _, suffix := range gets {
		if code, _ := doGet(t, h, base+suffix, tok); code != 403 {
			t.Fatalf("GET %s post-finish: %d (want 403)", suffix, code)
		}
	}
	posts := map[string]any{
		"/turns":        map[string]any{"attempt_key": "zz", "intent": map[string]any{}, "model_ref": "m"},
		"/tool-results": map[string]any{"tool_call_id": tc, "outcome": "ok"},
		"/events":       map[string]any{"event_id": "e9", "kind": "note", "payload": map[string]any{}},
		"/progress":     map[string]any{"model_calls": 1},
		"/heartbeat":    nil,
		"/proposals":    map[string]any{"tool_call_id": tc, "envelope": json.RawMessage(env)},
	}
	for suffix, body := range posts {
		if code, _ := doPost(t, h, base+suffix, tok, body); code != 403 {
			t.Fatalf("POST %s post-finish: %d (want 403)", suffix, code)
		}
	}
	// Finish-retry still converges (the one carve-out).
	code, out := doPost(t, h, base+"/finish", tok, map[string]any{"outcome": "done", "reason": ""})
	if code != 200 || out["applied"] != false || out["status"] != store.RunSucceeded {
		t.Fatalf("finish retry: %d %+v", code, out)
	}
	// And nothing was written by the refused attempts: one turn,
	// zero effects, zero outcomes.
	ctx, cancel := ctxTest()
	defer cancel()
	cp, err := s.GetCheckpoint(ctx, tn, rn)
	if err != nil || len(cp) != 1 {
		t.Fatalf("turns after finish: %+v %v", cp, err)
	}
	if n := countRows(t, p, `SELECT count(*) FROM effects WHERE tenant_id = $1`, tn); n != 0 {
		t.Fatalf("effects after finish: %d", n)
	}
	if n := countRows(t, p, `SELECT count(*) FROM tool_calls WHERE tenant_id = $1 AND outcome != ''`, tn); n != 0 {
		t.Fatalf("outcomes after finish: %d", n)
	}
	_ = srv
}

func TestFinishFenced(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	ctx, cancel := ctxTest()
	defer cancel()
	// Takeover fences the finish (a stale agent cannot close
	// another generation's run).
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1, state = 'active_human'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if code, _ := doPost(t, h, base+"/finish", tok, map[string]any{"outcome": "done"}); code != 403 {
		t.Fatalf("takeover: %d (want 403)", code)
	}
	got, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil || got.Status != store.RunRunning {
		t.Fatalf("fenced finish moved the row: %+v %v", got, err)
	}
	_ = srv
}

func TestProposalToolGate(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, _, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	pol, kb := runDigests(t, s, tn, rn)
	// Read tools are not proposals, whatever the envelope claims.
	env := mkEnvelope(t, tn, rn, cv, "tc_0_0", 0, v1.ToolCheckAvailability,
		map[string]any{"resource": "r"}, "k", pol, kb, time.Now().UTC().Add(30*time.Second))
	if code, _ := propose(t, h, base, tok, "tc_0_0", env); code != 400 {
		t.Fatalf("read tool: %d (want 400)", code)
	}
	// Garbage envelope bytes (raw body: RawMessage cannot even
	// marshal invalid JSON, so bypass the helper).
	rawReq := `{"tool_call_id":"tc_0_0","envelope":{oops}}`
	req := httptest.NewRequest(http.MethodPost, base+"/proposals", strings.NewReader(rawReq))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("garbage: %d (want 400)", rec.Code)
	}
	if code, _ := doPost(t, h, base+"/proposals", tok, map[string]any{}); code != 400 {
		t.Fatalf("empty: %d (want 400)", code)
	}
	_ = srv
}

// countSeam adapts the P2 calendar fake to the Core Calendar seam
// and counts provider-mutating calls (test-only shim, same pattern
// as the adapter package's own tests).
type countSeam struct {
	f        *fakecalendar.Fake
	holds    atomic.Int64
	confirms atomic.Int64
	cancels  atomic.Int64
}

var _ adapters.Calendar = (*countSeam)(nil)

func (c *countSeam) Hold(resource string, start time.Time, contactRef, key string) (adapters.CalSlot, error) {
	c.holds.Add(1)
	s, err := c.f.Hold(resource, start, contactRef, key)
	return adapters.CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

func (c *countSeam) Confirm(resource string, start time.Time, contactRef, key string) (adapters.CalSlot, error) {
	c.confirms.Add(1)
	s, err := c.f.Confirm(resource, start, contactRef, key)
	return adapters.CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

func (c *countSeam) Cancel(resource string, start time.Time, key string) error {
	c.cancels.Add(1)
	return c.f.Cancel(resource, start, key)
}

func (c *countSeam) Inspect(resource string, start time.Time, key string) (adapters.CalSlot, error) {
	s, err := c.f.Inspect(resource, start, key)
	return adapters.CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

// TestCriticalReplayLostResponse is the owner-specified critical
// test: Core commits a booking proposal, the HTTP response is lost,
// the agent is killed, and a replacement replays the run. The
// result must be the ORIGINAL effect + receipt, with exactly one
// booking row and exactly one provider Confirm.
func TestCriticalReplayLostResponse(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	in := map[string]any{"slot": "room@" + start.Format(time.RFC3339), "contact_ref": ct, "idempotency_key": "ik-crit"}
	_, tc := openTurn(t, h, base, tok, "crit", map[string]any{}, []map[string]any{{"tool": "book", "input": in}})
	pol, kb := runDigests(t, s, tn, rn)
	key := effectKey(rn, tc)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, in, key, pol, kb, time.Now().UTC().Add(30*time.Second))
	// Core commits. The agent never reads the response (lost), then
	// dies: expire its claim and reclaim as a replacement.
	if code, _ := propose(t, h, base, tok, tc, env); code != 200 {
		t.Fatalf("commit: %d", code)
	}
	expireClaim(t, p, rn)
	_, tok2 := drain(t, h, tn)
	// Replacement replays its last unacked send byte-for-byte.
	code, replay := propose(t, h, base, tok2, tc, env)
	if code != 200 {
		t.Fatalf("replay: %d %+v", code, replay)
	}
	ctx, cancel := ctxTest()
	defer cancel()
	ef, err := s.GetEffectByKey(ctx, tn, key)
	if err != nil {
		t.Fatal(err)
	}
	if replay["effect_id"] != ef.ID {
		t.Fatalf("replay effect %v, truth %s", replay["effect_id"], ef.ID)
	}
	rc, err := s.GetReceipt(ctx, tn, receiptID(rn, tc))
	if err != nil || replay["receipt_id"] != rc.ID {
		t.Fatalf("replay receipt %v, truth %+v %v", replay["receipt_id"], rc, err)
	}
	// Exactly one of everything durable.
	if n := countRows(t, p, `SELECT count(*) FROM effects WHERE tenant_id = $1 AND idempotency_key = $2`, tn, key); n != 1 {
		t.Fatalf("effects: %d", n)
	}
	if n := countRows(t, p, `SELECT count(*) FROM bookings WHERE tenant_id = $1 AND id = $2`, tn, ef.SubjectID); n != 1 {
		t.Fatalf("bookings: %d", n)
	}
	if n := countRows(t, p, `SELECT count(*) FROM river_job WHERE strpos(args::text, $1) > 0`, ef.ID); n != 1 {
		t.Fatalf("jobs: %d", n)
	}
	// Drive the single effect through the REAL P4 executor: one
	// provider Confirm. Driving it again converges (Hold-first
	// skip) without a second Confirm.
	fake := &fakecalendar.Fake{}
	fake.Seed("room", []time.Time{start}, time.Hour)
	seam := &countSeam{f: fake}
	ex := &adapters.BookingExecutor{Store: s, Cal: seam}
	outcome, err := ex.Execute(ctx, tn, ef)
	if err != nil || outcome.Status != store.EffectDone {
		t.Fatalf("execute: %+v %v", outcome, err)
	}
	if _, err := ex.Execute(ctx, tn, ef); err != nil {
		t.Fatalf("re-drive: %v", err)
	}
	if got := seam.confirms.Load(); got != 1 {
		t.Fatalf("provider Confirms: %d (want exactly 1)", got)
	}
	if got := seam.cancels.Load(); got != 0 {
		t.Fatalf("provider Cancels: %d (want 0)", got)
	}
	bk, err := s.GetBooking(ctx, tn, ef.SubjectID)
	if err != nil || bk.Status != store.BookingConfirmed {
		t.Fatalf("booking not converged: %+v %v", bk, err)
	}
	_ = srv
}

// TestCriticalReplayNoncanonicalInput proves JSONB-normalization
// safety: a pretty-printed, shuffled-key tool input survives a
// real lost-response reclaim where every resubmission uses
// DIFFERENT (normalized) bytes, converging on the original effect
// + receipt with exactly one booking and one provider Confirm.
func TestCriticalReplayNoncanonicalInput(t *testing.T) {
	p := testPool(t)
	srv, _ := testServer(t, p, time.Minute)
	s := store.New(p)
	h := srv.Routes()
	tn, ct, cv, rn, tok := setupClaimed(t, s, p, h)
	base := "/v1/t/" + tn + "/runs/" + rn
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	slot := "room@" + start.Format(time.RFC3339)
	// Noncanonical, multi-field input: whitespace + shuffled keys.
	pretty := []byte("{\n  \"slot\" : " + quoteJSON(slot) + ",\n  \"idempotency_key\"  :  \"ik-nc\",\n  \"contact_ref\" : " + quoteJSON(ct) + "\n}")
	_, tc := openTurn(t, h, base, tok, "nck", map[string]any{},
		[]map[string]any{{"tool": "book", "input": json.RawMessage(pretty)}})
	pol, kb := runDigests(t, s, tn, rn)
	key := effectKey(rn, tc)
	env := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, json.RawMessage(pretty), key, pol, kb, time.Now().UTC().Add(30*time.Second))
	// Read back what JSONB actually stored (proves the test forces
	// a genuine normalization round-trip, not byte passthrough).
	ctx, cancel := ctxTest()
	defer cancel()
	var stored string
	if err := p.QueryRow(ctx, `SELECT input::text FROM turn_checkpoints
		WHERE run_id = $1 AND tool_call_id = $2`, rn, tc).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == string(pretty) {
		t.Fatal("JSONB did not normalize (test would prove nothing)")
	}
	// Core commits. Response lost; agent dies; replacement reclaims.
	if code, _ := propose(t, h, base, tok, tc, env); code != 200 {
		t.Fatalf("commit: %d", code)
	}
	expireClaim(t, p, rn)
	_, tok2 := drain(t, h, tn)
	// Replacement replays from CHECKPOINT bytes (normalized form —
	// what a real reclaim actually holds): turn resubmit first,
	// then the proposal with the normalized envelope input. Both
	// differ byte-wise from the originals and must still converge.
	seq2, tc2 := openTurn(t, h, base, tok2, "nck", map[string]any{},
		[]map[string]any{{"tool": "book", "input": json.RawMessage(stored)}})
	if seq2 != 1 || tc2 != tc {
		t.Fatalf("turn resubmit drifted: %d/%s", seq2, tc2)
	}
	env2 := mkEnvelope(t, tn, rn, cv, tc, 0, v1.ToolBook, json.RawMessage(stored), key, pol, kb, time.Now().UTC().Add(30*time.Second))
	code, replay := propose(t, h, base, tok2, tc, env2)
	if code != 200 {
		t.Fatalf("replay: %d %+v", code, replay)
	}
	ef, err := s.GetEffectByKey(ctx, tn, key)
	if err != nil {
		t.Fatal(err)
	}
	if replay["effect_id"] != ef.ID {
		t.Fatalf("replay effect %v, truth %s", replay["effect_id"], ef.ID)
	}
	rc, err := s.GetReceipt(ctx, tn, receiptID(rn, tc))
	if err != nil || replay["receipt_id"] != rc.ID {
		t.Fatalf("replay receipt %v, truth %+v %v", replay["receipt_id"], rc, err)
	}
	if n := countRows(t, p, `SELECT count(*) FROM effects WHERE tenant_id = $1 AND idempotency_key = $2`, tn, key); n != 1 {
		t.Fatalf("effects: %d", n)
	}
	if n := countRows(t, p, `SELECT count(*) FROM bookings WHERE tenant_id = $1 AND id = $2`, tn, ef.SubjectID); n != 1 {
		t.Fatalf("bookings: %d", n)
	}
	// Exactly one provider Confirm across the whole replay.
	fake := &fakecalendar.Fake{}
	fake.Seed("room", []time.Time{start}, time.Hour)
	seam := &countSeam{f: fake}
	ex := &adapters.BookingExecutor{Store: s, Cal: seam}
	outcome, err := ex.Execute(ctx, tn, ef)
	if err != nil || outcome.Status != store.EffectDone {
		t.Fatalf("execute: %+v %v", outcome, err)
	}
	if _, err := ex.Execute(ctx, tn, ef); err != nil {
		t.Fatalf("re-drive: %v", err)
	}
	if got := seam.confirms.Load(); got != 1 {
		t.Fatalf("provider Confirms: %d (want exactly 1)", got)
	}
	_ = srv
}

func quoteJSON(s string) string {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(raw)
}
