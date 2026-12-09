// Package migrate owns versioned release/runtime migration for the
// Miniapp runtime schema (v3 §24.6, F-05). It is the ONLY production
// migration authority for `miniapp_*` tables owned by runtime
// modules (fx, execa, execb).
//
// Design:
//   - One registry, three module sequences. Each migration is
//     (module, version, name, sql, sha256). Versions are dense
//     per module starting at 1; filenames are NNNNNN_name.sql.
//   - History table `miniapp_schema_migrations(module, version)`
//     records applied migrations with checksums. Editing an
//     applied migration is detected (checksum drift) and fails
//     closed; so do unknown-applied rows and missing history on
//     non-empty schema (explicit `Baseline` required).
//   - One advisory session lock serializes migrators.
//   - Each migration applies in its own transaction (DDL is
//     transactional in PostgreSQL; CONCURRENTLY is rejected at
//     registration).
//   - Test helpers (`MigrateTestDB`) call this same engine on
//     disposable databases — single definition source, but test
//     helpers never own production migration and production
//     entry points never call them.
package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// moduleOrder fixes cross-module application order (no FKs span
// modules today; the order is still pinned for determinism).
var moduleOrder = []string{"fx", "execa", "execb"}

// ModuleFS binds one module name to its migrations dir. FS is
// fs.ReadDirFS (embed.FS in production; fstest.MapFS in tests)
// so registry validation stays unit-testable without fixtures.
type ModuleFS struct {
	Module string
	FS     fs.ReadDirFS
	Dir    string // path inside FS, e.g. "migrations"
}

var fileRe = regexp.MustCompile(`^([0-9]{6})_([a-z0-9_]+)\.sql$`)

// Migration is one immutable versioned step.
type Migration struct {
	Module  string
	Version int
	Name    string
	SQL     string
	Sum     string // sha256 hex of SQL bytes
}

// ID renders module/version for messages.
func (m Migration) ID() string { return fmt.Sprintf("%s/%06d_%s", m.Module, m.Version, m.Name) }

// Registry is the validated, ordered migration set.
type Registry struct {
	Migrations []Migration
}

// NewRegistry builds the registry from module migration files.
// It fails closed on any structural problem: bad filenames,
// version gaps, duplicate versions, empty bodies, unknown
// modules, or non-transactional statements.
func NewRegistry(mods []ModuleFS) (*Registry, error) {
	known := map[string]bool{"fx": true, "execa": true, "execb": true}
	var out []Migration
	for _, mod := range mods {
		if !known[mod.Module] {
			return nil, fmt.Errorf("migrate: unknown module %q", mod.Module)
		}
		entries, err := mod.FS.ReadDir(mod.Dir)
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s migrations: %w", mod.Module, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			raw, err := fs.ReadFile(mod.FS, mod.Dir+"/"+e.Name())
			if err != nil {
				return nil, err
			}
			m := fileRe.FindStringSubmatch(e.Name())
			if m == nil {
				return nil, fmt.Errorf("migrate: %s: bad migration filename %q (want NNNNNN_name.sql)", mod.Module, e.Name())
			}
			ver, _ := strconv.Atoi(m[1])
			if strings.TrimSpace(string(raw)) == "" {
				return nil, fmt.Errorf("migrate: %s/%s: empty body", mod.Module, e.Name())
			}
			if strings.Contains(strings.ToUpper(string(raw)), "CONCURRENTLY") {
				return nil, fmt.Errorf("migrate: %s/%s: CONCURRENTLY cannot run transactionally", mod.Module, e.Name())
			}
			sum := sha256.Sum256(raw)
			out = append(out, Migration{Module: mod.Module, Version: ver, Name: m[2],
				SQL: string(raw), Sum: hex.EncodeToString(sum[:])})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return moduleIndex(out[i].Module) < moduleIndex(out[j].Module)
		}
		return out[i].Version < out[j].Version
	})
	// Dense versions per module starting at 1.
	seen := map[string]int{}
	for _, m := range out {
		seen[m.Module]++
		if m.Version != seen[m.Module] {
			return nil, fmt.Errorf("migrate: %s: version gap (want %d, file has %d)", m.Module, seen[m.Module], m.Version)
		}
	}
	return &Registry{Migrations: out}, nil
}

func moduleIndex(m string) int {
	for i, mod := range moduleOrder {
		if mod == m {
			return i
		}
	}
	return len(moduleOrder)
}

// historyDDL bootstraps the applied-migration ledger. It is the
// one unversioned statement in the system (meta-bootstrap);
// its own definition is immutable by review discipline and
// pinned by TestHistoryTableStable.
const historyDDL = `CREATE TABLE IF NOT EXISTS miniapp_schema_migrations (
  module     TEXT        NOT NULL,
  version    INT         NOT NULL,
  name       TEXT        NOT NULL,
  checksum   TEXT        NOT NULL,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  baselined  BOOL        NOT NULL DEFAULT FALSE,
  actor      TEXT        NOT NULL DEFAULT '',
  reason     TEXT        NOT NULL DEFAULT '',
  PRIMARY KEY (module, version)
)`

// migrateLock serializes migrators across processes.
const migrateLock = `SELECT pg_advisory_lock(hashtext('miniapp-runtime-migrate'))`

const migrateUnlock = `SELECT pg_advisory_unlock(hashtext('miniapp-runtime-migrate'))`

// Status describes one known migration against a database.
type Status struct {
	Migration Migration
	Applied   bool
	Drift     bool // applied checksum differs from known
}

// Inspect loads per-migration status without mutating (except
// ensuring the history table exists, which is itself idempotent).
func Inspect(ctx context.Context, pool *pgxpool.Pool, reg *Registry) ([]Status, error) {
	if _, err := pool.Exec(ctx, historyDDL); err != nil {
		return nil, fmt.Errorf("migrate: history bootstrap: %w", err)
	}
	applied := map[string]string{}
	rows, err := pool.Query(ctx, `SELECT module, version, checksum FROM miniapp_schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var module, sum string
		var ver int
		if err := rows.Scan(&module, &ver, &sum); err != nil {
			return nil, err
		}
		applied[fmt.Sprintf("%s/%d", module, ver)] = sum
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Status
	for _, m := range reg.Migrations {
		sum, ok := applied[fmt.Sprintf("%s/%d", m.Module, m.Version)]
		out = append(out, Status{Migration: m, Applied: ok, Drift: ok && sum != m.Sum})
	}
	return out, nil
}

// Verify fails closed on any inconsistency: checksum drift on
// applied migrations, applied-but-unknown rows (binary older
// than DB), or Miniapp tables present with empty history
// (pre-history database needing explicit Baseline).
func Verify(ctx context.Context, pool *pgxpool.Pool, reg *Registry) error {
	status, err := Inspect(ctx, pool, reg)
	if err != nil {
		return err
	}
	for _, s := range status {
		if s.Drift {
			return fmt.Errorf("migrate: CHECKSUM DRIFT on applied %s (edit to a shipped migration is forbidden)", s.Migration.ID())
		}
	}
	known := map[string]bool{}
	for _, m := range reg.Migrations {
		known[fmt.Sprintf("%s/%d", m.Module, m.Version)] = true
	}
	rows, err := pool.Query(ctx, `SELECT module, version FROM miniapp_schema_migrations`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var module string
		var ver int
		if err := rows.Scan(&module, &ver); err != nil {
			return err
		}
		if !known[fmt.Sprintf("%s/%d", module, ver)] {
			return fmt.Errorf("migrate: unknown applied migration %s/%06d (binary too old — refusing)", module, ver)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Pre-history detection: any miniapp_% table with zero history rows.
	var tables, history int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
WHERE table_schema = 'public' AND table_name LIKE 'miniapp\_%' ESCAPE '\'
AND table_name <> 'miniapp_schema_migrations'`).Scan(&tables); err != nil {
		return err
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM miniapp_schema_migrations`).Scan(&history); err != nil {
		return err
	}
	if tables > 0 && history == 0 {
		return fmt.Errorf("migrate: %d Miniapp tables exist with no migration history (pre-history database — explicit Baseline required)", tables)
	}
	return nil
}

// Migrate applies pending migrations in order (each in its own
// transaction, history row committed atomically with its DDL).
// It verifies first and holds the migrator lock throughout.
func Migrate(ctx context.Context, pool *pgxpool.Pool, reg *Registry) ([]Migration, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, migrateLock); err != nil {
		return nil, err
	}
	defer conn.Exec(context.Background(), migrateUnlock)
	if err := Verify(ctx, pool, reg); err != nil {
		return nil, err
	}
	status, err := Inspect(ctx, pool, reg)
	if err != nil {
		return nil, err
	}
	var applied []Migration
	for _, s := range status {
		if s.Applied {
			continue
		}
		if err := applyOne(ctx, pool, s.Migration); err != nil {
			return applied, fmt.Errorf("migrate: %s: %w", s.Migration.ID(), err)
		}
		applied = append(applied, s.Migration)
	}
	return applied, nil
}

func applyOne(ctx context.Context, pool *pgxpool.Pool, m Migration) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, m.SQL); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_schema_migrations
(module, version, name, checksum) VALUES ($1, $2, $3, $4)`,
		m.Module, m.Version, m.Name, m.Sum); err != nil {
		return fmt.Errorf("record: %w", err)
	}
	return tx.Commit(ctx)
}

// Baseline records history rows without applying DDL, for
// pre-history databases whose schema is attested to match.
// It requires explicit actor + reason (audited intent), only
// fills a wholly-empty per-module history (never papers over a
// partial state), and records baselined=true so later drift
// checks still pin content.
func Baseline(ctx context.Context, pool *pgxpool.Pool, reg *Registry, module string, through int, actor, reason string) error {
	if actor == "" || reason == "" {
		return fmt.Errorf("migrate: baseline needs actor + reason (attested intent required)")
	}
	found := false
	for _, m := range reg.Migrations {
		if m.Module == module && m.Version == through {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("migrate: unknown baseline target %s/%d", module, through)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, migrateLock); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), migrateUnlock)
	if _, err := pool.Exec(ctx, historyDDL); err != nil {
		return err
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM miniapp_schema_migrations WHERE module = $1`,
		module).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return fmt.Errorf("migrate: baseline refused (%s already has %d history rows — migrate, don't baseline)", module, n)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, m := range reg.Migrations {
		if m.Module != module || m.Version > through {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO miniapp_schema_migrations
(module, version, name, checksum, baselined, actor, reason) VALUES ($1, $2, $3, $4, TRUE, $5, $6)`,
			m.Module, m.Version, m.Name, m.Sum, actor, reason); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// HoldTx exposes the migrator lock for tests proving mutual exclusion.
func HoldTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, migrateLock)
	return err
}
