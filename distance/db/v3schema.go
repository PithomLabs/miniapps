package db

import (
	"context"
	"fmt"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/migrate"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/jackc/pgx/v5/pgxpool"
)

// V3Registry is the release migration set for the v3 demo runtime
// (fx → execa → execb module order, embedded MigrationFiles).
// Single source for dbctl, serve boot verification, demo setup,
// and tests — never inline this list elsewhere.
func V3Registry() (*migrate.Registry, error) {
	return migrate.NewRegistry([]migrate.ModuleFS{
		{Module: "fx", FS: fx.MigrationFiles(), Dir: "migrations"},
		{Module: "execa", FS: execa.MigrationFiles(), Dir: "migrations"},
		{Module: "execb", FS: execb.MigrationFiles(), Dir: "migrations"},
	})
}

// V3Migrate applies pending v3 runtime migrations (idempotent,
// release-migrator semantics) plus the T1 durable workflow schema
// (separate migrator — flows need durable_workflows/steps/signals).
// Callers run Migrate (Distance + River + Kernel) first, then this.
func V3Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	reg, err := V3Registry()
	if err != nil {
		return err
	}
	if _, err := migrate.Migrate(ctx, pool, reg); err != nil {
		return err
	}
	_, err = durable.MigrateUp(ctx, pool)
	return err
}

// V3Verify refuses unless the v3 runtime schema is fully applied
// (serve boot gate + setup checks; direction included, never
// migrates — preparation is the caller's job).
func V3Verify(ctx context.Context, pool *pgxpool.Pool) error {
	reg, err := V3Registry()
	if err != nil {
		return err
	}
	if err := migrate.Verify(ctx, pool, reg); err != nil {
		return fmt.Errorf("v3 schema not prepared (%v) — run `dbctl up`", err)
	}
	status, err := migrate.Inspect(ctx, pool, reg)
	if err != nil {
		return fmt.Errorf("v3 schema inspect: %w", err)
	}
	for _, s := range status {
		if !s.Applied {
			return fmt.Errorf("v3 schema stale (%s pending) — run `dbctl up`", s.Migration.ID())
		}
	}
	var regclass *string
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.durable_workflows')::text`).Scan(&regclass); err != nil || regclass == nil {
		return fmt.Errorf("v3 durable schema missing — run `dbctl up`")
	}
	return nil
}
