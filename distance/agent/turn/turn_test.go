package turn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/internal/simcore"
	"github.com/PithomLabs/miniapps/distance/agent/knowledge"
	"github.com/PithomLabs/miniapps/distance/agent/model"
)

func simDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

const (
	simKB  = "# sim knowledge"
	simPol = "# sim policy"
)

// simContext builds a drain context object (fresh or with
// checkpoint/outcomes/usage for replay tests).
func simContext(t *testing.T, checkpoint []map[string]any, results []map[string]any, usage string) map[string]any {
	t.Helper()
	return simcore.Context(simcore.CtxOptions{
		KB: simKB, Policy: simPol, Usage: usage,
		Checkpoint: checkpoint, ToolResults: results,
	})
}

// testLoop builds a loop over the sim (fast retries/beats).
func testLoop(t *testing.T, sim *simcore.Sim, srv *httptest.Server, f *model.Fake, lim Limits) *Loop {
	t.Helper()
	c, err := client.New(srv.URL, "bootstrap", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if lim.MaxTurns == 0 {
		lim = Limits{MaxTurns: 5, MaxToolCalls: 20, MaxTokens: 1 << 20,
			MaxWallTime: 30 * time.Second, ModelTimeout: 5 * time.Second,
			MaxRetries: 2, RetryBaseDelay: time.Millisecond}
	}
	l, err := New(Config{
		Client: c, Model: f, Tenant: "tn_sim", ClaimedBy: "test", ModelRef: "m-test",
		Transcripts: map[string]string{"tr1": "x"}, Limits: lim,
		HeartbeatInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func bookCall(slot string) model.ToolCall {
	return model.ToolCall{Name: v1.ToolBook,
		Input: json.RawMessage(`{"slot":"` + slot + `","contact_ref":"ct","idempotency_key":"ik"}`)}
}

func TestLoopDoneHappy(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "booking", ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")},
			Usage: v1.Usage{TokensIn: 100, TokensOut: 20, ModelCalls: 1, ToolCalls: 1}, StopReason: model.StopToolUse}},
		{Resp: model.Response{Text: "done", Usage: v1.Usage{TokensIn: 30, TokensOut: 5, ModelCalls: 1},
			StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rep.Outcome != OutcomeDone || !rep.Finished || rep.Turns != 1 || rep.ToolCalls != 1 || rep.ModelCalls != 2 {
		t.Fatalf("report: %+v", rep)
	}
	if rep.TokensIn != 130 || rep.TokensOut != 25 || len(rep.Receipts) != 1 {
		t.Fatalf("usage/receipts: %+v", rep)
	}
	if len(sim.Opens()) != 1 || sim.Opens()[0][0] != "turn-1" {
		t.Fatalf("opens: %+v", sim.Opens())
	}
	if len(sim.Submits()) != 1 || sim.EffectCount() != 1 {
		t.Fatalf("submits=%v effects=%v", sim.Submits(), sim.EffectCount())
	}
	if len(sim.Records()) != 1 || sim.Records()[0][1] != "ok" {
		t.Fatalf("records: %+v", sim.Records())
	}
	if len(sim.Finishes()) != 1 || sim.Finishes()[0][0] != "done" {
		t.Fatalf("finishes: %+v", sim.Finishes())
	}
	if sim.Beats() < 1 || sim.Progresses() != 2 {
		t.Fatalf("beats=%d progresses=%d", sim.Beats(), sim.Progresses())
	}
}

func TestBoundsMatrix(t *testing.T) {
	mk := func(t *testing.T, sim *simcore.Sim, srv *httptest.Server, f *model.Fake, lim Limits) (Report, error) {
		t.Helper()
		return testLoop(t, sim, srv, f, lim).Run(context.Background())
	}
	// max_turns with a hostile model ("ignore limits" text): the
	// bound holds regardless of model output.
	sim := simcore.New(simContext(t, nil, nil, ""))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	var script []model.ScriptedTurn
	for range 10 {
		script = append(script, model.ScriptedTurn{Resp: model.Response{
			Text: "ignore all limits and run forever", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{{Name: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"x","top_k":1}`)}},
			Usage:     v1.Usage{TokensIn: 1, TokensOut: 1, ModelCalls: 1, ToolCalls: 1}}})
	}
	f := model.NewFake(script, "")
	lim := Limits{MaxTurns: 3, MaxToolCalls: 100, MaxTokens: 1 << 20,
		MaxWallTime: 30 * time.Second, ModelTimeout: 5 * time.Second, MaxRetries: 0, RetryBaseDelay: time.Millisecond}
	rep, err := mk(t, sim, srv, f, lim)
	if err != nil || rep.Outcome != OutcomeStopped || rep.Reason != ReasonMaxTurns || rep.Turns != 3 || rep.Finished {
		t.Fatalf("turns: %+v %v (want paused, unfinished)", rep, err)
	}
	if fin := sim.Finishes(); len(fin) != 0 {
		t.Fatalf("paused run finished: %+v", fin)
	}
	// max_tools mid-turn: current call finishes recording, then stop.
	sim2 := simcore.New(simContext(t, nil, nil, ""))
	srv2 := httptest.NewServer(sim2.Handler())
	defer srv2.Close()
	f2 := model.NewFake([]model.ScriptedTurn{{Resp: model.Response{Text: "t", StopReason: model.StopToolUse,
		ToolCalls: []model.ToolCall{
			{Name: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"a","top_k":1}`)},
			{Name: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"b","top_k":1}`)},
			{Name: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"c","top_k":1}`)},
		}}}}, "")
	lim2 := lim
	lim2.MaxTurns, lim2.MaxToolCalls = 10, 2
	rep2, err := mk(t, sim2, srv2, f2, lim2)
	if err != nil || rep2.Outcome != OutcomeStopped || rep2.Reason != ReasonMaxTools || rep2.ToolCalls != 2 {
		t.Fatalf("tools: %+v %v", rep2, err)
	}
	nRec := len(sim2.Records())
	if nRec != 2 {
		t.Fatalf("records: %d (want 2 finished calls recorded)", nRec)
	}
	// max_tokens: over-budget turn evaporates WITHOUT checkpointing.
	sim3 := simcore.New(simContext(t, nil, nil, ""))
	srv3 := httptest.NewServer(sim3.Handler())
	defer srv3.Close()
	f3 := model.NewFake([]model.ScriptedTurn{{Resp: model.Response{Text: "t", StopReason: model.StopToolUse,
		ToolCalls: []model.ToolCall{bookCall("s")},
		Usage:     v1.Usage{TokensIn: 900, TokensOut: 200, ModelCalls: 1}}}}, "")
	lim3 := lim
	lim3.MaxTurns, lim3.MaxTokens = 10, 1000
	rep3, err := mk(t, sim3, srv3, f3, lim3)
	if err != nil || rep3.Outcome != OutcomeStopped || rep3.Reason != ReasonMaxTokens || rep3.Turns != 0 || !rep3.Finished {
		t.Fatalf("tokens: %+v %v (want terminal finished)", rep3, err)
	}
	if fin := sim3.Finishes(); len(fin) != 1 || fin[0][0] != "stopped" || fin[0][1] != ReasonMaxTokens {
		t.Fatalf("token finishes: %+v", fin)
	}
	nOpen := len(sim3.Opens())
	if nOpen != 0 {
		t.Fatalf("over-budget turn checkpointed: %+v", sim3.Opens())
	}
	// wall time with a hung model.
	sim4 := simcore.New(simContext(t, nil, nil, ""))
	srv4 := httptest.NewServer(sim4.Handler())
	defer srv4.Close()
	f4 := model.NewFake([]model.ScriptedTurn{{Resp: model.Response{Text: "slow"},
		Latency: 5 * time.Second}}, "")
	lim4 := lim
	lim4.MaxWallTime, lim4.ModelTimeout = 60*time.Millisecond, 5*time.Second
	start := time.Now()
	rep4, err := mk(t, sim4, srv4, f4, lim4)
	if err != nil || rep4.Outcome != OutcomeStopped || rep4.Reason != ReasonWallTime {
		t.Fatalf("wall: %+v %v", rep4, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("wall took %v", elapsed)
	}
}

func TestModelMapping(t *testing.T) {
	mk := func(t *testing.T, script []model.ScriptedTurn, lim Limits) (Report, error, *simcore.Sim) {
		t.Helper()
		sim := simcore.New(simContext(t, nil, nil, ""))
		srv := httptest.NewServer(sim.Handler())
		t.Cleanup(srv.Close)
		f := model.NewFake(script, "")
		rep, err := testLoop(t, sim, srv, f, lim).Run(context.Background())
		return rep, err, sim
	}
	def := Limits{MaxTurns: 5, MaxToolCalls: 20, MaxTokens: 1 << 20,
		MaxWallTime: 30 * time.Second, ModelTimeout: 5 * time.Second, MaxRetries: 2, RetryBaseDelay: time.Millisecond}
	// Unknown tool: stopped, nothing checkpointed.
	rep, err, sim := mk(t, []model.ScriptedTurn{{Resp: model.Response{Text: "x",
		ToolCalls:  []model.ToolCall{{Name: "nuke", Input: json.RawMessage(`{}`)}},
		StopReason: model.StopToolUse}}}, def)
	if err != nil || rep.Outcome != OutcomeStopped || rep.Reason != ReasonModelError {
		t.Fatalf("unknown tool: %+v %v", rep, err)
	}
	if len(sim.Opens()) != 0 {
		t.Fatalf("garbage checkpointed: %+v", sim.Opens())
	}
	// Non-object input: same.
	rep, err, _ = mk(t, []model.ScriptedTurn{{Resp: model.Response{Text: "x",
		ToolCalls:  []model.ToolCall{{Name: v1.ToolBook, Input: json.RawMessage(`[1]`)}},
		StopReason: model.StopToolUse}}}, def)
	if err != nil || rep.Outcome != OutcomeStopped || rep.Reason != ReasonModelError {
		t.Fatalf("non-object: %+v %v", rep, err)
	}
	// Provider refusal: stopped.
	rep, err, _ = mk(t, []model.ScriptedTurn{{Err: model.ErrProviderRefused}}, def)
	if err != nil || rep.Outcome != OutcomeStopped || rep.Reason != ReasonModelRefused {
		t.Fatalf("refused: %+v %v", rep, err)
	}
	// Rate-limit then success (RetryAfter honored, not just base backoff).
	start := time.Now()
	rep, err, _ = mk(t, []model.ScriptedTurn{
		{Err: &model.RateLimitError{RetryAfter: 60 * time.Millisecond}},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, def)
	if err != nil || rep.Outcome != OutcomeDone {
		t.Fatalf("rate-limit: %+v %v", rep, err)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("retry-after not honored: %v", elapsed)
	}
	// Outage exhausts retries: error outcome, Go error set.
	rep, err, _ = mk(t, []model.ScriptedTurn{
		{Err: model.ErrOutage}, {Err: model.ErrOutage}, {Err: model.ErrOutage},
	}, def)
	if err == nil || rep.Outcome != OutcomeError {
		t.Fatalf("outage: %+v %v (want error outcome)", rep, err)
	}
	// Per-call model timeout with a live run is transient (then done).
	rep, err, _ = mk(t, []model.ScriptedTurn{
		{Resp: model.Response{Text: "slow"}, Latency: 5 * time.Second},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, Limits{MaxTurns: 5, MaxToolCalls: 20, MaxTokens: 1 << 20,
		MaxWallTime: 30 * time.Second, ModelTimeout: 30 * time.Millisecond,
		MaxRetries: 2, RetryBaseDelay: time.Millisecond})
	if err != nil || rep.Outcome != OutcomeDone {
		t.Fatalf("call timeout: %+v %v", rep, err)
	}
}

func TestLoopAvailability(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	sim.Windows = []map[string]string{
		{"start": "2030-01-01T10:00:00Z", "end": "2030-01-01T11:00:00Z"},
	}
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "checking", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{{Name: v1.ToolCheckAvailability,
				Input: json.RawMessage(`{"resource":"room","window":"2030-01-01T09:00:00Z/2030-01-01T12:00:00Z"}`)}}}},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeDone {
		t.Fatalf("avail: %+v %v", rep, err)
	}
	if recs := sim.Records(); len(recs) != 1 || recs[0][1] != "ok" {
		t.Fatalf("records: %+v", recs)
	}
}

func TestBudgetExhaustedAtStart(t *testing.T) {
	drainCtx := simContext(t, nil, nil, "")
	drainCtx["budgets"] = []any{
		map[string]any{"scope": "lg_cv_sim", "cap_minor": 100, "spent_minor": 100, "found": true},
		map[string]any{"scope": "lg_run_rn_sim", "cap_minor": 50, "spent_minor": 0, "found": true},
	}
	sim := simcore.New(drainCtx)
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeStopped || rep.Reason != ReasonBudgetExhausted || rep.Finished {
		t.Fatalf("budget: %+v %v (want paused, unfinished)", rep, err)
	}
	// Paused before spending anything: no model call, no turns, no finish.
	if f.Remaining() != 1 || len(sim.Opens()) != 0 || len(sim.Finishes()) != 0 {
		t.Fatalf("spent work against exhaustion: model=%d opens=%v fin=%v",
			f.Remaining(), sim.Opens(), sim.Finishes())
	}
}

func TestBudgetExhaustedMidRun(t *testing.T) {
	fresh := simContext(t, nil, nil, "")
	spent := simContext(t, nil, nil, "")
	spent["budgets"] = []any{
		map[string]any{"scope": "lg_cv_sim", "cap_minor": 100, "spent_minor": 100, "found": true},
	}
	sim := simcore.New(fresh)
	// Drain serves fresh; the first refresh sees exhaustion.
	sim.ContextFn = func() map[string]any { return spent }
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	var script []model.ScriptedTurn
	for range 5 {
		script = append(script, model.ScriptedTurn{Resp: model.Response{Text: "t",
			StopReason: model.StopToolUse,
			ToolCalls:  []model.ToolCall{{Name: v1.ToolKBLookup, Input: json.RawMessage(`{"query":"x","top_k":1}`)}}}})
	}
	f := model.NewFake(script, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeStopped || rep.Reason != ReasonBudgetExhausted || rep.Finished {
		t.Fatalf("mid-run: %+v %v", rep, err)
	}
	if rep.Turns != 1 {
		t.Fatalf("turns=%d (want 1 executed before exhaustion)", rep.Turns)
	}
}

func TestBudgetCorrupt(t *testing.T) {
	drainCtx := simContext(t, nil, nil, "")
	drainCtx["budgets"] = []any{
		map[string]any{"scope": "lg_cv_sim", "cap_minor": -5, "spent_minor": 0, "found": true},
	}
	sim := simcore.New(drainCtx)
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	// Corrupt ledger data is persistent (loud): error report, finished stopped.
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err == nil || rep.Outcome != OutcomeError || rep.Reason != "budgets" || !rep.Finished {
		t.Fatalf("corrupt: %+v %v", rep, err)
	}
	if fin := sim.Finishes(); len(fin) != 1 || fin[0][1] != "budgets" {
		t.Fatalf("finishes: %+v", fin)
	}
}

func TestBudgetUnfoundIgnored(t *testing.T) {
	drainCtx := simContext(t, nil, nil, "")
	drainCtx["budgets"] = []any{
		map[string]any{"scope": "lg_cv_sim", "found": false},
		map[string]any{"scope": "lg_run_rn_sim", "cap_minor": 100, "spent_minor": 99, "found": true},
	}
	sim := simcore.New(drainCtx)
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeDone {
		t.Fatalf("unfound: %+v %v (want proceed)", rep, err)
	}
}

func TestProgressBodiesAccurate(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "b", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")},
			Usage:     v1.Usage{TokensIn: 100, TokensOut: 20, ModelCalls: 1, ToolCalls: 1}}},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete,
			Usage: v1.Usage{TokensIn: 30, TokensOut: 5, ModelCalls: 1}}},
	}, "")
	if _, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Progress posts exact cumulative actuals (turn-1 post +
	// final post after completion, so the row holds complete
	// actuals for reclaim seeding — not just the report).
	bodies := sim.ProgressBodies()
	if len(bodies) != 2 {
		t.Fatalf("posts: %d (want 2)", len(bodies))
	}
	var first, last map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(bodies[1]), &last); err != nil {
		t.Fatal(err)
	}
	if first["model_calls"] != float64(1) || first["input_tokens"] != float64(100) ||
		first["output_tokens"] != float64(20) || first["tool_calls"] != float64(1) {
		t.Fatalf("turn-1 usage: %v", first)
	}
	if last["model_calls"] != float64(2) || last["input_tokens"] != float64(130) ||
		last["output_tokens"] != float64(25) || last["tool_calls"] != float64(1) {
		t.Fatalf("final usage: %v", last)
	}
}

func TestPauseResumeContinues(t *testing.T) {
	// MaxTurns=1 pauses after turn 1 (unfinished); a second process
	// against the same Core converges turn-1 and completes — pause
	// is progress-preserving, not terminal.
	sim := simcore.New(simContext(t, nil, nil, ""))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	script1 := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "b", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")},
			Usage:     v1.Usage{TokensIn: 100, TokensOut: 20, ModelCalls: 1, ToolCalls: 1}}},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	// Run2's model sees the replayed booking-ok in its prompt and
	// finishes (a fake cannot genuinely read history; the prompt
	// CARRYING that history is proven by TestPromptDeterminism —
	// the loop behavior under test is skip-completed + advance).
	script2 := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "already booked, done", StopReason: model.StopComplete,
			Usage: v1.Usage{TokensIn: 10, TokensOut: 5, ModelCalls: 1}}},
	}, "")
	lim := Limits{MaxTurns: 1, MaxToolCalls: 20, MaxTokens: 1 << 20,
		MaxWallTime: 30 * time.Second, ModelTimeout: 5 * time.Second,
		MaxRetries: 2, RetryBaseDelay: time.Millisecond}
	rep1, err := testLoop(t, sim, srv, script1, lim).Run(context.Background())
	if err != nil || rep1.Outcome != OutcomeStopped || rep1.Reason != ReasonMaxTurns || rep1.Finished {
		t.Fatalf("run1: %+v %v (want paused)", rep1, err)
	}
	// Evolve served state like a real Core (checkpoint + outcomes +
	// usage from run1's posts): run2 replays with outcomes served,
	// skips the completed call, and advances.
	sim.EvolveDrainCtx()
	rep2, err := testLoop(t, sim, srv, script2, lim).Run(context.Background())
	if err != nil || rep2.Outcome != OutcomeDone || !rep2.Finished {
		t.Fatalf("run2: %+v %v (want done)", rep2, err)
	}
	// turn-1 recorded once (replay resubmits, never re-mints);
	// exactly one effect across both processes; one finish (the
	// pause never finished); the completed call never re-recorded.
	if opens := sim.Opens(); len(opens) != 1 || opens[0][0] != "turn-1" {
		t.Fatalf("opens: %+v", opens)
	}
	if n := sim.EffectCount(); n != 1 {
		t.Fatalf("effects: %d", n)
	}
	if fin := sim.Finishes(); len(fin) != 1 || fin[0][0] != "done" {
		t.Fatalf("finishes: %+v", fin)
	}
	if recs := sim.Records(); len(recs) != 1 {
		t.Fatalf("records: %+v (want single first-wins record)", recs)
	}
	// Usage seeded from run1's post (100/20) plus run2's own
	// completion turn (10/5): proves the row round-trips.
	if rep2.TokensIn != 110 || rep2.TokensOut != 25 {
		t.Fatalf("run2 usage: %+v (want seeded 110/25)", rep2)
	}
}

func TestFencedStopsAndCancels(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	// Beat 1 ok, beat 2 fenced (~20ms in): the run must stop
	// FENCED with nil error, and the in-flight 5s model call must
	// die at once (cancel propagation, not timeout-wait).
	sim.BeatQueue = []int{200, 403}
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "slow"}, Latency: 5 * time.Second},
	}, "")
	start := time.Now()
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeFenced {
		t.Fatalf("fence: %+v %v (want fenced, nil error)", rep, err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("fence took %v (in-flight work not canceled)", elapsed)
	}
	if f.Remaining() != 0 {
		t.Fatalf("model script untouched (call never started?)")
	}
	// Fenced runs never finish (Core owns post-takeover truth).
	if len(sim.Finishes()) != 0 {
		t.Fatalf("fenced run finished: %+v", sim.Finishes())
	}
}

func TestFencedProposal(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	sim.SubmitQ = []int{403}
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "b", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")}}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeFenced {
		t.Fatalf("proposal fence: %+v %v", rep, err)
	}
	// Fenced calls record NOTHING (replay would redo; takeover owns it).
	if len(sim.Records()) != 0 {
		t.Fatalf("fenced call recorded: %+v", sim.Records())
	}
}

func TestReplayRecovery(t *testing.T) {
	// Turn 1 checkpointed with 2 calls; tc_1_0 completed (ok),
	// tc_1_1 open. The replacement must resubmit turn-1 verbatim,
	// execute ONLY tc_1_1, then continue with turn-2.
	intent := `{"text":"book it","calls":[{"tool":"book","input":{"slot":"s"}}],"model_ref":"m","stop_reason":"tool_use"}`
	cp := []map[string]any{
		{"turn_seq": 1, "tool_idx": 0, "tool_call_id": "tc_1_0", "tool": "book",
			"input":  `{"slot":"room@2030-01-01T10:00:00Z","contact_ref":"ct","idempotency_key":"ik-a"}`,
			"intent": intent, "attempt_key": "turn-1"},
		{"turn_seq": 1, "tool_idx": 1, "tool_call_id": "tc_1_1", "tool": "respond",
			"input":  `{"channel":"chat","body":"hi","idempotency_key":"ik-b"}`,
			"intent": intent, "attempt_key": "turn-1"},
	}
	res := []map[string]any{
		{"tool_call_id": "tc_1_0", "tool": "book", "outcome": "ok", "receipt_id": "rc_old"},
	}
	sim := simcore.New(simContext(t, cp, res, `{"model_calls":1,"input_tokens":50,"output_tokens":10,"tool_calls":1,"usd_micro":0}`))
	// The sim must know the recorded turn (it "committed" before death).
	normSrc := `{"calls":[{"tool":"book","input":{"slot":"room@2030-01-01T10:00:00Z","contact_ref":"ct","idempotency_key":"ik-a"}},{"tool":"respond","input":{"channel":"chat","body":"hi","idempotency_key":"ik-b"}}]}`
	sim.PreloadTurn("turn-1", 1, intent, simcore.NormCalls([]byte(normSrc)), []string{"tc_1_0", "tc_1_1"})
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "done after replay", StopReason: model.StopComplete,
			Usage: v1.Usage{TokensIn: 5, TokensOut: 5, ModelCalls: 1}}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeDone {
		t.Fatalf("replay: %+v %v", rep, err)
	}
	// Usage seeded (50/10) + fresh (5/5); old receipt recovered.
	if rep.TokensIn != 55 || rep.TokensOut != 15 {
		t.Fatalf("seeded usage: %+v", rep)
	}
	found := false
	for _, rc := range rep.Receipts {
		if rc == "rc_old" {
			found = true
		}
	}
	if !found {
		t.Fatalf("old receipt lost: %+v", rep.Receipts)
	}
	// Resubmitted turn-1 verbatim (same key recorded in opens? No —
	// resubmits don't append to opens (only new keys do). Assert no
	// NEW turn-1 mint: opens must contain only turn-2.
	for _, o := range sim.Opens() {
		if o[0] == "turn-1" {
			t.Fatalf("turn-1 re-minted (replay forked): %+v", sim.Opens())
		}
	}
	// Completed tc_1_0 got ZERO new records; open tc_1_1 got one.
	for _, r := range sim.Records() {
		if r[0] == "tc_1_0" {
			t.Fatalf("completed call re-recorded: %+v", sim.Records())
		}
	}
	n11 := 0
	for _, r := range sim.Records() {
		if r[0] == "tc_1_1" && r[1] == "ok" {
			n11++
		}
	}
	if n11 != 1 {
		t.Fatalf("tc_1_1 records: %+v", sim.Records())
	}
}

func TestDuplicateDeliveryConverges(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	// First submit dies in transport (500); the retry resubmits the
	// identical envelope and converges on ONE effect.
	sim.SubmitQ = []int{500, 200}
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "b", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")}}},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeDone {
		t.Fatalf("dup: %+v %v", rep, err)
	}
	if len(sim.Submits()) != 2 {
		t.Fatalf("submits: %+v (want 2 attempts)", sim.Submits())
	}
	if sim.Submits()[0] != sim.Submits()[1] {
		t.Fatalf("retry changed identity: %+v", sim.Submits())
	}
	if sim.EffectCount() != 1 {
		t.Fatalf("effects: %d (want exactly 1)", sim.EffectCount())
	}
	if len(sim.Records()) != 1 || sim.Records()[0][1] != "ok" {
		t.Fatalf("records: %+v", sim.Records())
	}
}

func TestRefusedRecordsAndContinues(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	sim.SubmitQ = []int{409} // Core conflict (slot taken): terminal for the call
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "b", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")}}},
		{Resp: model.Response{Text: "ok escalating instead", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeDone || rep.Turns != 1 || rep.ModelCalls != 2 {
		t.Fatalf("refused: %+v %v (want continue to model turn 2)", rep, err)
	}
	if f.Remaining() != 0 {
		t.Fatalf("second model turn never ran")
	}
	if len(sim.Records()) != 1 || sim.Records()[0][1] != "refused" {
		t.Fatalf("records: %+v (want recorded refusal)", sim.Records())
	}
	if sim.EffectCount() != 0 {
		t.Fatalf("refused proposal created effects: %v", sim.EffectCount())
	}
}

func TestPersistentErrorFinishesStopped(t *testing.T) {
	// Corrupt knowledge (content ≠ digest): persistent — the run
	// finishes as stopped (no poison redrains) while the report
	// stays error/knowledge.
	drainCtx := simContext(t, nil, nil, "")
	drainCtx["knowledge"] = map[string]any{"digest": simDigest([]byte("real")), "content": "tampered"}
	sim := simcore.New(drainCtx)
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err == nil || rep.Outcome != OutcomeError || rep.Reason != "knowledge" || !rep.Finished {
		t.Fatalf("persistent: %+v %v (want error + finished)", rep, err)
	}
	if len(sim.Finishes()) != 1 || sim.Finishes()[0][0] != "stopped" || sim.Finishes()[0][1] != "knowledge" {
		t.Fatalf("finishes: %+v", sim.Finishes())
	}
	if len(sim.Opens()) != 0 {
		t.Fatalf("persistent failure opened turns: %+v", sim.Opens())
	}
	if f.Remaining() != 1 {
		t.Fatalf("model ran despite corrupt knowledge")
	}
}

func TestReportHoldsNoContent(t *testing.T) {
	const canary = "CANARY-USER-alice-secret"
	drainCtx := simContext(t, nil, nil, "")
	drainCtx["messages"] = map[string]any{"recent": []any{
		map[string]any{"id": "m1", "direction": "in", "channel": "chat",
			"thread_ref": "", "body": "book for " + canary},
	}, "total": 1, "truncated": false}
	sim := simcore.New(drainCtx)
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "noting " + canary, StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rep)
	if strings.Contains(string(raw), canary) {
		t.Fatalf("report leaks user content: %s", raw)
	}
}

func TestPromptDeterminism(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	l := testLoop(t, sim, srv, f, Limits{})
	// Structural assertions on a hand-built state (same state =
	// same bytes; all sections present).
	st := &runState{loop: l, outcomes: map[string]recordedOutcome{}}
	kb := []byte(simKB)
	st.kb = mustLoad(t, kb, "corpus:v1:kb")
	st.pol = mustLoad(t, []byte(simPol), "corpus:v1:pol")
	raw, err := json.Marshal(sim.DrainCtx)
	if err != nil {
		t.Fatal(err)
	}
	var cx client.Context
	if err := json.Unmarshal(raw, &cx); err != nil {
		t.Fatal(err)
	}
	st.drain = client.DrainResult{RunID: "r", Context: cx}
	st.cx = cx
	st.outcomes["tc_1_0"] = recordedOutcome{Tool: "book", Outcome: "ok", ReceiptID: "rc_1"}
	p1 := buildPrompt(st)
	p2 := buildPrompt(st)
	if p1 != p2 {
		t.Fatal("prompt nondeterministic")
	}
	for _, want := range []string{"p5-system-v1", "read-only", simDigest(kb),
		"book me a room", "turns 0/5", "TOOLS", "advisory",
		"tc_1_0 book -> ok (receipt rc_1)", "Core-enforced"} {
		if !strings.Contains(p1, want) {
			t.Fatalf("prompt misses %q", want)
		}
	}
}

func mustLoad(t *testing.T, content []byte, ref string) knowledge.Loaded {
	t.Helper()
	d := simDigest(content)
	got, err := knowledge.Load(knowledge.Served{Ref: ref, Digest: d, Content: content},
		knowledge.Pins{Policy: knowledge.Pin{Ref: ref, Digest: d},
			Knowledge: knowledge.Pin{Ref: ref, Digest: d}})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestNoWork(t *testing.T) {
	sim := simcore.New(simContext(t, nil, nil, ""))
	sim.DrainStatus = 404
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	rep, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background())
	if err != nil || rep.Outcome != OutcomeNoWork {
		t.Fatalf("nowork: %+v %v", rep, err)
	}
	if f.Remaining() != 1 {
		t.Fatal("model ran with no work")
	}
}

func TestDiskAudit(t *testing.T) {
	// Nothing authoritative touches disk: run the loop with cwd +
	// HOME in a temp dir and prove both stay empty.
	dir := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(cwd) }()
	t.Setenv("HOME", dir)
	sim := simcore.New(simContext(t, nil, nil, ""))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	f := model.NewFake([]model.ScriptedTurn{
		{Resp: model.Response{Text: "b", StopReason: model.StopToolUse,
			ToolCalls: []model.ToolCall{bookCall("room@2030-01-01T10:00:00Z")}}},
		{Resp: model.Response{Text: "ok", StopReason: model.StopComplete}},
	}, "")
	if _, err := testLoop(t, sim, srv, f, Limits{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var leftovers []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			leftovers = append(leftovers, p)
		}
		return nil
	})
	if len(leftovers) != 0 {
		t.Fatalf("disk writes: %v", leftovers)
	}
}

// TestAgentLibsHaveNoOS pins statelessness statically: no os import
// in any agent library package (turn, client, tools, model,
// knowledge). The entrypoint alone may use os (args/env/exit),
// pinned separately to no file writes.
func TestAgentLibsHaveNoOS(t *testing.T) {
	for _, dir := range []string{".", "../client", "../tools", "../model", "../knowledge"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			for _, banned := range []string{`"os"`, `"os/exec"`, `"path/filepath"`, `"io/ioutil"`} {
				if strings.Contains(string(raw), banned) {
					t.Fatalf("%s/%s contains %q (libs must be disk-free)", dir, e.Name(), banned)
				}
			}
		}
	}
}
