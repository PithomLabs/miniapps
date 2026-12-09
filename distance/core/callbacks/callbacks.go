package callbacks

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// Receiver records agent callbacks against Core rows.
type Receiver struct{ Store *store.Store }

// New binds a Receiver to a store.
func New(s *store.Store) *Receiver { return &Receiver{Store: s} }

// key joins identity segments into a stable row ID. Segments escape
// so distinct inputs never alias (separator injection would converge
// unrelated callbacks).
func key(prefix string, parts ...string) string {
	esc := make([]string, len(parts))
	for i, p := range parts {
		esc[i] = strings.ReplaceAll(strings.ReplaceAll(p, "%", "%25"), "/", "%2F")
	}
	return prefix + "/" + strings.Join(esc, "/")
}

// ToolCallKey derives the stable tool_calls row ID for one run +
// tool call (shared scheme: the P4 receiver and the P5 convergent
// writer must address the same row).
func ToolCallKey(runID, toolCallID string) string {
	return key("tc", runID, toolCallID)
}

// RunEventKey derives the stable interaction_events row ID for one
// run + agent event (same shared-scheme note as ToolCallKey).
func RunEventKey(runID, eventID string) string {
	return key("cb", runID, eventID)
}

// RecordToolResult persists one tool result idempotently: the row ID
// is namespaced per run (agents may reuse bare tool_call_ids across
// runs), the first outcome wins, repeats converge to the recorded
// row. Returns applied=false with the converged row on repeats.
// Conflicting outcomes never overwrite.
func (r *Receiver) RecordToolResult(ctx context.Context, tenant, runID, tool, toolCallID, outcome, receiptID string) (applied bool, existing *store.ToolCall, err error) {
	if tenant == "" || runID == "" || toolCallID == "" {
		return false, nil, fmt.Errorf("callbacks: tenant, run, and tool_call required")
	}
	id := ToolCallKey(runID, toolCallID)
	_, err = r.Store.RecordToolCall(ctx, tenant, id, runID, tool, []byte("{}"))
	if err != nil && !errors.Is(err, store.ErrAlreadyExists) {
		return false, nil, err
	}
	return r.Store.CompleteToolCallOnce(ctx, tenant, id, outcome, receiptID)
}

// RecordRunEvent persists one run-scoped agent event idempotently
// (kind + JSON payload), namespaced per run. Returns applied=false on
// repeats. The event lands on the run's conversation.
func (r *Receiver) RecordRunEvent(ctx context.Context, tenant, runID, eventID, kind string, payload []byte) (bool, error) {
	if tenant == "" || runID == "" || eventID == "" {
		return false, fmt.Errorf("callbacks: tenant, run, and event required")
	}
	rn, err := r.Store.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		return false, err
	}
	_, err = r.Store.RecordEvent(ctx, tenant, RunEventKey(runID, eventID), rn.ConversationID, kind, payload)
	if err != nil {
		if errors.Is(err, store.ErrAlreadyExists) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
