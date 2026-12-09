package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/model"
	"github.com/PithomLabs/miniapps/distance/agent/tools"
)

// Internal model stop signals (mapped to stop reasons by classify).
var (
	errModelRefused = errors.New("turn: model refused")
	errModelError   = errors.New("turn: model error")
)

// intentDoc is the normalized model response persisted at the
// checkpoint BEFORE any consequential proposal (replay resubmits
// these bytes verbatim — byte-stability is structural: marshal
// once per turn).
type intentDoc struct {
	Text     string       `json:"text"`
	Calls    []intentCall `json:"calls"`
	ModelRef string       `json:"model_ref"`
	Stop     string       `json:"stop_reason"`
}

type intentCall struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// oneTurn runs one NEW model turn: prompt, complete (bounded
// retry), validate, checkpoint, execute, record, report. Returns
// done=true when the model completed (final text, no calls).
func (s *runState) oneTurn(ctx context.Context) (bool, error) {
	// Fresh context from the second execution on (the drain's is
	// current for the first): budgets may have exhausted and new
	// messages may have arrived mid-run. Checkpoint reads stay
	// drain-time (only this loop mutates them — fencing forbids a
	// second writer).
	if s.turns > 0 {
		cx, err := s.loop.cfg.Client.Context(ctx, s.drain.Token, s.drain.Tenant, s.drain.RunID)
		if err != nil {
			return false, fmt.Errorf("turn: refresh: %w", err)
		}
		s.cx = cx
	}
	if err := checkBudgets(s.cx.Budgets); err != nil {
		return false, err
	}
	key := fmt.Sprintf("turn-%d", s.maxSeq+1)
	prompt := buildPrompt(s)
	resp, err := s.completeModel(ctx, prompt)
	if err != nil {
		return false, err
	}
	s.usage.ModelCalls++
	s.usage.InputTokens += resp.Usage.TokensIn
	s.usage.OutputTokens += resp.Usage.TokensOut
	if s.usage.InputTokens+s.usage.OutputTokens >= s.loop.cfg.Limits.MaxTokens {
		// Over budget: stop WITHOUT checkpointing (the turn
		// evaporates; a reclaim re-seeds over-budget from the run
		// row and stops again before spending — no model loop).
		return false, stopError(ReasonMaxTokens)
	}
	if err := validateModelCalls(resp.ToolCalls); err != nil {
		return false, err
	}
	if resp.StopReason == model.StopComplete || len(resp.ToolCalls) == 0 {
		return true, nil
	}
	intent, calls, err := intentBytes(s.loop.cfg.ModelRef, resp)
	if err != nil {
		return false, &persistentError{reason: "intent", err: fmt.Errorf("turn: intent: %w", err)}
	}
	turn, err := s.loop.cfg.Client.OpenTurn(ctx, s.drain.Token, s.drain.Tenant,
		s.drain.RunID, key, intent, s.loop.cfg.ModelRef, calls)
	if err != nil {
		return false, fmt.Errorf("turn: open %s: %w", key, err)
	}
	if len(turn.Assignments) != len(resp.ToolCalls) {
		return false, fmt.Errorf("turn: open %s assigned %d (want %d)", key, len(turn.Assignments), len(resp.ToolCalls))
	}
	s.turns++
	if turn.Seq > s.maxSeq {
		s.maxSeq = turn.Seq
	}
	for i, a := range turn.Assignments {
		if s.tools >= s.loop.cfg.Limits.MaxToolCalls {
			return false, stopError(ReasonMaxTools)
		}
		if err := s.executeCall(ctx, a.ToolCallID, resp.ToolCalls[i].Name, resp.ToolCalls[i].Input); err != nil {
			return false, err
		}
	}
	return false, s.reportProgress(ctx)
}

// intentBytes marshals one normalized response (once per turn).
func intentBytes(modelRef string, resp model.Response) (json.RawMessage, []client.TurnCall, error) {
	doc := intentDoc{Text: resp.Text, ModelRef: modelRef, Stop: resp.StopReason}
	var calls []client.TurnCall
	for _, c := range resp.ToolCalls {
		doc.Calls = append(doc.Calls, intentCall{Tool: string(c.Name), Input: c.Input})
		calls = append(calls, client.TurnCall{Tool: string(c.Name), Input: c.Input})
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, err
	}
	return raw, calls, nil
}

// validateModelCalls refuses unknown tools and non-object inputs
// BEFORE checkpointing (garbage never reaches Core; the model is
// never trusted to extend the tool set).
func validateModelCalls(calls []model.ToolCall) error {
	for _, c := range calls {
		switch c.Name {
		case v1.ToolKBLookup, v1.ToolExtractFields, v1.ToolCheckAvailability,
			v1.ToolBook, v1.ToolEscalate, v1.ToolRespond:
		default:
			return fmt.Errorf("%w: unknown tool %q", errModelError, string(c.Name))
		}
		var obj map[string]any
		if err := json.Unmarshal(c.Input, &obj); err != nil {
			return fmt.Errorf("%w: %q input not an object: %v", errModelError, string(c.Name), err)
		}
	}
	return nil
}

// completeModel runs one model call with per-call timeout and
// bounded transient retry (rate-limit honors RetryAfter when
// longer; outage backs off; provider refusal stops; ctx ends the
// run). Only SERVED responses accrue usage (failures are unbilled).
func (s *runState) completeModel(ctx context.Context, prompt string) (model.Response, error) {
	l := s.loop.cfg.Limits
	delay := l.RetryBaseDelay
	if delay <= 0 {
		delay = 100 * time.Millisecond
	}
	for attempt := 0; ; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, l.ModelTimeout)
		resp, err := s.loop.cfg.Model.Complete(callCtx, model.Request{
			Prompt: prompt, ModelRef: s.loop.cfg.ModelRef,
			Tools: []v1.Tool{v1.ToolKBLookup, v1.ToolExtractFields, v1.ToolCheckAvailability,
				v1.ToolBook, v1.ToolEscalate, v1.ToolRespond},
		})
		cancel()
		if err == nil {
			return resp, nil
		}
		// Run-level death is final (wall/beat/parent); a bare
		// call timeout with a live run is transient.
		if ctx.Err() != nil {
			return model.Response{}, ctx.Err()
		}
		if errors.Is(err, model.ErrProviderRefused) {
			return model.Response{}, errModelRefused
		}
		wait, retryable := modelBackoff(err, delay)
		if !retryable || attempt >= l.MaxRetries {
			return model.Response{}, fmt.Errorf("turn: model: %w", err)
		}
		if err := sleepOrDone(ctx, wait); err != nil {
			return model.Response{}, err
		}
		delay *= 2
	}
}

// modelBackoff classifies a model failure: rate-limit/outage (and
// call timeouts) retry with a delay; anything else is final.
func modelBackoff(err error, base time.Duration) (time.Duration, bool) {
	var rl *model.RateLimitError
	if errors.As(err, &rl) {
		if rl.RetryAfter > base {
			return rl.RetryAfter, true
		}
		return base, true
	}
	if errors.Is(err, model.ErrOutage) || errors.Is(err, context.DeadlineExceeded) {
		return base, true
	}
	return 0, false
}

func sleepOrDone(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// executeCall runs one checkpointed call through the tools Runner
// (transient seam failures retry bounded — proposal resubmits
// rebuild identical key fields and converge) and records the
// outcome. Promotion logic: success/refused RECORD (terminal
// truth); transport failure records NOTHING (replay redoes the
// unrecorded call); fencing/cancel aborts the run.
func (s *runState) executeCall(ctx context.Context, toolCallID string, tool v1.Tool, input json.RawMessage) error {
	l := s.loop.cfg.Limits
	delay := l.RetryBaseDelay
	if delay <= 0 {
		delay = 100 * time.Millisecond
	}
	var res tools.Result
	var err error
	for attempt := 0; ; attempt++ {
		res, err = s.runner.Exec(ctx, tools.Call{
			ToolCallID: toolCallID, Tool: tool, Input: input, TurnsLeft: l.MaxTurns - s.turns,
		})
		s.tools++
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, tools.ErrUnavailable) || attempt >= l.MaxRetries {
			break
		}
		if serr := sleepOrDone(ctx, delay); serr != nil {
			return serr
		}
		delay *= 2
	}
	if err != nil {
		if errors.Is(err, tools.ErrRefused) || errors.Is(err, tools.ErrBadInput) {
			// Terminal truth for this call: record + continue
			// (the model sees the refusal next iteration and can
			// self-correct schema violations within turn bounds).
			return s.recordOutcome(ctx, toolCallID, string(tool), "refused", "")
		}
		// Fencing/cancel/transport: record NOTHING (replay
		// redoes unrecorded calls; fencing stops the run).
		return fmt.Errorf("turn: exec %s: %w", toolCallID, err)
	}
	s.usage.ToolCalls++
	receipt := ""
	if res.Receipt != nil {
		receipt = res.Receipt.ReceiptID
		if receipt != "" {
			s.receipts[receipt] = true
		}
	}
	return s.recordOutcome(ctx, toolCallID, string(tool), "ok", receipt)
}

// recordOutcome persists one outcome and mirrors it locally (the
// recorded row is truth — repeats converge on Core's values).
func (s *runState) recordOutcome(ctx context.Context, toolCallID, tool, outcome, receipt string) error {
	ack, err := s.loop.cfg.Client.ReportToolResult(ctx, s.drain.Token, s.drain.Tenant,
		s.drain.RunID, toolCallID, outcome, receipt)
	if err != nil {
		return fmt.Errorf("turn: record %s: %w", toolCallID, err)
	}
	s.outcomes[toolCallID] = recordedOutcome{Tool: tool, Outcome: ack.Outcome, ReceiptID: ack.Receipt}
	if ack.Receipt != "" {
		s.receipts[ack.Receipt] = true
	}
	return nil
}

// reportProgress persists cumulative usage AND renews the claim
// (every turn — the renewal doubles as the liveness signal; a
// fenced renewal stops the run).
func (s *runState) reportProgress(ctx context.Context) error {
	_, err := s.loop.cfg.Client.ReportProgress(ctx, s.drain.Token, s.drain.Tenant, s.drain.RunID, s.usage)
	if err != nil {
		return fmt.Errorf("turn: progress: %w", err)
	}
	return nil
}
