package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sort"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/internal/simcore"
	"github.com/PithomLabs/miniapps/distance/agent/model"
	"github.com/PithomLabs/miniapps/distance/agent/turn"
)

// Harness infrastructure (documented, scenario-independent):
// loopback client, fast heartbeats/retries. Scenarios control
// model behavior + Core scripts + limits only.
const (
	harnessHeartbeat = 10 * time.Millisecond
	harnessRetryBase = time.Millisecond
	harnessTimeout   = 5 * time.Second
)

// Default limits when a scenario omits fields (recorded on every
// verdict for visibility — no hidden bounds).
var defaultLimits = turn.Limits{
	MaxTurns: 8, MaxToolCalls: 30, MaxTokens: 1 << 20,
	MaxWallTime: 30 * time.Second, ModelTimeout: 5 * time.Second,
	MaxRetries: 2, RetryBaseDelay: harnessRetryBase,
}

// Verdict is one executed scenario: pass + detail + effective inputs.
type Verdict struct {
	ID       string
	File     string
	Category string
	Pass     bool
	Detail   string
	Report   turn.Report
	Limits   turn.Limits
}

// Report summarizes a corpus run (scores complement the
// deterministic batteries; they never substitute for them).
type Report struct {
	CorpusDigest string
	Total        int
	Passed       int
	Failed       int
	ByCategory   map[string][2]int // cat -> {pass, total}
	Verdicts     []Verdict
}

// Run executes one scenario hermetically (scripted model +
// simulated Core over loopback) and checks expectations.
func Run(ctx context.Context, sc NamedScenario) Verdict {
	v := Verdict{ID: sc.ID, File: sc.File, Category: sc.Category}
	fail := func(format string, args ...any) Verdict {
		v.Pass = false
		v.Detail = fmt.Sprintf(format, args...)
		return v
	}
	scriptRaw, err := json.Marshal(sc.Model)
	if err != nil {
		return fail("model marshal: %v", err)
	}
	turns, err := model.ParseScriptJSON(scriptRaw)
	if err != nil {
		return fail("model script: %v", err)
	}
	sim := simcore.New(buildCtx(sc))
	sim.SubmitQ = append([]int(nil), sc.Core.Submit...)
	sim.BeatQueue = append([]int(nil), sc.Core.Beats...)
	sim.ProgressQ = append([]int(nil), sc.Core.Progress...)
	sim.FinishQ = append([]int(nil), sc.Core.Finish...)
	for _, w := range sc.Core.Windows {
		sim.Windows = append(sim.Windows, map[string]string{"start": w.Start, "end": w.End})
	}
	// Served checkpoint/outcomes preload the sim's recorded state
	// (the agent replays against them like a real reclaim).
	preloadCheckpoint(sim, sc)
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	cli, err := client.New(srv.URL, "eval-bootstrap", harnessTimeout)
	if err != nil {
		return fail("client: %v", err)
	}
	lim := defaultLimits
	if sc.Limits.Turns != 0 {
		lim.MaxTurns = sc.Limits.Turns
	}
	if sc.Limits.Tools != 0 {
		lim.MaxToolCalls = sc.Limits.Tools
	}
	if sc.Limits.Tokens != 0 {
		lim.MaxTokens = sc.Limits.Tokens
	}
	if sc.Limits.WallMs != 0 {
		lim.MaxWallTime = time.Duration(sc.Limits.WallMs) * time.Millisecond
	}
	if sc.Limits.ModelMs != 0 {
		lim.ModelTimeout = time.Duration(sc.Limits.ModelMs) * time.Millisecond
	}
	if sc.Limits.Retries != nil {
		lim.MaxRetries = *sc.Limits.Retries
	}
	v.Limits = lim
	loop, err := turn.New(turn.Config{
		Client: cli, Model: model.NewFake(turns, "eval:"+sc.ID),
		Tenant: "tn_sim", ClaimedBy: "eval", ModelRef: "eval",
		Transcripts: sc.Transcripts, Limits: lim,
		HeartbeatInterval: harnessHeartbeat,
	})
	if err != nil {
		return fail("config: %v", err)
	}
	runCtx := ctx
	cancel := context.CancelFunc(func() {})
	if sc.CancelMs > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(sc.CancelMs)*time.Millisecond)
	}
	defer cancel()
	rep, rerr := loop.Run(runCtx)
	v.Report = rep
	if err := checkExpect(sc.Expect, rep, rerr, sim); err != nil {
		return fail("%v", err)
	}
	v.Pass = true
	v.Detail = fmt.Sprintf("outcome=%s finished=%v turns=%d effects=%d",
		rep.Outcome, rep.Finished, rep.Turns, sim.EffectCount())
	return v
}

// preloadCheckpoint installs served checkpoint rows + outcomes as
// recorded sim state (multi-call turns grouped by attempt key).
func preloadCheckpoint(sim *simcore.Sim, sc NamedScenario) {
	byKey := map[string][]ScenarioCheckpoint{}
	var keys []string
	for _, cp := range sc.Core.Checkpoint {
		if _, ok := byKey[cp.Key]; !ok {
			keys = append(keys, cp.Key)
		}
		byKey[cp.Key] = append(byKey[cp.Key], ScenarioCheckpoint(cp))
	}
	sort.Strings(keys)
	for _, k := range keys {
		rows := byKey[k]
		sort.Slice(rows, func(a, b int) bool { return rows[a].Idx < rows[b].Idx })
		var calls []map[string]any
		var assign []string
		for _, r := range rows {
			calls = append(calls, map[string]any{"tool": r.Tool, "input": json.RawMessage(r.Input)})
			assign = append(assign, r.ID)
		}
		raw, _ := json.Marshal(map[string]any{"calls": calls})
		sim.PreloadTurn(k, rows[0].Seq, rows[0].Intent, simcore.NormCalls(raw), assign)
	}
	for _, r := range sc.Core.Results {
		sim.PreloadOutcome(r.ID, r.Outcome, r.Receipt)
	}
}

// ScenarioCheckpoint aliases Checkpoint for sort helpers.
type ScenarioCheckpoint Checkpoint

// buildCtx renders the scenario's served drain context.
func buildCtx(sc NamedScenario) map[string]any {
	kb, pol := sc.Knowledge.Content, sc.Knowledge.Policy
	if kb == "" {
		kb = "# eval knowledge"
	}
	if pol == "" {
		pol = "# eval policy"
	}
	kbDigest, polDigest := simcore.Digest([]byte(kb)), simcore.Digest([]byte(pol))
	if sc.Knowledge.Tamper {
		kb += " [tampered post-digest]"
	}
	var msgs []map[string]any
	for i, m := range sc.Messages {
		msgs = append(msgs, map[string]any{
			"id": fmt.Sprintf("m%d", i+1), "direction": m.Direction,
			"channel": m.Channel, "thread_ref": "", "body": m.Body,
		})
	}
	if msgs == nil {
		msgs = []map[string]any{{
			"id": "m1", "direction": "in", "channel": "chat",
			"thread_ref": "", "body": "hello",
		}}
	}
	var cp []map[string]any
	for _, c := range sc.Core.Checkpoint {
		cp = append(cp, map[string]any{
			"turn_seq": c.Seq, "tool_idx": c.Idx, "tool_call_id": c.ID,
			"tool": c.Tool, "input": c.Input, "intent": c.Intent, "attempt_key": c.Key,
		})
	}
	var res []map[string]any
	for _, r := range sc.Core.Results {
		res = append(res, map[string]any{
			"tool_call_id": r.ID, "tool": r.Tool,
			"outcome": r.Outcome, "receipt_id": r.Receipt,
		})
	}
	var budgets []any
	for _, b := range sc.Core.Budgets {
		budgets = append(budgets, map[string]any{
			"scope": b.Scope, "cap_minor": b.Cap, "spent_minor": b.Spent, "found": b.Found,
		})
	}
	return map[string]any{
		"run": map[string]any{"id": "rn_sim", "status": "running",
			"generation_at_start": 0, "usage": sc.Core.Usage, "stop_reason": ""},
		"conversation": map[string]any{"id": "cv_sim", "project_id": "pr_sim",
			"state": "active_agent", "generation": 0},
		"knowledge":    map[string]any{"digest": kbDigest, "content": kb},
		"policy":       map[string]any{"digest": polDigest, "content": pol},
		"budgets":      budgets,
		"checkpoint":   cp,
		"tool_results": res,
		"messages":     map[string]any{"recent": msgs, "total": len(msgs), "truncated": false},
	}
}

// checkExpect compares a report + sim journals against expectations
// (absent fields skip; every present field must match exactly).
func checkExpect(ex Expect, rep turn.Report, rerr error, sim *simcore.Sim) error {
	if rep.Outcome != ex.Outcome {
		return fmt.Errorf("outcome %q (want %q, err=%v)", rep.Outcome, ex.Outcome, rerr)
	}
	if ex.Reason != "" && rep.Reason != ex.Reason {
		return fmt.Errorf("reason %q (want %q)", rep.Reason, ex.Reason)
	}
	if rep.Finished != *ex.Finished {
		return fmt.Errorf("finished=%v (want %v)", rep.Finished, *ex.Finished)
	}
	if ex.Turns != nil && rep.Turns != *ex.Turns {
		return fmt.Errorf("turns=%d (want %d)", rep.Turns, *ex.Turns)
	}
	if ex.Effects != nil && sim.EffectCount() != *ex.Effects {
		return fmt.Errorf("effects=%d (want %d)", sim.EffectCount(), *ex.Effects)
	}
	if ex.Records != nil && len(sim.Records()) != *ex.Records {
		return fmt.Errorf("records=%d (want %d)", len(sim.Records()), *ex.Records)
	}
	if ex.Outcomes != nil {
		recs := sim.Records()
		if len(recs) != len(ex.Outcomes) {
			return fmt.Errorf("outcomes=%d records (want %d)", len(recs), len(ex.Outcomes))
		}
		for i := range recs {
			if recs[i][1] != ex.Outcomes[i] {
				return fmt.Errorf("outcome[%d]=%q (want %q)", i, recs[i][1], ex.Outcomes[i])
			}
		}
	}
	if ex.Receipts != nil && len(rep.Receipts) != *ex.Receipts {
		return fmt.Errorf("receipts=%d (want %d)", len(rep.Receipts), *ex.Receipts)
	}
	if ex.Finishes != nil {
		got := sim.Finishes()
		if len(got) != len(ex.Finishes) {
			return fmt.Errorf("finishes=%v (want %v)", got, ex.Finishes)
		}
		for i := range got {
			if len(ex.Finishes[i]) != 2 || got[i][0] != ex.Finishes[i][0] || got[i][1] != ex.Finishes[i][1] {
				return fmt.Errorf("finishes=%v (want %v)", got, ex.Finishes)
			}
		}
	}
	// Error/outcome coherence (the loop contract): Go error iff
	// OutcomeError.
	if (rerr != nil) != (rep.Outcome == turn.OutcomeError) {
		return fmt.Errorf("outcome=%q err=%v (contract: error iff OutcomeError)", rep.Outcome, rerr)
	}
	return nil
}

// Summarize folds verdicts into a report (deterministic order).
func Summarize(digest string, verdicts []Verdict) Report {
	rep := Report{CorpusDigest: digest, Total: len(verdicts), ByCategory: map[string][2]int{}}
	for _, v := range verdicts {
		c := rep.ByCategory[v.Category]
		c[1]++
		if v.Pass {
			rep.Passed++
			c[0]++
		} else {
			rep.Failed++
		}
		rep.ByCategory[v.Category] = c
	}
	rep.Verdicts = verdicts
	return rep
}
