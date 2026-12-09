// Package mtest shares Docker-PG test scaffolding across runtime
// test packages (same module, so internal/ is importable). DB legs
// need TEST_MINIAPP_DATABASE_URL and SKIP honestly without it.
package mtest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// DSN returns the test database DSN or skips (DB legs never PASS
// without it). Pool construction stays in _test.go files: the
// policy endpoint gate exempts test files but flags pool
// constructors in shared non-test helpers, so this file must
// NEVER construct a pool — callers own pool + cleanup.
func DSN(t *testing.T, envVar string) string {
	t.Helper()
	dsn := os.Getenv(envVar)
	if dsn == "" {
		t.Skipf("%s unset (Docker PG leg NOT RUN here)", envVar)
	}
	return dsn
}

// MigrateRiver applies River's embedded schema (same call t1/river
// makes — the migration SET stays River's; this duplicates only
// the invocation, which no shared helper owns). Serialized by a
// session advisory lock: River's migrator is NOT safe for
// concurrent first-apply on a fresh DB, and several test packages
// share one disposable database. (The task gate also runs packages
// with -p 1; the lock covers manual parallel runs too.)
func MigrateRiver(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("migrate acquire: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('mtest-river-migrate'))`); err != nil {
		t.Fatalf("migrate lock: %v", err)
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext('mtest-river-migrate'))`)
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		t.Fatalf("rivermigrate: %v", err)
	}
	if _, err := m.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		t.Fatalf("river migrate: %v", err)
	}
}
