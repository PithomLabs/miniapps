// Package agglock owns the aggregate advisory-lock statement
// (v3 §4.6): ONE function shared by every executor (execa,
// execb, execd). Cross-class serialization (a Command and a Job
// touching estimate:e-123) depends on BYTE-IDENTICAL lock names —
// a second spelling would silently split serialization domains.
// This package is the single source; no executor inlines its own.
package agglock

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Lock acquires the transaction-scoped aggregate lock. Components
// join with \x1f (NUL is unrepresentable in PG text); residual
// join ambiguity can only over-serialize (safe direction).
// MUST run after BEGIN + tenant context (O3 order), as the first
// application-visible DB operation of the guarded segment.
func Lock(ctx context.Context, tx pgx.Tx, tenant, typ, id string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`,
		"miniapp.aggregate:\x1f"+tenant+"\x1f"+typ, id)
	return err
}
