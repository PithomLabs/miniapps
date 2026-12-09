package execa

// Embedded Miniapp-side schema for the Class A executor (AP1-A-01).
// v3 §24.6 assigns migration OWNERSHIP to release/runtime tooling
// (P7-REM-F05: runtime/migrate owns versions, history, checksums,
// locking, drift detection; studio-migrate applies; manifests pin
// shipped content; hosts verify-only and refuse otherwise).
// MigrationFiles is the single source the release path applies;
// MigrateTestDB replays the same bytes for TEST-ONLY setup.
// (F-05b correction: an earlier revision of this comment claimed
// drift detection "in AP1-A-03" — no such gate existed then; the
// F-05 migrator + manifest pin + Verify are the real gates.)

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

//go:embed migrations/000001_command_results.sql
var schema000001 string

//go:embed migrations/000002_job_intake.sql
var schema000002 string

//go:embed migrations/000003_exec_refs.sql
var schema000003 string

//go:embed migrations/000004_def_fp.sql
var schema000004 string

//go:embed migrations/000005_input_shapes.sql
var schema000005 string

//go:embed migrations/000006_drop_intake_status.sql
var schema000006 string

// Schema returns the embedded DDL text (release tooling copies it).
func Schema() string {
	return schema000001 + "\n" + schema000002 + "\n" + schema000003 + "\n" + schema000004 + "\n" + schema000005 + "\n" + schema000006
}

// MigrateTestDB applies the embedded DDL idempotently. TEST-ONLY.
func MigrateTestDB(ctx context.Context, pool *pgxpool.Pool) error {
	for i, ddl := range []string{schema000001, schema000002, schema000003, schema000004, schema000005, schema000006} {
		if _, err := pool.Exec(ctx, ddl); err != nil {
			return fmt.Errorf("execa: migrate test db (%d): %w", i+1, err)
		}
	}
	return nil
}
