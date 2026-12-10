package seed

import (
	"errors"
	"testing"

	"github.com/PithomLabs/miniapps/distance/core/intake"
	distance_db "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestSeedDemoConverges proves the POC demo identity seeds
// idempotently (re-runs converge to the same triple).
func TestSeedDemoConverges(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := distance_db.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	d1, err := SeedDemo(ctx, pool)
	if err != nil {
		t.Fatalf("seed 1: %v", err)
	}
	d2, err := SeedDemo(ctx, pool)
	if err != nil {
		t.Fatalf("seed 2: %v", err)
	}
	if d1 != d2 || d1.Tenant != DemoTenantID || d1.Project != DemoProjectID || d1.Contact != DemoContactID {
		t.Fatalf("demo ids: %+v vs %+v", d1, d2)
	}
	s := store.New(pool)
	if _, err := s.CreateTenant(ctx, DemoTenantID, "other"); !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatalf("demo tenant row missing: %v", err)
	}
	conv, err := s.GetConversation(ctx, DemoTenantID, DemoConvID)
	if err != nil || !intake.IsOpenState(conv.State) {
		t.Fatalf("demo conv: %+v %v", conv, err)
	}
	lg, err := s.GetLedger(ctx, DemoTenantID, "lg_"+DemoConvID)
	if err != nil || lg.CapMinor != DemoLedgerCap {
		t.Fatalf("demo ledger: %+v %v", lg, err)
	}
}
