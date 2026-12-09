package durable

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// migrateLockKey serializes durable first boot: first 8 bytes of
// sha256("miniapp-studio/durable/migrate/v1") as big-endian int64.
// Derivation string predates the t1/ relocation (WU-DURABLE-MOVE)
// and is frozen: the constant's value is the lock identity, and
// changing it would fork serialization domains mid-fleet.
// Fixed forever — every host process contends on the same key.
const migrateLockKey int64 = 5524848869777039046

// migrationsTable tracks applied versions. The durable set installs
// into the APPLICATION database (Studio or Miniapp-owned), so its
// tracking table is durable_-prefixed and cannot collide with kernel
// or framework version tables in the same database.
const migrationsTable = "durable_schema_migrations"

// MigrateUp applies pending durable migrations to the application
// database over pool. Call it from the host app's migrate path (never
// auto-migrate at worker start: schema changes ride explicit migrate
// runs, like every other table set). Idempotent; safe for concurrent
// boot (single-flights on an advisory lock). Returns the versions it
// applied this run, in order (empty when already current).
func MigrateUp(ctx context.Context, pool *pgxpool.Pool) (applied []string, err error) {
	if pool == nil {
		return nil, fmt.Errorf("durable: migrate pool required")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("durable: migrate acquire: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return nil, fmt.Errorf("durable: migrate lock: %w", err)
	}
	defer func() {
		// The lock MUST release: pooled sessions outlive this call.
		_, uerr := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrateLockKey)
		if uerr != nil && err == nil {
			err = fmt.Errorf("durable: migrate unlock: %w", uerr)
		}
	}()
	if _, err := conn.Exec(ctx,
		`CREATE TABLE IF NOT EXISTS `+migrationsTable+` (version TEXT PRIMARY KEY)`); err != nil {
		return nil, fmt.Errorf("durable: migrate version table: %w", err)
	}
	names, err := MigrationVersions()
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		var done bool
		if err := conn.QueryRow(ctx,
			`SELECT true FROM `+migrationsTable+` WHERE version = $1`, name).Scan(&done); err == nil && done {
			continue
		}
		sql, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return applied, fmt.Errorf("durable: migrate read %s: %w", name, err)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return applied, fmt.Errorf("durable: migrate begin: %w", err)
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("durable: migrate %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO `+migrationsTable+` (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("durable: migrate record %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return applied, fmt.Errorf("durable: migrate commit %s: %w", name, err)
		}
		applied = append(applied, name)
	}
	return applied, nil
}

// MigrationVersions lists the embedded migration set without touching
// the database (introspection for tests and drift review).
func MigrationVersions() ([]string, error) {
	return migrationFileSet(".up.sql")
}

// MigrationDownVersions lists the embedded down set newest-first (the
// order MigrateDown rolls back), without touching the database.
func MigrationDownVersions() ([]string, error) {
	names, err := migrationFileSet(".down.sql")
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return names, nil
}

// MigrateDown rolls back every applied durable migration, newest first.
// Dev/run use only (mirrors MigrateUp's locking). Each rollback runs its
// down file plus the version-row delete in ONE transaction, so schema
// and tracking stay consistent. All down files are pre-read before
// anything runs: an applied version without an embedded down (e.g. from
// a newer binary) fails BEFORE touching the database, never mid-way.
// Returns the rolled-back up-names newest-first (empty when clean).
func MigrateDown(ctx context.Context, pool *pgxpool.Pool) (rolledBack []string, err error) {
	if pool == nil {
		return nil, fmt.Errorf("durable: migrate pool required")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("durable: migrate acquire: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return nil, fmt.Errorf("durable: migrate lock: %w", err)
	}
	defer func() {
		_, uerr := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrateLockKey)
		if uerr != nil && err == nil {
			err = fmt.Errorf("durable: migrate unlock: %w", uerr)
		}
	}()
	rows, err := conn.Query(ctx, `SELECT version FROM `+migrationsTable+` ORDER BY version DESC`)
	if err != nil {
		// Missing tracking table means nothing was ever applied: clean.
		// Match on the SQLSTATE code, never error text.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return nil, nil
		}
		return nil, fmt.Errorf("durable: migrate down list: %w", err)
	}
	var applied []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return nil, fmt.Errorf("durable: migrate down scan: %w", err)
		}
		applied = append(applied, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("durable: migrate down rows: %w", err)
	}
	// Pre-read every down file before running any: fail fast on a
	// missing down (e.g. applied by a newer binary) with zero partial
	// state.
	type rollback struct {
		up  string
		sql string
	}
	var plan []rollback
	for _, up := range applied {
		down := strings.TrimSuffix(up, ".up.sql") + ".down.sql"
		sql, err := migrationFS.ReadFile("migrations/" + down)
		if err != nil {
			return nil, fmt.Errorf("durable: migrate down missing %s for applied %s: %w", down, up, err)
		}
		plan = append(plan, rollback{up: up, sql: string(sql)})
	}
	for _, r := range plan {
		tx, err := conn.Begin(ctx)
		if err != nil {
			return rolledBack, fmt.Errorf("durable: migrate down begin: %w", err)
		}
		if _, err := tx.Exec(ctx, r.sql); err != nil {
			_ = tx.Rollback(ctx)
			return rolledBack, fmt.Errorf("durable: migrate down %s: %w", r.up, err)
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM `+migrationsTable+` WHERE version = $1`, r.up); err != nil {
			_ = tx.Rollback(ctx)
			return rolledBack, fmt.Errorf("durable: migrate down unrecord %s: %w", r.up, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return rolledBack, fmt.Errorf("durable: migrate down commit %s: %w", r.up, err)
		}
		rolledBack = append(rolledBack, r.up)
	}
	return rolledBack, nil
}

func migrationFileSet(suffix string) ([]string, error) {
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return nil, fmt.Errorf("durable: migrate read embedded: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), suffix) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}
