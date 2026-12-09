package main

// Release-migrated schema consumption (P7-REM-F05b, v3 §24.6).
// The host CONSUMES prepared schema and REFUSES to start on
// missing/incompatible state. Migration itself belongs to
// release tooling (`studio-migrate up`, run before start —
// never to this process, never to test helpers).

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/migrate"
)

// miniappRegistry is the release migration set this host
// runs against (same modules + order as studio-migrate).
func miniappRegistry() (*migrate.Registry, error) {
	return migrate.NewRegistry([]migrate.ModuleFS{
		{Module: "fx", FS: fx.MigrationFiles(), Dir: "migrations"},
		{Module: "execa", FS: execa.MigrationFiles(), Dir: "migrations"},
		{Module: "execb", FS: execb.MigrationFiles(), Dir: "migrations"},
	})
}

// requirePreparedSchema verifies release-migrated schema and
// refuses startup otherwise (fail-closed with direction —
// never migrates, never guesses).
func requirePreparedSchema(ctx context.Context, pool *pgxpool.Pool) error {
	reg, err := miniappRegistry()
	if err != nil {
		return fmt.Errorf("mom-host: migration registry: %w", err)
	}
	if err := migrate.Verify(ctx, pool, reg); err != nil {
		return fmt.Errorf("mom-host: refusing start: %v — prepare with `studio-migrate up`", err)
	}
	status, err := migrate.Inspect(ctx, pool, reg)
	if err != nil {
		return fmt.Errorf("mom-host: refusing start: schema inspect: %w", err)
	}
	var pending []string
	for _, s := range status {
		if !s.Applied {
			pending = append(pending, s.Migration.ID())
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("mom-host: refusing start: stale schema (%d pending: %s) — run `studio-migrate up`",
			len(pending), strings.Join(pending, ", "))
	}
	return nil
}
