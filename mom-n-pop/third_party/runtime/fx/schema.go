package fx

// Package fx is the Miniapp-side v3 Effect driver (plan AP1-B1):
// site→EffectID binding, Uses allowlist, per-attempt authorization
// (ADR-0021), K7-bounded provider retries, UNKNOWN reconcile-or-hold,
// and terminal replay — all composed over frozen minirun/K5–K8 and
// providerkit. No new authority: K6 owns ownership/fencing, K5 owns
// lifecycle, K7 owns backoff math, the driver owns v3 wiring.

import (
	"context"
	"embed"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// MigrationFiles exposes the versioned migration dir for the
// release migrator (runtime/migrate). Single source: the same
// files MigrateTestDB applies.
func MigrationFiles() embed.FS { return migrationFiles }

//go:embed migrations/000001_fx_authz.sql
var schema000001 string

//go:embed migrations/000002_limits.sql
var schema000002 string

//go:embed migrations/000003_grant_tenancy.sql
var schema000003 string

//go:embed migrations/000004_drop_conc_active.sql
var schema000004 string

// Schema returns the embedded DDL text (release tooling copies it;
// same ownership rule as execa.Schema).
func Schema() string {
	return schema000001 + "\n" + schema000002 + "\n" + schema000003 + "\n" + schema000004
}

// MigrateTestDB applies the embedded DDL idempotently. TEST-ONLY.
func MigrateTestDB(ctx context.Context, pool *pgxpool.Pool) error {
	for i, ddl := range []string{schema000001, schema000002, schema000003, schema000004} {
		if _, err := pool.Exec(ctx, ddl); err != nil {
			return fmt.Errorf("fx: migrate test db (%d): %w", i+1, err)
		}
	}
	return nil
}
