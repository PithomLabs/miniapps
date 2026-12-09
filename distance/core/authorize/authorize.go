package authorize

import (
	"context"
	"errors"
	"fmt"

	"github.com/PithomLabs/miniapps/distance/core/budgets"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Refusal reasons (typed; recorded verbatim in outcome_ref).
const (
	ReasonStaleGeneration = "stale_generation"
	ReasonBudgetExhausted = "budget_exhausted"
	ReasonUnknownKind     = "unknown_effect_kind"
)

// Transient errors (River retries; never terminal refusals).
var (
	// ErrBudgetUnavailable: the conversation ledger is missing (setup
	// bug or torn-down fixture) — loud, retried, ops-visible.
	ErrBudgetUnavailable = errors.New("authorize: conversation ledger missing")
	// ErrBudgetContention: OCC versions raced; back off and re-drive
	// the whole authorization (convergent by construction).
	ErrBudgetContention = errors.New("authorize: budget contention")
)

// Authorizer decides effect execution with fencing + budget enforcement.
type Authorizer struct {
	Pool *pgxpool.Pool
	// Costs prices effect kinds in minor units. Kinds absent here are
	// refused (fail-closed: no price, no execution). Priced by config
	// in later phases; tests script explicit schedules.
	Costs map[string]int64
}

// Compile-time seam conformance.
var _ worker.EffectAuthorizer = (*Authorizer)(nil)

// Authorize implements worker.EffectAuthorizer: lock conversation,
// compare generations (stale refuses), price the kind (unknown
// refuses), verify the conversation ledger exists, then — on first
// authorization only — pay across run + conversation + tenant-day
// ledgers atomically inside this same tx. Re-authorization skips
// payment (first pass paid). Exhaustion and contention surface as
// transient errors: the effect stays pending for raise/resume
// (D-P4-06); nothing debits twice.
func (a *Authorizer) Authorize(ctx context.Context, tenant, effectID, runID string) (worker.AuthDecision, error) {
	deny := func(reason string) worker.AuthDecision {
		return worker.AuthDecision{Reason: reason}
	}
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		return deny(""), err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s := store.New(nil).WithTx(tx)

	ef, err := s.GetEffect(ctx, tenant, effectID)
	if err != nil {
		return deny(""), err
	}
	conv, err := s.LockConversation(ctx, tenant, ef.ConversationID)
	if err != nil {
		return deny(""), err
	}
	if ef.Generation != conv.Generation {
		if err := tx.Commit(ctx); err != nil {
			return deny(""), err
		}
		return deny(ReasonStaleGeneration), nil
	}
	cost, ok := a.Costs[ef.Kind]
	if !ok {
		if err := tx.Commit(ctx); err != nil {
			return deny(""), err
		}
		return deny(ReasonUnknownKind), nil
	}
	if _, err := s.GetLedger(ctx, tenant, "lg_"+conv.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return deny(""), ErrBudgetUnavailable
		}
		return deny(""), err
	}
	firstAuth, current, err := s.TryAuthorizeEffect(ctx, tenant, effectID)
	if err != nil {
		return deny(""), err
	}
	switch current.Status {
	case store.EffectAuthorized, store.EffectExecuted, store.EffectUnknown:
		// Paid at first authorization (or executing/ambiguous under a
		// live claim): never debit twice for one effect.
	default:
		// Terminal rows never reach authorization (the worker
		// converges them first); anything else is a bug — loud.
		return deny(""), fmt.Errorf("authorize: effect %s in unexpected status %s", effectID, current.Status)
	}
	if firstAuth {
		if err := a.spend(ctx, s, tenant, runID, conv.ID, cost); err != nil {
			return deny(""), err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return deny(""), err
	}
	return worker.AuthDecision{Allow: true}, nil
}

// spend pays cost across the scope chain inside the authorize tx
// (conv + effect rows already locked; ledgers lock by ID order per
// budgets.SpendTx). Ensures the run ledger first (convergent).
func (a *Authorizer) spend(ctx context.Context, s *store.Store, tenant, runID, convID string, cost int64) error {
	if runID != "" {
		conv, err := s.GetLedger(ctx, tenant, "lg_"+convID)
		if err != nil {
			return err
		}
		rem := conv.CapMinor - conv.SpentMinor
		if rem < 0 {
			rem = 0
		}
		// Ensure (never raw create): a duplicate error would abort
		// this whole transaction.
		if _, err := s.EnsureLedger(ctx, tenant, "lg_run_"+runID, store.LedgerRun, runID, "", rem); err != nil {
			return err
		}
	}
	ok, err := budgets.SpendTx(ctx, s, tenant, runID, convID, cost)
	if err != nil {
		if errors.Is(err, store.ErrBudgetExhausted) {
			return fmt.Errorf("authorize: %w", err)
		}
		if errors.Is(err, store.ErrNotFound) {
			return ErrBudgetUnavailable
		}
		return err
	}
	if !ok {
		return ErrBudgetContention
	}
	return nil
}
