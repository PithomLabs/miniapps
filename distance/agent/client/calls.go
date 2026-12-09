package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Drain atomically claims one eligible run (bootstrap credential).
// 404 (no eligible run) maps to ErrNoWork (idle, not failure).
func (c *Client) Drain(ctx context.Context, tenant, claimedBy string) (DrainResult, error) {
	var w drainWire
	err := c.do(ctx, http.MethodPost, "/v1/drain", c.bootstrap,
		map[string]string{"tenant": tenant, "claimed_by": claimedBy}, &w)
	if err != nil {
		return DrainResult{}, mapDrainErr(err)
	}
	if w.RunID == "" || w.Token == "" || w.Tenant == "" {
		return DrainResult{}, fmt.Errorf("%w: drain misses run/token/tenant", ErrMalformedResponse)
	}
	if w.Context.Run.ID == "" || w.Context.Conversation.ID == "" {
		return DrainResult{}, fmt.Errorf("%w: drain context misses run/conversation", ErrMalformedResponse)
	}
	cx := w.Context
	return DrainResult{
		RunID: w.RunID, Tenant: w.Tenant, ConversationID: w.ConversationID,
		Epoch: w.Epoch, Token: w.Token, ExpiresAt: w.ExpiresAt,
		Context: Context{
			Run: cx.Run, Conversation: cx.Conversation, Knowledge: cx.Knowledge,
			Policy: cx.Policy, Budgets: cx.Budgets, Checkpoint: cx.Checkpoint,
			ToolResults: cx.ToolResults, Messages: cx.Messages,
		},
		ClaimedBy: w.ClaimedBy,
	}, nil
}

func mapDrainErr(err error) error {
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: %v", ErrNoWork, err)
	}
	return err
}

// Context fetches the run's full agent-visible state.
func (c *Client) Context(ctx context.Context, token, tenant, run string) (Context, error) {
	var w contextWire
	if err := c.do(ctx, http.MethodGet, runPath(tenant, run, "/context"), token, nil, &w); err != nil {
		return Context{}, err
	}
	if w.Run.ID == "" || w.Conversation.ID == "" {
		return Context{}, fmt.Errorf("%w: context misses run/conversation", ErrMalformedResponse)
	}
	return Context{
		Run: w.Run, Conversation: w.Conversation, Knowledge: w.Knowledge,
		Policy: w.Policy, Budgets: w.Budgets, Checkpoint: w.Checkpoint,
		ToolResults: w.ToolResults, Messages: w.Messages,
	}, nil
}

// AvailabilityWindow is one free interval from a scoped Core read.
type AvailabilityWindow struct {
	Start string
	End   string
}

// Availability performs one scoped availability read (pure
// observation — no hold exists on this path).
func (c *Client) Availability(ctx context.Context, token, tenant, run, resource string, from, to time.Time) ([]AvailabilityWindow, error) {
	q := url.Values{}
	q.Set("resource", resource)
	q.Set("from", from.UTC().Format(time.RFC3339))
	q.Set("to", to.UTC().Format(time.RFC3339))
	var w struct {
		Resource string `json:"resource"`
		Windows  []struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"windows"`
	}
	if err := c.do(ctx, http.MethodGet, runPath(tenant, run, "/availability")+"?"+q.Encode(), token, nil, &w); err != nil {
		return nil, err
	}
	out := make([]AvailabilityWindow, 0, len(w.Windows))
	for _, win := range w.Windows {
		if win.Start == "" || win.End == "" {
			return nil, fmt.Errorf("%w: window misses start/end", ErrMalformedResponse)
		}
		out = append(out, AvailabilityWindow{Start: win.Start, End: win.End})
	}
	return out, nil
}

// OpenTurn opens (or resubmits) one turn: Core assigns stable
// tool-call identities and persists the normalized intent BEFORE
// any consequential proposal.
func (c *Client) OpenTurn(ctx context.Context, token, tenant, run, attemptKey string, intent any, modelRef string, calls []TurnCall) (Turn, error) {
	var w turnWire
	err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/turns"), token,
		map[string]any{"attempt_key": attemptKey, "intent": intent, "model_ref": modelRef, "calls": calls}, &w)
	if err != nil {
		return Turn{}, err
	}
	if w.Seq < 1 {
		return Turn{}, fmt.Errorf("%w: turn misses seq", ErrMalformedResponse)
	}
	for _, a := range w.Assignments {
		if a.ToolCallID == "" {
			return Turn{}, fmt.Errorf("%w: assignment misses tool_call_id", ErrMalformedResponse)
		}
	}
	return Turn{Seq: w.Seq, Assignments: w.Assignments}, nil
}

// ReportToolResult records one tool outcome (first-wins converged;
// repeats return applied=false with the recorded values).
func (c *Client) ReportToolResult(ctx context.Context, token, tenant, run, toolCallID, outcome, receiptID string) (AppliedAck, error) {
	var w appliedWire
	err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/tool-results"), token,
		map[string]string{"tool_call_id": toolCallID, "outcome": outcome, "receipt_id": receiptID}, &w)
	if err != nil {
		return AppliedAck{}, err
	}
	return AppliedAck{Applied: w.Applied, Outcome: w.Outcome, Receipt: w.ReceiptID}, nil
}

// ReportEvent appends one agent telemetry event (idempotent on
// event_id; recorded, never transitions the run).
func (c *Client) ReportEvent(ctx context.Context, token, tenant, run, eventID, kind string, payload any) (bool, error) {
	var w appliedWire
	err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/events"), token,
		map[string]any{"event_id": eventID, "kind": kind, "payload": payload}, &w)
	if err != nil {
		return false, err
	}
	return w.Applied, nil
}

// ReportProgress records cumulative usage AND renews the claim
// atomically (a fenced agent's renewal fails and it must stop).
func (c *Client) ReportProgress(ctx context.Context, token, tenant, run string, usage UsageReport) (Renewal, error) {
	var w renewalWire
	if err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/progress"), token, usage, &w); err != nil {
		return Renewal{}, err
	}
	if w.ExpiresAt == "" {
		return Renewal{}, fmt.Errorf("%w: progress misses expires_at", ErrMalformedResponse)
	}
	return Renewal{ExpiresAt: w.ExpiresAt}, nil
}

// Heartbeat renews the claim (a failed renewal is the stop signal:
// cancel in-flight model/tool work at once).
func (c *Client) Heartbeat(ctx context.Context, token, tenant, run string) (Renewal, error) {
	var w renewalWire
	if err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/heartbeat"), token, nil, &w); err != nil {
		return Renewal{}, err
	}
	if w.ExpiresAt == "" {
		return Renewal{}, fmt.Errorf("%w: heartbeat misses expires_at", ErrMalformedResponse)
	}
	return Renewal{ExpiresAt: w.ExpiresAt}, nil
}

// Propose submits one v1 envelope for a checkpointed tool call and
// returns the raw receipt JSON (the tools layer required-checks it
// per tool — the client never assumes success shapes).
func (c *Client) Propose(ctx context.Context, token, tenant, run, toolCallID string, envelope json.RawMessage) (json.RawMessage, error) {
	var w json.RawMessage
	err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/proposals"), token,
		map[string]any{"tool_call_id": toolCallID, "envelope": envelope}, &w)
	if err != nil {
		return nil, err
	}
	if len(w) == 0 {
		return nil, fmt.Errorf("%w: empty receipt", ErrMalformedResponse)
	}
	return w, nil
}

// Finish closes the run (done: no reason; stopped: reason
// required). Terminal runs never re-drain; repeats converge on
// the first outcome (applied=false with the recorded state).
func (c *Client) Finish(ctx context.Context, token, tenant, run, outcome, reason string) (FinishResult, error) {
	var w struct {
		Applied    bool   `json:"applied"`
		Status     string `json:"status"`
		StopReason string `json:"stop_reason"`
	}
	err := c.do(ctx, http.MethodPost, runPath(tenant, run, "/finish"), token,
		map[string]string{"outcome": outcome, "reason": reason}, &w)
	if err != nil {
		return FinishResult{}, err
	}
	if w.Status == "" {
		return FinishResult{}, fmt.Errorf("%w: finish misses status", ErrMalformedResponse)
	}
	return FinishResult{Applied: w.Applied, Status: w.Status, StopReason: w.StopReason}, nil
}

// FinishResult is the recorded terminal state.
type FinishResult struct {
	Applied    bool
	Status     string
	StopReason string
}

// Beat renews on a ticker until ctx ends or renew fails: it runs
// renew immediately, then every interval. A renew error (notably
// fencing) returns at once — the caller MUST stop the run. Ticker
// drift never stacks (a slow renew delays the next tick, it does
// not queue renewals).
func Beat(ctx context.Context, interval time.Duration, renew func(context.Context) error) error {
	if err := renew(ctx); err != nil {
		return err
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			if err := renew(ctx); err != nil {
				return err
			}
		}
	}
}
