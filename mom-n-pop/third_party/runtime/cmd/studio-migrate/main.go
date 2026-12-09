// Command studio-migrate is the versioned release/runtime migration
// tool for the Miniapp schema (v3 §24.6, F-05). It owns production
// migration; test helpers and application startup must never call it.
//
// Usage:
//
//	studio-migrate -dsn DSN status                  # applied vs known vs drift
//	studio-migrate -dsn DSN check                   # fail-closed verification (CI gate)
//	studio-migrate -dsn DSN up                      # apply pending in order
//	studio-migrate -dsn DSN baseline -module fx -through 2 -actor NAME -reason TEXT
//
// DSN comes from -dsn or STUDIO_MIGRATE_DSN. DSN-path failures
// print static text (pool errors can echo DSN material).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/migrate"
	"github.com/PithomLabs/miniapp-studio/secretspan"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("studio-migrate", flag.ContinueOnError)
	dsn := fs.String("dsn", os.Getenv("STUDIO_MIGRATE_DSN"), "target database DSN")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 || *dsn == "" {
		fmt.Fprintln(os.Stderr, "usage: studio-migrate -dsn DSN <status|check|up|baseline> [flags]")
		return 2
	}
	reg, err := migrate.NewRegistry([]migrate.ModuleFS{
		{Module: "fx", FS: fx.MigrationFiles(), Dir: "migrations"},
		{Module: "execa", FS: execa.MigrationFiles(), Dir: "migrations"},
		{Module: "execb", FS: execb.MigrationFiles(), Dir: "migrations"},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "studio-migrate: registry: %v\n", redact(err.Error()))
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		return failStatic()
	}
	defer pool.Close()
	out, err := dispatch(ctx, pool, reg, rest[0], rest[1:])
	if err != nil {
		// Migration errors name modules/versions only — never DSNs.
		fmt.Fprintf(os.Stderr, "studio-migrate: %v\n", redact(err.Error()))
		return 1
	}
	fmt.Print(redact(out))
	return 0
}

// redact strips credential-shaped spans from CLI output
// (M-10: terminal output is piped/logged — defense in depth
// even though writers avoid secrets by construction).
func redact(s string) string {
	return secretspan.RedactSpans(s)
}

func failStatic() int {
	fmt.Fprintln(os.Stderr, "studio-migrate: cannot reach database (check DSN)")
	return 1
}

func dispatch(ctx context.Context, pool *pgxpool.Pool, reg *migrate.Registry, verb string, args []string) (string, error) {
	switch verb {
	case "status":
		return cmdStatus(ctx, pool, reg)
	case "check":
		if err := migrate.Verify(ctx, pool, reg); err != nil {
			return "", err
		}
		return "schema: consistent\n", nil
	case "up":
		applied, err := migrate.Migrate(ctx, pool, reg)
		if err != nil {
			return "", err
		}
		if len(applied) == 0 {
			return "schema: already current\n", nil
		}
		out := "applied:\n"
		for _, m := range applied {
			out += "  " + m.ID() + "\n"
		}
		return out, nil
	case "baseline":
		fs := flag.NewFlagSet("baseline", flag.ContinueOnError)
		module := fs.String("module", "", "module to baseline (fx|execa|execb)")
		through := fs.Int("through", 0, "highest version attested present")
		actor := fs.String("actor", "", "attesting actor (required)")
		reason := fs.String("reason", "", "attestation reason (required)")
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		if *module == "" || *through <= 0 {
			return "", fmt.Errorf("baseline needs -module and -through")
		}
		if err := migrate.Baseline(ctx, pool, reg, *module, *through, *actor, *reason); err != nil {
			return "", err
		}
		return fmt.Sprintf("baselined: %s through %d\n", *module, *through), nil
	default:
		return "", fmt.Errorf("unknown verb %q", verb)
	}
}

func cmdStatus(ctx context.Context, pool *pgxpool.Pool, reg *migrate.Registry) (string, error) {
	status, err := migrate.Inspect(ctx, pool, reg)
	if err != nil {
		return "", err
	}
	out := ""
	for _, s := range status {
		state := "pending"
		switch {
		case s.Drift:
			state = "DRIFT"
		case s.Applied:
			state = "applied"
		}
		out += fmt.Sprintf("%-28s %s\n", s.Migration.ID(), state)
	}
	return out, nil
}
