package budgets

import (
	"context"
	"sort"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	riverqueue "github.com/riverqueue/river"
)

// Budgets enforces ledger budgets: atomic multi-scope spend, raise,
// resume, and the dispatch gate. Tenant-window ledgers auto-create
// cap-0 (fail-closed until raised); run ledgers cap at the
// conversation remainder when first ensured.
type Budgets struct {
	Store  *store.Store
	Client *riverqueue.Client[pgx.Tx]
	Auth   t1river.TenantAuth
}

// WindowDay formats the tenant-window label (UTC calendar day).
func WindowDay(t time.Time) string { return t.UTC().Format("2006-01-02") }

// TenantLedgerID derives the deterministic tenant-day ledger ID.
func TenantLedgerID(tenant string, day time.Time) string {
	return "lg_tenant_" + tenant + "_" + WindowDay(day)
}

// SpendTx debits cost across run + conversation + tenant-day ledgers
// inside the caller's transaction (single attempt; contention returns
// ok=false for the caller to retry at ITS level — River re-drives
// whole authorizations, which re-reads versions). Empty runID skips
// the run leg (re-drive paths without run context). Tenant-day
// ledgers auto-create cap-0; run ledgers must already exist
// (EnsureRunLedger) — a missing run ledger is a setup error, loud.
//
// Global lock order (deadlock-free): conversations -> effects ->
// budget ledgers by ID ascending. Callers must never take conv/effect
// locks inside the spend path.
func SpendTx(ctx context.Context, s *store.Store, tenant, runID, convID string, costMinor int64) (bool, error) {
	now := time.Now().UTC()
	tID := TenantLedgerID(tenant, now)
	if _, err := s.EnsureLedger(ctx, tenant, tID, store.LedgerTenant, tenant, WindowDay(now), 0); err != nil {
		return false, err
	}
	ids := []string{"lg_" + convID, tID}
	if runID != "" {
		ids = append(ids, "lg_run_"+runID)
	}
	sort.Strings(ids)
	type leg struct {
		id      string
		version int
	}
	legs := make([]leg, 0, len(ids))
	for _, lid := range ids {
		l, err := s.GetLedger(ctx, tenant, lid)
		if err != nil {
			return false, err
		}
		legs = append(legs, leg{lid, l.Version})
	}
	for _, lg := range legs {
		_, _, ok, err := s.Debit(ctx, tenant, lg.id, lg.version, costMinor)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// RaiseCap raises one ledger's cap (owner action). Returns applied=false
// when the cap already meets the target (convergent); decreases refuse.
func (b *Budgets) RaiseCap(ctx context.Context, tenant, ledgerID string, newCap int64) (bool, error) {
	return b.Store.RaiseLedgerCap(ctx, tenant, ledgerID, newCap)
}

// Resume re-drives a conversation's pending effects after a raise:
// every pending effect re-enqueues (convergent keys — already-queued
// work converges instead of duplicating). Returns the re-driven count.
func (b *Budgets) Resume(ctx context.Context, tenant, convID string) (int, error) {
	ids, err := b.Store.ListPendingEffects(ctx, tenant, convID)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		ef, err := b.Store.GetEffect(ctx, tenant, id)
		if err != nil {
			return 0, err
		}
		args := &jobs.ExecuteArgs{
			TenantArgs: &t1river.TenantArgs{}, EffectID: id,
			ConversationID: ef.ConversationID,
		}
		if _, err := t1river.Enqueue(ctx, b.Client, b.Auth, tenant, args, nil); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}
