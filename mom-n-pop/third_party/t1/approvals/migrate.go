package approvals

import (
	"context"
	"embed"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.up.sql
var migrationFS embed.FS

// migrateLockKey serializes approvals first boot: first 8 bytes of
// sha256("miniapp-t1/approvals/migrate/v1") as big-endian int64.
// Frozen forever — every host process contends on the same key.
const migrateLockKey int64 = 2178551406313952732

// migrationsTable tracks applied versions. Installs into the
// APPLICATION database, prefixed to never collide with kernel,
// framework, or durable version tables.
const migrationsTable = "approvals_schema_migrations"

// MigrateUp applies pending approvals migrations over pool. Call it
// from the host app's migrate path (never auto-migrate at worker
// start). Idempotent; safe for concurrent boot (single-flights on
// an advisory lock). Returns versions applied this run, in order.
func MigrateUp(ctx context.Context, pool *pgxpool.Pool) (applied []string, err error) {
	if pool == nil {
		return nil, fmt.Errorf("approvals: migrate pool required")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("approvals: migrate acquire: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return nil, fmt.Errorf("approvals: migrate lock: %w", err)
	}
	defer func() {
		// The lock MUST release: pooled sessions outlive this call.
		_, uerr := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrateLockKey)
		if uerr != nil && err == nil {
			err = fmt.Errorf("approvals: migrate unlock: %w", uerr)
		}
	}()
	if _, err := conn.Exec(ctx,
		`CREATE TABLE IF NOT EXISTS `+migrationsTable+` (version TEXT PRIMARY KEY)`); err != nil {
		return nil, fmt.Errorf("approvals: migrate version table: %w", err)
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("approvals: migrate read embedded: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		var done bool
		if err := conn.QueryRow(ctx,
			`SELECT true FROM `+migrationsTable+` WHERE version = $1`, name).Scan(&done); err == nil && done {
			continue
		}
		sql, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return applied, fmt.Errorf("approvals: migrate read %s: %w", name, err)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return applied, fmt.Errorf("approvals: migrate begin: %w", err)
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("approvals: migrate %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO `+migrationsTable+` (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("approvals: migrate record %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return applied, fmt.Errorf("approvals: migrate commit %s: %w", name, err)
		}
		applied = append(applied, name)
	}
	return applied, nil
}
