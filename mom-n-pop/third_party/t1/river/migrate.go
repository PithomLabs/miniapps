package river

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// MigrateUp runs River's version-pinned migration set to latest over pool.
// Call it from Studio's migrate path (never auto-migrate at worker start:
// schema changes ride explicit migrate runs, like every other table set).
func MigrateUp(ctx context.Context, pool *pgxpool.Pool) (*rivermigrate.MigrateResult, error) {
	if pool == nil {
		return nil, fmt.Errorf("river: migrate pool required")
	}
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return nil, fmt.Errorf("river: migrator: %w", err)
	}
	res, err := m.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		return nil, fmt.Errorf("river: migrate up: %w", err)
	}
	return res, nil
}

// MigrationVersions lists the embedded migration set without touching the
// database (introspection for tests and drift review).
func MigrationVersions(pool *pgxpool.Pool) ([]rivermigrate.Migration, error) {
	if pool == nil {
		return nil, fmt.Errorf("river: migrate pool required")
	}
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return nil, fmt.Errorf("river: migrator: %w", err)
	}
	return m.AllVersions(), nil
}
