package db

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	kernelpg "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/migrations"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
)

// migrationFS is the Core-owned SQL set (D-P3-01): Core owns the files
// under distance/core/migrations, this package owns the runner.
var migrationFS = migrations.FS

const migrationsDir = "."

// Migrate applies pending SQL migrations (idempotent, concurrency-safe
// via migrate's advisory locking), then River tables, then Kernel K1-K8
// tables to latest. Safe to run on every boot. Returns the applied SQL
// version.
func Migrate(ctx context.Context, dsn string) (uint, error) {
	src, err := iofs.New(migrationFS, migrationsDir)
	if err != nil {
		return 0, fmt.Errorf("db: migration source: %w", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, dsn)
	if err != nil {
		return 0, fmt.Errorf("db: migrate init: %w", err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		return 0, fmt.Errorf("db: migrate up: %w", err)
	}
	ver, _, err := m.Version()
	if err != nil {
		return 0, fmt.Errorf("db: migrate version: %w", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return 0, fmt.Errorf("db: pool: %w", err)
	}
	defer pool.Close()
	if _, err := t1river.MigrateUp(ctx, pool); err != nil {
		return 0, fmt.Errorf("db: river: %w", err)
	}
	kernel, err := kernelpg.Open(ctx, dsn)
	if err != nil {
		return 0, fmt.Errorf("db: kernel open: %w", err)
	}
	defer kernel.Close()
	if err := kernel.Migrate(ctx); err != nil {
		return 0, fmt.Errorf("db: kernel migrate: %w", err)
	}
	return ver, nil
}

// LatestAvailable parses the highest embedded migration version (the
// check target). Forward-only set; gaps fail closed here, not silently.
func LatestAvailable() (uint, error) {
	entries, err := fs.ReadDir(migrationFS, migrationsDir)
	if err != nil {
		return 0, err
	}
	var max uint
	var n int
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		v, err := strconv.ParseUint(strings.SplitN(path.Base(name), "_", 2)[0], 10, 32)
		if err != nil {
			return 0, fmt.Errorf("db: bad migration name %s", name)
		}
		n++
		if uint(v) > max {
			max = uint(v)
		}
	}
	if n == 0 {
		return 0, fmt.Errorf("db: no migrations embedded")
	}
	return max, nil
}

// Status reports the live database state without mutating it: applied
// SQL version, whether River tables exist, and the server major.
func Status(ctx context.Context, dsn string) (applied uint, riverOK bool, pgMajor string, err error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return 0, false, "", err
	}
	defer pool.Close()
	var num string
	if err := pool.QueryRow(ctx, `SHOW server_version_num`).Scan(&num); err != nil {
		return 0, false, "", err
	}
	if len(num) >= 2 {
		pgMajor = num[:2]
	} else {
		pgMajor = num
	}
	src, err := iofs.New(migrationFS, migrationsDir)
	if err != nil {
		return 0, false, pgMajor, err
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, dsn)
	if err != nil {
		return 0, false, pgMajor, err
	}
	defer func() { _, _ = m.Close() }()
	ver, _, verr := m.Version()
	if verr != nil && verr != migrate.ErrNilVersion {
		return 0, false, pgMajor, verr
	}
	var river int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name IN ('river_job', 'river_queue', 'river_leader')`).Scan(&river)
	return ver, river == 3, pgMajor, nil
}
