package fx

// Reference Miniapp-userland grant store (ADR-0021, F-01): a TxPolicy over
// Miniapp-owned grant rows. K3 assigns implementations to userland;
// this is the reference Minipps adopt verbatim or replace with an
// equivalent (tenant-bound rows + row-locked reads + UPDATE-based
// revocation, §20.12 re-proven on substitution).
//
// Identity contract (load-bearing, F-01): grant identity is
// (tenant, subject, object, operation). Principals are
// TENANT-LOCAL: the same subject string in two tenants names two
// unrelated identities that MUST NOT share authorization. System
// principals (trigger:*) are tenant-bound exactly like human ones,
// via the trigger's static binding tenant. There is deliberately
// no global/wildcard tenant: cross-tenant authorization has no
// representation and cannot be granted by accident.
//
// Tenant provenance (load-bearing): tenant resolves ONLY from
// trusted runtime context (t1/identity, installed at ingress and
// at worker entry AFTER intake verification). It never comes from
// handler input, job-args strings used raw, error text, or naming
// conventions. Missing/invalid identity fails closed (deny).
// Call sites holding an explicit trusted tenant (attempt path,
// delivery path, detached starts) use the explicit-tenant
// variants, which additionally refuse on context mismatch
// (confused-deputy guard).
//
// Linearization contract (load-bearing, unchanged by F-01):
// CheckTx reads the grant row WITH a row lock inside the caller's
// tx; Revoke UPDATEs the same row (implicit row lock). Check-txs
// and revoke-txs therefore serialize on the row — commit order
// DEFINES authorization vs revocation order, per tenant row.
// Any revocation path that does NOT update these rows (lease
// expiry, external console, TTL) does NOT linearize (documented
// residual — TTL narrows, never closes).

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/tenantctx"
)

// GrantStore is a PG-backed K3 policy (reference implementation).
type GrantStore struct {
	pool *pgxpool.Pool
}

var (
	_ authz.Policy   = (*GrantStore)(nil)
	_ authz.TxPolicy = (*GrantStore)(nil)
)

// NewGrantStore builds the reference policy over pool.
func NewGrantStore(pool *pgxpool.Pool) (*GrantStore, error) {
	if pool == nil {
		return nil, fmt.Errorf("fx: grant store pool required")
	}
	return &GrantStore{pool: pool}, nil
}

func validTenant(tenant string) error {
	if tenant == "" {
		return fmt.Errorf("fx: grant tenant required (tenant-local identity)")
	}
	return nil
}

// Grant inserts (or re-activates) a grant at a new version.
// Re-grant after revocation bumps version (old attempt rows keep
// pointing at the version they were authorized under).
// Tenant is explicit and required: there is no tenant inference.
func (g *GrantStore) Grant(ctx context.Context, tenant, subject, object, operation string) error {
	if err := validTenant(tenant); err != nil {
		return err
	}
	_, err := g.pool.Exec(ctx, `INSERT INTO miniapp_effect_grants
(tenant, subject, object, operation, version, revoked_at) VALUES ($1, $2, $3, $4, 1, NULL)
ON CONFLICT (tenant, subject, object, operation) DO UPDATE SET
  revoked_at = NULL, version = miniapp_effect_grants.version + 1`,
		tenant, subject, object, operation)
	return err
}

// Revoke marks the grant revoked (row lock implicit in UPDATE —
// this is the linearization peer of CheckTx's SELECT FOR UPDATE).
// Revoking an absent grant is a no-op success (idempotent).
// Revocation is tenant-local: other tenants' same-named grants
// are untouched (different rows by construction).
func (g *GrantStore) Revoke(ctx context.Context, tenant, subject, object, operation string) error {
	if err := validTenant(tenant); err != nil {
		return err
	}
	_, err := g.pool.Exec(ctx, `UPDATE miniapp_effect_grants
SET revoked_at = now(), version = version + 1
WHERE tenant = $1 AND subject = $2 AND object = $3 AND operation = $4`,
		tenant, subject, object, operation)
	return err
}

// tenantFromContext resolves the trusted tenant for the frozen
// authz.Policy/authz.TxPolicy interface methods, which carry no
// tenant parameter. Absent or invalid identity denies (false,
// nil) — never errors into allow, never guesses.
func tenantFromContext(ctx context.Context) (string, bool) {
	return tenantctx.Resolve(ctx)
}

// Allows answers from a plain read (non-transactional second gate;
// the tx gate in CheckTx is authoritative). Tenant from trusted
// context; missing identity denies.
func (g *GrantStore) Allows(ctx context.Context, p authz.Permission) (bool, error) {
	if err := p.Validate(); err != nil {
		return false, err
	}
	tenant, ok := tenantFromContext(ctx)
	if !ok {
		return false, nil // default-deny: no trusted tenant
	}
	var revoked bool
	err := g.pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM miniapp_effect_grants
WHERE tenant = $1 AND subject = $2 AND object = $3 AND operation = $4`,
		tenant, p.Subject, p.Object, p.Operation).Scan(&revoked)
	if err != nil {
		if err == pgx.ErrNoRows {
			return false, nil // default-deny: unknown grant
		}
		return false, err
	}
	return !revoked, nil
}

// AllowsTx answers inside the caller's tx WITH a row lock (the
// linearization peer of Revoke's UPDATE). Tenant from trusted
// context; missing identity denies.
func (g *GrantStore) AllowsTx(ctx context.Context, tx pgx.Tx, p authz.Permission) (bool, error) {
	ok, _, err := g.allowsTxVersioned(ctx, tx, p)
	return ok, err
}

func (g *GrantStore) allowsTxVersioned(ctx context.Context, tx pgx.Tx, p authz.Permission) (bool, int, error) {
	if err := p.Validate(); err != nil {
		return false, 0, err
	}
	tenant, ok := tenantFromContext(ctx)
	if !ok {
		return false, 0, nil // default-deny: no trusted tenant
	}
	return g.checkTxVersioned(ctx, tx, tenant, p)
}

// CheckTx is the explicit-tenant check for engine call sites that
// hold a trusted tenant (attempt path, delivery path, detached
// starts). It ALSO verifies context consistency: a present but
// mismatched ambient tenant denies (confused-deputy guard);
// absent context is accepted (the explicit tenant governs).
func (g *GrantStore) CheckTx(ctx context.Context, tx pgx.Tx, tenant string, p authz.Permission) (bool, error) {
	ok, _, err := g.CheckTxVersioned(ctx, tx, tenant, p)
	return ok, err
}

// CheckTxVersioned is CheckTx plus the grant version (for
// attempt-row attribution).
func (g *GrantStore) CheckTxVersioned(ctx context.Context, tx pgx.Tx, tenant string, p authz.Permission) (bool, int, error) {
	if err := p.Validate(); err != nil {
		return false, 0, err
	}
	if _, err := tenantctx.VerifyInstall(ctx, tenant); err != nil {
		return false, 0, nil // explicit tenant missing or ambient contradicts it: deny
	}
	return g.checkTxVersioned(ctx, tx, tenant, p)
}

func (g *GrantStore) checkTxVersioned(ctx context.Context, tx pgx.Tx, tenant string, p authz.Permission) (bool, int, error) {
	var revoked bool
	var version int
	err := tx.QueryRow(ctx, `SELECT revoked_at IS NOT NULL, version FROM miniapp_effect_grants
WHERE tenant = $1 AND subject = $2 AND object = $3 AND operation = $4 FOR UPDATE`,
		tenant, p.Subject, p.Object, p.Operation).Scan(&revoked, &version)
	if err != nil {
		if err == pgx.ErrNoRows {
			return false, 0, nil
		}
		return false, 0, err
	}
	return !revoked, version, nil
}
