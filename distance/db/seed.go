package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// Seed identities (fixed, deterministic; A-12 <prefix>_<ulid-ish> shape).
const (
	SeedTenantID  = "tn_seed01"
	SeedTenant    = "seed-tenant"
	SeedProjectID = "pr_seed01"
	SeedProject   = "seed-project"
	SeedUserID    = "us_seedop01"
	SeedUser      = "seed-operator"
)

// SmokeArgs is the P2 river smoke job (proves the EnqueueTx path; no
// worker consumes it — workers are P4; the row's existence + payload
// round-trip is the assertion surface).
type SmokeArgs struct {
	Note string `json:"note"`
}

func (SmokeArgs) Kind() string { return "p2.smoke" }

// SeedResult reports what the seed converged.
type SeedResult struct {
	Tenants  int `json:"tenants"`
	Projects int `json:"projects"`
	Users    int `json:"users"`
	Jobs     int `json:"jobs"`
}

// Seed upserts the deterministic fixture baseline. Idempotent: re-runs
// converge (upsert by natural key; smoke job inserted once by unique key).
func Seed(ctx context.Context, dsn string) (SeedResult, error) {
	var out SeedResult
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return out, err
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, updated_at = now()`,
		SeedTenantID, SeedTenant); err != nil {
		return out, fmt.Errorf("seed tenant: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO projects (id, tenant_id, name) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, updated_at = now()`,
		SeedProjectID, SeedTenantID, SeedProject); err != nil {
		return out, fmt.Errorf("seed project: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, handle, role) VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET handle = EXCLUDED.handle, updated_at = now()`,
		SeedUserID, SeedTenantID, SeedUser, "operator"); err != nil {
		return out, fmt.Errorf("seed user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return out, fmt.Errorf("seed commit: %w", err)
	}
	out.Tenants, out.Projects, out.Users = 1, 1, 1
	// Smoke job: unique-keyed so re-seeds converge instead of duplicating.
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return out, fmt.Errorf("seed river client: %w", err)
	}
	_, err = client.Insert(ctx, SmokeArgs{Note: "p2-smoke"}, &river.InsertOpts{
		UniqueOpts: river.UniqueOpts{ByArgs: true},
	})
	if err != nil {
		return out, fmt.Errorf("seed smoke job: %w", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'p2.smoke'`).Scan(&n); err != nil {
		return out, fmt.Errorf("seed smoke count: %w", err)
	}
	out.Jobs = n
	return out, nil
}
