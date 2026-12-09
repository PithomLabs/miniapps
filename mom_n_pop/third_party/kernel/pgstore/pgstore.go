// Package pgstore is the canonical Miniapp-owned Postgres adapter
// for Kernel v0 persistent primitives (roadmap8.3 §3.7 store freeze:
// Postgres is the ONLY supported v0 adapter; K7 is pure and needs
// none). It installs into the Miniapp's OWN database — never Studio
// Postgres — with kernel_-prefixed tables that cannot collide with
// Miniapp domain tables.
//
// WU-KLIB ships the adapter shell (pool, migrations) plus the K4/K6
// stores. WU-KEFFECT extends this SAME package with the K5/K8
// tables — K5/K6/K8 share exactly one canonical store (owner
// invariant); a second adapter is a defect, not an option.
package pgstore

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

//go:embed migrations/*.up.sql
var migrationFS embed.FS

// Store is the canonical adapter handle: one pool, applied
// migrations, and the K4/K6 implementations over it.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the Miniapp-owned database. dsn comes from the
// Miniapp's environment and is never logged.
func Open(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("kernel: open db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("kernel: ping db: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// The pool stays unexported (RU-A8): no Miniapp-reachable accessor
// returns pools or transactions — composition happens inside the
// canonical adapter and the authorized minirun surface. Same-package
// tests use the field directly.

// migrateLockKey serializes Kernel first boot: first 8 bytes of
// sha256("miniapp-kernel/migrate/v1") as int64. Fixed forever —
// every Miniapp process contends on the same key.
const migrateLockKey int64 = -8741572811794280479

// Migrate applies pending Kernel migrations in filename order,
// tracked in kernel_schema_migrations. Idempotent; Miniapps run it
// at boot before opening domain stores.
//
// Boot contract: safe for concurrent boot. The whole run holds one
// session advisory lock on a dedicated connection (single-flight
// across processes); a lock failure is an error, never a silent
// skip. The lock releases before return — pooled connections never
// retain it.
func (s *Store) Migrate(ctx context.Context) (err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("kernel: migrate acquire: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return fmt.Errorf("kernel: migrate lock: %w", err)
	}
	defer func() {
		// The lock MUST release: pooled sessions outlive this call.
		// A release failure is reported (fail closed — the operator
		// must know the key may still be held).
		_, uerr := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrateLockKey)
		if uerr != nil && err == nil {
			err = fmt.Errorf("kernel: migrate unlock: %w", uerr)
		}
	}()
	if _, err := conn.Exec(ctx,
		`CREATE TABLE IF NOT EXISTS kernel_schema_migrations (version TEXT PRIMARY KEY)`); err != nil {
		return fmt.Errorf("kernel: migrate version table: %w", err)
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("kernel: migrate read embedded: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		var applied bool
		if err := conn.QueryRow(ctx,
			`SELECT true FROM kernel_schema_migrations WHERE version = $1`, name).Scan(&applied); err == nil && applied {
			continue
		}
		sql, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("kernel: migrate read %s: %w", name, err)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("kernel: migrate begin: %w", err)
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("kernel: migrate apply %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO kernel_schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("kernel: migrate record %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("kernel: migrate commit %s: %w", name, err)
		}
	}
	return nil
}

// AuditSink is the K4 Postgres implementation. Append-only: this
// file contains no UPDATE or DELETE against audit rows.
type AuditSink struct {
	pool *pgxpool.Pool
}

// Sink returns the K4 sink over this store.
func (s *Store) Sink() *AuditSink { return &AuditSink{pool: s.pool} }

// Append implements audit.Sink.
func (a *AuditSink) Append(ctx context.Context, e audit.Event) error {
	if err := e.Validate(); err != nil {
		return err
	}
	details, err := json.Marshal(e.Details)
	if err != nil {
		return fmt.Errorf("kernel: audit encode: %w", err)
	}
	_, err = a.pool.Exec(ctx,
		`INSERT INTO kernel_audit_events
		 (tenant, actor, action, outcome, details, at, object, correlation_id, provenance, digest)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		e.Tenant, e.Actor, e.Action, e.Outcome, details, e.At,
		e.Object, e.CorrelationID, e.Provenance, e.Digest)
	return err
}

// IdempotencyStore is the K6 Postgres implementation.
type IdempotencyStore struct {
	pool *pgxpool.Pool
}

// Idempotency returns the K6 store over this handle.
func (s *Store) Idempotency() *IdempotencyStore {
	return &IdempotencyStore{pool: s.pool}
}

// ttlSeconds renders a lease TTL for make_interval. Callers validate
// positivity first (fail closed — unbounded claims never issue).
func ttlSeconds(ttl time.Duration) float64 { return ttl.Seconds() }

// Claim implements idempotency.Store with first-writer-wins plus a
// database-time lease (generation 1). Losers read the current lease
// back (decided: read the outcome; in-progress: await or Adopt past
// expiry).
func (st *IdempotencyStore) Claim(ctx context.Context, k idempotency.Key, ttl time.Duration) (bool, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := k.Validate(); err != nil {
		return false, zero, err
	}
	if ttl <= 0 {
		return false, zero, fmt.Errorf("kernel: idempotency ttl must be positive")
	}
	var out idempotency.Outcome
	err := st.pool.QueryRow(ctx, `
INSERT INTO kernel_idempotency AS k (tenant, namespace, key, lease_until)
VALUES ($1, $2, $3, now() + make_interval(secs => $4))
ON CONFLICT (tenant, namespace, key) DO NOTHING
RETURNING completed, failed, result, err_text, generation, lease_until, claimed_at`,
		k.Tenant, k.Namespace, k.Key, ttlSeconds(ttl)).Scan(
		&out.Completed, &out.Failed, &out.Result, &out.ErrText,
		&out.Generation, &out.LeaseUntil, &out.ClaimedAt)
	if err != nil {
		if err != pgx.ErrNoRows {
			return false, zero, err
		}
		out, err = st.Lookup(ctx, k)
		if err != nil {
			return false, zero, err
		}
		return false, out, nil
	}
	return true, out, nil
}

// Adopt implements idempotency.Store: single-statement conditional
// takeover (expired AND undecided, generation bumped, lease
// re-armed) — concurrent adopters serialize in Postgres, exactly one
// wins. Adopt refuses already-decided claims (the recorded outcome
// returns with ErrAlreadyDecided — read it, never re-fire).
// Expiry evaluates now() INSIDE the statement: no Go timestamp
// enters the decision, so worker-local skew cannot cause premature
// (or belated) adoption.
func (st *IdempotencyStore) Adopt(ctx context.Context, k idempotency.Key, ttl time.Duration) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := k.Validate(); err != nil {
		return zero, err
	}
	if ttl <= 0 {
		return zero, fmt.Errorf("kernel: idempotency ttl must be positive")
	}
	var out idempotency.Outcome
	err := st.pool.QueryRow(ctx, `
UPDATE kernel_idempotency AS k
SET generation = k.generation + 1,
    lease_until = now() + make_interval(secs => $4),
    updated_at = now()
WHERE k.tenant = $1 AND k.namespace = $2 AND k.key = $3
  AND NOT k.completed AND NOT k.failed
  AND k.lease_until <= now()
RETURNING k.completed, k.failed, k.result, k.err_text, k.generation, k.lease_until, k.claimed_at`,
		k.Tenant, k.Namespace, k.Key, ttlSeconds(ttl)).Scan(
		&out.Completed, &out.Failed, &out.Result, &out.ErrText,
		&out.Generation, &out.LeaseUntil, &out.ClaimedAt)
	if err != nil {
		if err != pgx.ErrNoRows {
			return zero, err
		}
		return st.reconcileAdoptMiss(ctx, k)
	}
	return out, nil
}

// Renew implements idempotency.Store: the lease extends iff the
// generation matches (single conditional statement, database time).
func (st *IdempotencyStore) Renew(ctx context.Context, k idempotency.Key, generation int64, ttl time.Duration) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if ttl <= 0 {
		return fmt.Errorf("kernel: idempotency ttl must be positive")
	}
	tag, err := st.pool.Exec(ctx, `
UPDATE kernel_idempotency AS k
SET lease_until = now() + make_interval(secs => $4),
    updated_at = now()
WHERE k.tenant = $1 AND k.namespace = $2 AND k.key = $3
  AND NOT k.completed AND NOT k.failed
  AND k.generation = $5`,
		k.Tenant, k.Namespace, k.Key, ttlSeconds(ttl), generation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return st.reconcileRenewMiss(ctx, k, generation)
	}
	return nil
}

// reconcileAdoptMiss classifies a no-row adoption (diagnostic SELECTs
// after the atomic statement — the UPDATE's atomicity is what
// serializes winners; these only name the cause). Decided claims
// return their recorded outcome WITH ErrAlreadyDecided (read it,
// never re-fire).
func (st *IdempotencyStore) reconcileAdoptMiss(ctx context.Context, k idempotency.Key) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	out, err := st.Lookup(ctx, k)
	if err != nil {
		return zero, err // ErrNoClaim when the key never existed
	}
	if out.Completed || out.Failed {
		return out, idempotency.ErrAlreadyDecided
	}
	return zero, idempotency.ErrLeaseHeld
}

// reconcileRenewMiss classifies a no-row renewal.
func (st *IdempotencyStore) reconcileRenewMiss(ctx context.Context, k idempotency.Key, generation int64) error {
	out, err := st.Lookup(ctx, k)
	if err != nil {
		return err
	}
	if out.Completed || out.Failed {
		return idempotency.ErrAlreadyDecided
	}
	// Generation differs, or matched-but-missed (lost a concurrent
	// transition race): either way this holder no longer owns the
	// key — stand down.
	return idempotency.ErrFenced
}

// Complete implements idempotency.Store (write-once result).
func (st *IdempotencyStore) Complete(ctx context.Context, k idempotency.Key, result []byte) error {
	if err := k.Validate(); err != nil {
		return err
	}
	tag, err := st.pool.Exec(ctx, `
UPDATE kernel_idempotency
SET completed = true, result = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
		k.Tenant, k.Namespace, k.Key, result)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return st.reconcileMiss(ctx, k, "complete")
	}
	return nil
}

// Fail implements idempotency.Store (terminal failure).
func (st *IdempotencyStore) Fail(ctx context.Context, k idempotency.Key, errText string) error {
	if err := k.Validate(); err != nil {
		return err
	}
	tag, err := st.pool.Exec(ctx, `
UPDATE kernel_idempotency
SET failed = true, err_text = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
		k.Tenant, k.Namespace, k.Key, errText)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return st.reconcileMiss(ctx, k, "fail")
	}
	return nil
}

// Lookup implements idempotency.Store.
func (st *IdempotencyStore) Lookup(ctx context.Context, k idempotency.Key) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := k.Validate(); err != nil {
		return zero, err
	}
	var out idempotency.Outcome
	err := st.pool.QueryRow(ctx, `
SELECT completed, failed, result, err_text, generation, lease_until, claimed_at
FROM kernel_idempotency
WHERE tenant = $1 AND namespace = $2 AND key = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&out.Completed, &out.Failed, &out.Result, &out.ErrText,
		&out.Generation, &out.LeaseUntil, &out.ClaimedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return zero, idempotency.ErrNoClaim
		}
		return zero, err
	}
	return out, nil
}

// reconcileMiss distinguishes "no such claim" from "already
// decided" when a conditional write matches nothing.
func (st *IdempotencyStore) reconcileMiss(ctx context.Context, k idempotency.Key, op string) error {
	var n int
	if err := st.pool.QueryRow(ctx,
		`SELECT count(*) FROM kernel_idempotency WHERE tenant = $1 AND namespace = $2 AND key = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return idempotency.ErrNoClaim
	}
	return fmt.Errorf("kernel: idempotency result already recorded (%s refused)", op)
}
