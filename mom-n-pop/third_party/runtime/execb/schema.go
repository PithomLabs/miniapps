package execb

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

//go:embed migrations/000001_step_markers.sql
var schema000001 string

//go:embed migrations/000002_delivery.sql
var schema000002 string

//go:embed migrations/000003_adoptions.sql
var schema000003 string

//go:embed migrations/000004_expiries.sql
var schema000004 string

//go:embed migrations/000005_approval_enforce.sql
var schema000005 string

//go:embed migrations/000006_marker_shapes.sql
var schema000006 string

// Schema returns the embedded DDL text (release tooling copies it).
func Schema() string {
	return schema000001 + "\n" + schema000002 + "\n" + schema000003 + "\n" + schema000004 + "\n" + schema000005 + "\n" + schema000006
}

// MigrateTestDB applies the embedded DDL idempotently. TEST-ONLY.
func MigrateTestDB(ctx context.Context, pool *pgxpool.Pool) error {
	for i, ddl := range []string{schema000001, schema000002, schema000003, schema000004, schema000005, schema000006} {
		if _, err := pool.Exec(ctx, ddl); err != nil {
			return fmt.Errorf("execb: migrate test db (%d): %w", i+1, err)
		}
	}
	return nil
}
