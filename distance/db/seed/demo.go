package seed

import (
	"context"
	"errors"

	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// POC demo identities (fixed, deterministic; separate from the P2/P3
// fixture baseline — demo data, not fixture rows, so the fixture
// version gate in Seed does not apply here).
const (
	DemoTenantID  = "tn_demo01"
	DemoTenant    = "demo-tenant"
	DemoProjectID = "pr_demo01"
	DemoProject   = "demo-project"
	DemoContactID = "ct_demo01"
	DemoContact   = "demo-user"
	DemoConvID    = "cv_demo01"
)

// DemoLedgerCap funds the demo conversation ledger (minor units).
// Intake mints zero-cap ledgers (fail-closed: D-P4-06 owner raise
// required); the demo setup performs that owner action once for
// the synthetic demo tenant so scripted (zero-cost) agent turns
// proceed. Production tenants are unaffected (their ledgers still
// start at 0 and wait for a real owner raise).
const DemoLedgerCap = 100_000

// DemoIDs is the seeded demo identity (triple + conversation).
type DemoIDs struct {
	Tenant       string
	Project      string
	Contact      string
	Conversation string
}

// SeedDemo upserts the POC demo identity (tenant/project/contact),
// one open demo conversation, and its funded ledger. Idempotent:
// re-runs converge (ErrAlreadyExists tolerated per row; the ledger
// keeps a raised cap — EnsureLedger never lowers). The open
// conversation is what demo intake attaches to (routeOrCreate finds
// it), so demo runs inherit the funded remainder. Callers migrate
// first (demo setup runs db.Migrate, then this).
func SeedDemo(ctx context.Context, pool *pgxpool.Pool) (DemoIDs, error) {
	out := DemoIDs{Tenant: DemoTenantID, Project: DemoProjectID,
		Contact: DemoContactID, Conversation: DemoConvID}
	s := store.New(pool)
	if _, err := s.CreateTenant(ctx, DemoTenantID, DemoTenant); err != nil &&
		!errors.Is(err, store.ErrAlreadyExists) {
		return out, err
	}
	if _, err := s.CreateProject(ctx, DemoTenantID, DemoProjectID, DemoProject); err != nil &&
		!errors.Is(err, store.ErrAlreadyExists) {
		return out, err
	}
	if _, err := s.CreateContact(ctx, DemoTenantID, DemoContactID, DemoContact); err != nil &&
		!errors.Is(err, store.ErrAlreadyExists) {
		return out, err
	}
	if _, err := s.CreateConversation(ctx, DemoTenantID, DemoConvID, DemoProjectID, DemoContactID); err != nil &&
		!errors.Is(err, store.ErrAlreadyExists) {
		return out, err
	}
	if _, err := s.EnsureLedger(ctx, DemoTenantID, "lg_"+DemoConvID,
		store.LedgerConversation, DemoConvID, "", DemoLedgerCap); err != nil {
		return out, err
	}
	// Converge even if intake ran first (zero-cap row already
	// present): setup performs the owner raise to the demo floor
	// via the existing raise path (never lowers, never invents).
	lg, err := s.GetLedger(ctx, DemoTenantID, "lg_"+DemoConvID)
	if err != nil {
		return out, err
	}
	if lg.CapMinor < DemoLedgerCap {
		if _, err := s.RaiseLedgerCap(ctx, DemoTenantID, "lg_"+DemoConvID, DemoLedgerCap); err != nil {
			return out, err
		}
	}
	return out, nil
}
