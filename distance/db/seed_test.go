package db

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSeedConverges(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	if _, err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	r1, err := Seed(ctx, dsn)
	if err != nil {
		t.Fatalf("seed 1: %v", err)
	}
	if r1.Tenants != 1 || r1.Projects != 1 || r1.Users != 1 || r1.Jobs != 1 {
		t.Fatalf("seed 1 counts: %+v", r1)
	}
	r2, err := Seed(ctx, dsn)
	if err != nil {
		t.Fatalf("seed 2: %v", err)
	}
	if r2 != r1 {
		t.Fatalf("re-seed diverged: %+v vs %+v", r2, r1)
	}
	// Row-level proof: exact contents, exact counts.
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tenant, project, user string
	var jobs int
	row := pool.QueryRow(ctx, `SELECT t.id, p.id, u.id FROM tenants t
		JOIN projects p ON p.tenant_id = t.id JOIN users u ON u.tenant_id = t.id`)
	if err := row.Scan(&tenant, &project, &user); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if tenant != SeedTenantID || project != SeedProjectID || user != SeedUserID {
		t.Fatalf("ids: %s %s %s", tenant, project, user)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'p2.smoke'`).Scan(&jobs); err != nil {
		t.Fatalf("smoke count: %v", err)
	}
	if jobs != 1 {
		t.Fatalf("smoke jobs: %d", jobs)
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT args::text FROM river_job WHERE kind = 'p2.smoke'`).Scan(&payload); err != nil {
		t.Fatalf("smoke payload: %v", err)
	}
	if payload == "" || payload == "null" || payload == "{}" {
		t.Fatalf("smoke payload empty: %q", payload)
	}
}
