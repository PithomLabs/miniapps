package fx

// Per-attempt authorization transaction (ADR-0021, v3 §16.3): the
// DEFINED linearization point between authorization and revocation.
// One tx: grant re-read FOR UPDATE + write-once attempt row. Commit
// order vs revocation-tx commits DEFINES the order — no check-then-
// act gap exists inside this function (the gap the B1-GATE record
// proves frozen DoEffect cannot close on its own).

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
)

// ErrAttemptDenied reports an authorization refusal for one effect
// attempt (no provider call was made — zero-call proof lives in the
// journal attempt record + the driver's denied evidence).
var ErrAttemptDenied = errors.New("fx: effect attempt denied")

// Authorization is the durable authorization handle: the committed
// attempt row's identity. It proves THIS attempt was authorized
// under a recorded principal + policy version; it confers no
// execution rights (K6/journal gate execution — the row is evidence).
type Authorization struct {
	Tenant    string
	Namespace string
	OpKey     string
	Attempt   int
	Principal string
	Version   int
}

// AuthorizeAttempt commits one authorization (or denies). attemptSeq
// SHOULD be journal-attempt-count+1 (see ADR-0021 on adopt-path
// numbering drift — safety-unaffecting, audit-visible). The row
// insert is idempotent-convergent (UNIQUE + re-read): crash retry
// re-authorizes the same sequence without forking.
func AuthorizeAttempt(ctx context.Context, pool *pgxpool.Pool, store *GrantStore,
	perm authz.Permission, tenant, namespace, opKey string, attemptSeq int,
) (*Authorization, error) {
	if pool == nil || store == nil {
		return nil, fmt.Errorf("fx: authorize needs pool and grant store")
	}
	if attemptSeq < 1 {
		return nil, fmt.Errorf("fx: attempt sequence must be >= 1")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// F-01: explicit trusted tenant (the attempt row's tenant —
	// the SAME value recorded below, so lookup and evidence can
	// never disagree; ambient mismatch additionally denies).
	ok, version, err := store.CheckTxVersioned(ctx, tx, tenant, perm)
	if err != nil {
		return nil, err
	}
	if !ok {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("%w: %s cannot %s on %s", ErrAttemptDenied,
			perm.Subject, perm.Operation, perm.Object)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_effect_attempt_authz
(tenant, namespace, op_key, attempt, principal, version)
VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
		tenant, namespace, opKey, attemptSeq, perm.Subject, version); err != nil {
		return nil, err
	}
	var gotVersion int
	if err := tx.QueryRow(ctx, `SELECT version FROM miniapp_effect_attempt_authz
WHERE tenant = $1 AND namespace = $2 AND op_key = $3 AND attempt = $4 AND principal = $5`,
		tenant, namespace, opKey, attemptSeq, perm.Subject).Scan(&gotVersion); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &Authorization{Tenant: tenant, Namespace: namespace, OpKey: opKey,
		Attempt: attemptSeq, Principal: perm.Subject, Version: gotVersion}, nil
}

// PriorAttemptAuth reports whether an authorization row already
// exists for this attempt sequence (F-02 re-call gate). A row
// means a previous try reached pre-send authorization — the
// provider Call may have executed (crash between authorize and
// Call return leaves exactly this state) — so the provider is
// possibly-sent. No row means this sequence never reached
// pre-send (denials and authz-infra failures write nothing, and
// both are provably send-free). Journal growth (Retry re-open)
// moves later attempts to new sequences, so a reconciled
// NotApplied re-open never trips on the old row. Query failure
// is an error (callers fail closed — hold, never resend).
func (g *GrantStore) PriorAttemptAuth(ctx context.Context, tenant, namespace, opKey string,
	attemptSeq int, principal string) (bool, error) {
	var prior bool
	if err := g.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM miniapp_effect_attempt_authz
WHERE tenant = $1 AND namespace = $2 AND op_key = $3 AND attempt = $4 AND principal = $5)`,
		tenant, namespace, opKey, attemptSeq, principal).Scan(&prior); err != nil {
		return false, err
	}
	return prior, nil
}
