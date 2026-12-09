package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/knowledge"
	"github.com/PithomLabs/miniapps/distance/agent/tools"
)

// recordedOutcome is one known tool outcome (recovered or fresh).
type recordedOutcome struct {
	Tool      string
	Outcome   string
	ReceiptID string
}

// runState carries one claimed run's mutable progress (single
// goroutine owns it; the beat goroutine only cancels via ctx).
type runState struct {
	loop   *Loop
	drain  client.DrainResult
	cx     client.Context // current context (drain's, refreshed per turn)
	kb     knowledge.Loaded
	pol    knowledge.Loaded
	runner *tools.Runner

	usage    client.UsageReport
	receipts map[string]bool
	outcomes map[string]recordedOutcome // tool_call_id -> outcome
	turns    int
	tools    int
	maxSeq   int64
	start    time.Time
}

// seedFromContext recovers claimed usage, receipts, and outcomes
// from Core truth (reclaim continues the dead agent's counters).
func (s *runState) seedFromContext(cx client.Context) error {
	if cx.Run.Usage != "" {
		var u struct {
			ModelCalls   int64 `json:"model_calls"`
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
			ToolCalls    int64 `json:"tool_calls"`
			USDMicro     int64 `json:"usd_micro"`
		}
		if err := json.Unmarshal([]byte(cx.Run.Usage), &u); err != nil {
			return fmt.Errorf("turn: run usage %q: %w", cx.Run.Usage, err)
		}
		if u.ModelCalls < 0 || u.InputTokens < 0 || u.OutputTokens < 0 || u.ToolCalls < 0 || u.USDMicro < 0 {
			return fmt.Errorf("turn: run usage has negative counters: %q", cx.Run.Usage)
		}
		s.usage = client.UsageReport{ModelCalls: u.ModelCalls, InputTokens: u.InputTokens,
			OutputTokens: u.OutputTokens, ToolCalls: u.ToolCalls, USDMicro: u.USDMicro}
	}
	for _, t := range cx.ToolResults {
		if t.ToolCallID == "" || t.Outcome == "" {
			continue // recorded-but-incomplete rows replay fresh
		}
		s.outcomes[t.ToolCallID] = recordedOutcome{Tool: t.Tool, Outcome: t.Outcome, ReceiptID: t.ReceiptID}
		if t.ReceiptID != "" {
			s.receipts[t.ReceiptID] = true
		}
	}
	for _, c := range cx.Checkpoint {
		if c.TurnSeq > s.maxSeq {
			s.maxSeq = c.TurnSeq
		}
	}
	return nil
}

// run replays open turns, then loops new turns to a terminal
// outcome. beatErr carries the heartbeat goroutine's terminal
// error (fencing surfaces here while blocked elsewhere).
func (s *runState) run(ctx context.Context, beatErr <-chan error) (string, string, error, *finishIntent) {
	// Cooperative budget gate FIRST (drain context): never spend
	// model calls or proposals against an exhausted ledger.
	if err := checkBudgets(s.cx.Budgets); err != nil {
		return s.classify(ctx, beatErr, err)
	}
	if err := s.replayOpen(ctx); err != nil {
		return s.classify(ctx, beatErr, err)
	}
	for {
		if err := s.checkLimits(); err != nil {
			return s.classify(ctx, beatErr, err)
		}
		done, err := s.oneTurn(ctx)
		if err != nil {
			return s.classify(ctx, beatErr, err)
		}
		if done {
			// Final usage post (the completing turn spent model
			// tokens too — the row must hold complete actuals,
			// not just the report, so reclaim seeds exactly).
			if err := s.reportProgress(ctx); err != nil {
				return s.classify(ctx, beatErr, err)
			}
			return OutcomeDone, "", nil, &finishIntent{outcome: "done"}
		}
	}
}

// classify maps a run error to (outcome, reason, returned error).
// Fencing (direct or via the beat) stops the run WITHOUT a Go
// error (control flow). Run-context death maps by cause (wall /
// beat / parent). Anything else with a LIVE run context is a
// genuine failure — notably NOT cancellation (a wrapped
// DeadlineExceeded from an exhausted per-call timeout must not
// masquerade as a wall stop, so liveness decides, never the wrap).
func (s *runState) classify(ctx context.Context, beatErr <-chan error, err error) (string, string, error, *finishIntent) {
	if isFenced(err) || isFenced(nonBlocking(beatErr)) {
		return OutcomeFenced, "fenced", nil, nil
	}
	if ctx.Err() != nil {
		if s.loop.now().Sub(s.start) >= s.loop.cfg.Limits.MaxWallTime {
			// Per-process time bound: resumable (reclaim continues).
			return OutcomeStopped, ReasonWallTime, nil, nil
		}
		// A beat error that merely MIRRORS run death (ctx
		// Canceled/DeadlineExceeded — e.g., parent cancel killed
		// an in-flight renew) is not a beat failure: fall through
		// to canceled. Only non-ctx beat errors (fencing handled
		// above; e.g., Core 500s) report heartbeat failure.
		if beat := nonBlocking(beatErr); beat != nil &&
			!errors.Is(beat, context.Canceled) && !errors.Is(beat, context.DeadlineExceeded) {
			return OutcomeError, "heartbeat", fmt.Errorf("turn: heartbeat: %w", beat), nil
		}
		// Canceled (parent going away): NO finish — reclaim resumes.
		return OutcomeStopped, ReasonCanceled, nil, nil
	}
	if errors.Is(err, errModelRefused) {
		return OutcomeStopped, ReasonModelRefused, nil, &finishIntent{outcome: "stopped", reason: ReasonModelRefused}
	}
	if errors.Is(err, errModelError) {
		return OutcomeStopped, ReasonModelError, nil, &finishIntent{outcome: "stopped", reason: ReasonModelError}
	}
	var stop stopError
	if errors.As(err, &stop) {
		return OutcomeStopped, string(stop), nil, &finishIntent{outcome: "stopped", reason: string(stop)}
	}
	var pause pauseError
	if errors.As(err, &pause) {
		// Resumable stop (per-process bounds, wall, budget,
		// cancel-equivalents): NO finish — reclaim continues
		// (turns/tools), retries after top-up (budget), or
		// resumes after restart.
		return OutcomeStopped, string(pause), nil, nil
	}
	var perr *persistentError
	if errors.As(err, &perr) {
		// Persistent failure: report error (truth) but finish as
		// stopped (no poison-loop through redrains).
		return OutcomeError, perr.reason, err, &finishIntent{outcome: "stopped", reason: perr.reason}
	}
	return OutcomeError, "run", err, nil
}

func nonBlocking(ch <-chan error) error {
	select {
	case err := <-ch:
		return err
	default:
		return nil
	}
}

func isFenced(err error) bool {
	return errors.Is(err, client.ErrFenced) || errors.Is(err, tools.ErrFenced)
}

// stopError is a terminal stop (carries the Reason; the run
// finishes). pauseError is a resumable stop (same report shape,
// but NO finish — reclaim continues or retries).
type stopError string

func (e stopError) Error() string { return string(e) }

type pauseError string

func (e pauseError) Error() string { return string(e) }

func (s *runState) checkLimits() error {
	l := s.loop.cfg.Limits
	switch {
	case s.turns >= l.MaxTurns:
		// Per-process work bound: the next reclaim continues
		// from the checkpoint (bounded work per process,
		// progress persists).
		return pauseError(ReasonMaxTurns)
	case s.tools >= l.MaxToolCalls:
		return pauseError(ReasonMaxTools)
	case s.usage.InputTokens+s.usage.OutputTokens >= l.MaxTokens:
		// Usage-seeded (global monotonic): reclaim would stop
		// again immediately — terminal, not a redrain loop.
		return stopError(ReasonMaxTokens)
	}
	return nil
}

// checkBudgets obeys Core's ledger verdicts (no second ledger:
// the agent never computes spend — it reads found scopes and
// stops gracefully when Core reports exhaustion, leaving the run
// for reclaim after top-up). Negative counters are Core data
// corruption (persistent, loud — consistent with usage-seed).
func checkBudgets(budgets []client.Budget) error {
	for _, b := range budgets {
		if !b.Found {
			continue
		}
		if b.CapMinor < 0 || b.SpentMinor < 0 {
			return &persistentError{reason: "budgets",
				err: fmt.Errorf("turn: budget %q has negative counters", b.Scope)}
		}
		if b.SpentMinor >= b.CapMinor {
			return pauseError(ReasonBudgetExhausted)
		}
	}
	return nil
}

// openTurn groups one checkpointed turn for replay.
type openTurn struct {
	seq    int64
	key    string
	intent string
	calls  []replayCall
}

// replayCall is one recorded call awaiting an outcome.
type replayCall struct {
	id    string
	tool  string
	input string
}

// replayOpen resubmits every turn with outcome-less calls, using
// recorded keys + intents + the FULL recorded call list (resubmit
// compares full content — a subset would 409), then executes only
// the calls still lacking outcomes. Core returns the SAME stable
// identities — replays never mint fresh effects.
func (s *runState) replayOpen(ctx context.Context) error {
	bySeq := map[int64]*openTurn{}
	full := map[int64][]client.TurnCall{}
	var seqs []int64
	for _, c := range s.drain.Context.Checkpoint {
		t, ok := bySeq[c.TurnSeq]
		if !ok {
			t = &openTurn{seq: c.TurnSeq, key: c.AttemptKey, intent: c.Intent}
			bySeq[c.TurnSeq] = t
			seqs = append(seqs, c.TurnSeq)
		}
		full[c.TurnSeq] = append(full[c.TurnSeq],
			client.TurnCall{Tool: c.Tool, Input: json.RawMessage(c.Input)})
		if _, done := s.outcomes[c.ToolCallID]; !done {
			t.calls = append(t.calls, replayCall{id: c.ToolCallID, tool: c.Tool, input: c.Input})
		}
	}
	sort.Slice(seqs, func(a, b int) bool { return seqs[a] < seqs[b] })
	for _, seq := range seqs {
		t := bySeq[seq]
		if len(t.calls) == 0 {
			continue // fully completed turn: outcomes already recovered
		}
		if s.turns >= s.loop.cfg.Limits.MaxTurns {
			return stopError(ReasonMaxTurns)
		}
		if t.key == "" {
			return fmt.Errorf("turn: turn %d misses attempt key", seq)
		}
		turn, err := s.loop.cfg.Client.OpenTurn(ctx, s.drain.Token, s.drain.Tenant,
			s.drain.RunID, t.key, json.RawMessage(t.intent), s.loop.cfg.ModelRef, full[seq])
		if err != nil {
			return fmt.Errorf("turn: replay resubmit %d: %w", seq, err)
		}
		// The resubmit MUST return the recorded identities —
		// anything else means Core forked the checkpoint
		// (persistent: the same fork would poison every reclaim).
		if turn.Seq != seq || len(turn.Assignments) != len(full[seq]) {
			return &persistentError{reason: "checkpoint-fork", err: fmt.Errorf(
				"turn: replay %d returned seq %d x %d (want %d x %d)",
				seq, turn.Seq, len(turn.Assignments), seq, len(full[seq]))}
		}
		want := map[string]bool{}
		for _, c := range s.drain.Context.Checkpoint {
			if c.TurnSeq == seq {
				want[c.ToolCallID] = true
			}
		}
		for _, a := range turn.Assignments {
			if !want[a.ToolCallID] {
				return &persistentError{reason: "checkpoint-fork", err: fmt.Errorf(
					"turn: replay %d minted %q (want recorded identities)", seq, a.ToolCallID)}
			}
		}
		s.turns++
		for _, c := range t.calls {
			if err := s.executeCall(ctx, c.id, v1.Tool(c.tool), json.RawMessage(c.input)); err != nil {
				return err
			}
		}
		if err := s.reportProgress(ctx); err != nil {
			return err
		}
	}
	return nil
}
