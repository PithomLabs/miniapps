package budgets

import (
	"context"
	"errors"
	"fmt"

	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// Gate implements worker.DispatchGate: hard-stop dispatch on
// exhausted budgets, terminal/deadline-violated runs, and unknown
// tenants — with best-effort Needs-you escalation so the stall
// surfaces in the owner's bucket instead of dying silently.
type Gate struct {
	Store *store.Store
	Mach  *machine.Machine
}

// Compile-time seam conformance.
var _ worker.DispatchGate = (*Gate)(nil)

// AuthorizeDispatch implements worker.DispatchGate.
func (g *Gate) AuthorizeDispatch(ctx context.Context, tenant, runID string) error {
	rn, err := g.Store.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		return err
	}
	switch rn.Status {
	case store.RunSucceeded, store.RunFailed, store.RunDeadLetter:
		return fmt.Errorf("budgets: run %s is %s", runID, rn.Status)
	}
	conv, err := g.Store.GetConversation(ctx, tenant, rn.ConversationID)
	if err != nil {
		return err
	}
	l, err := g.Store.GetLedger(ctx, tenant, "lg_"+conv.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			g.escalate(ctx, tenant, conv.ID, "budget ledger missing")
			return fmt.Errorf("budgets: conversation ledger missing: %w", err)
		}
		return err
	}
	if l.SpentMinor >= l.CapMinor {
		g.escalate(ctx, tenant, conv.ID, "budget exhausted")
		return fmt.Errorf("budgets: conversation budget exhausted: %w", store.ErrBudgetExhausted)
	}
	return nil
}

// escalate best-effort moves the conversation to needs-owner.
// Illegal transitions (already routed/terminal) are the normal case
// under repeats — ignored, never retried.
func (g *Gate) escalate(ctx context.Context, tenant, convID, reason string) {
	_, err := g.Mach.Transition(ctx, tenant, convID, machine.Escalate, reason)
	if err != nil {
		var illegal machine.IllegalTransition
		if !errors.As(err, &illegal) {
			_ = err // unexpected: gate stays fail-closed regardless
		}
	}
}
