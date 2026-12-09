package pgstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
)

// JournalStore is the K5 Postgres implementation over the canonical
// adapter. Every transition is a single conditional UPDATE
// (state + version/fencing match), so concurrent deciders serialize
// in Postgres: exactly one wins, losers get ErrFenced or
// ErrBadTransition — never a lost update.
type JournalStore struct {
	pool *pgxpool.Pool
}

// Journal returns the K5 store over this handle.
func (s *Store) Journal() *JournalStore { return &JournalStore{pool: s.pool} }

func (st *JournalStore) Open(ctx context.Context, k journal.Key) (journal.Effect, error) {
	var zero journal.Effect
	if err := k.Validate(); err != nil {
		return zero, err
	}
	var out journal.Effect
	err := st.pool.QueryRow(ctx, `
INSERT INTO kernel_effects AS e (tenant, namespace, op, state)
VALUES ($1, $2, $3, 'PENDING')
ON CONFLICT (tenant, namespace, op) DO NOTHING
RETURNING state, version`, k.Tenant, k.Namespace, k.Key).Scan(&out.State, &out.Version)
	if err != nil {
		if err != pgx.ErrNoRows {
			return zero, err
		}
		return st.Lookup(ctx, k) // idempotent open: return existing
	}
	var n int
	if err := st.pool.QueryRow(ctx,
		`SELECT count(*) FROM kernel_attempts WHERE tenant = $1 AND namespace = $2 AND op = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&n); err != nil {
		return zero, err
	}
	out.Attempts = n
	return out, nil
}

func (st *JournalStore) BeginAttempt(ctx context.Context, k journal.Key) (journal.Attempt, error) {
	var zero journal.Attempt
	if err := k.Validate(); err != nil {
		return zero, err
	}
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var state string
	var version int64
	if err := tx.QueryRow(ctx, `
SELECT state, version FROM kernel_effects
WHERE tenant = $1 AND namespace = $2 AND op = $3 FOR UPDATE`,
		k.Tenant, k.Namespace, k.Key).Scan(&state, &version); err != nil {
		if err == pgx.ErrNoRows {
			return zero, journal.ErrNoEffect
		}
		return zero, err
	}
	if state != journal.StatePending {
		return zero, &journal.ErrBadTransition{From: state, Op: "begin attempt"}
	}
	var number int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) + 1 FROM kernel_attempts WHERE tenant = $1 AND namespace = $2 AND op = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&number); err != nil {
		return zero, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE kernel_effects SET state = 'ATTEMPTING', version = version + 1, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND op = $3 AND state = 'PENDING' AND version = $4`,
		k.Tenant, k.Namespace, k.Key, version); err != nil {
		return zero, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO kernel_attempts (tenant, namespace, op, attempt, state) VALUES ($1, $2, $3, $4, 'ATTEMPTING')`,
		k.Tenant, k.Namespace, k.Key, number); err != nil {
		return zero, err
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, err
	}
	return journal.Attempt{Number: number, State: journal.StateAttempting}, nil
}

func (st *JournalStore) Decide(ctx context.Context, k journal.Key, number int, outcome, evidence string) error {
	if err := k.Validate(); err != nil {
		return err
	}
	switch outcome {
	case journal.StateConfirmed, journal.StateFailed, journal.StateUnknown:
	default:
		return fmt.Errorf("kernel: outcome %q not terminal", outcome)
	}
	if strings.TrimSpace(evidence) == "" {
		return fmt.Errorf("kernel: decide requires decision evidence (a reasonless decision is H10's hole)")
	}
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var state string
	var latest int
	err = tx.QueryRow(ctx, `
SELECT e.state, (SELECT max(a.attempt) FROM kernel_attempts a
 WHERE a.tenant = e.tenant AND a.namespace = e.namespace AND a.op = e.op)
FROM kernel_effects e WHERE e.tenant = $1 AND e.namespace = $2 AND e.op = $3 FOR UPDATE`,
		k.Tenant, k.Namespace, k.Key).Scan(&state, &latest)
	if err != nil {
		if err == pgx.ErrNoRows {
			return journal.ErrNoEffect
		}
		return err
	}
	if state != journal.StateAttempting {
		return &journal.ErrBadTransition{From: state, Op: "decide"}
	}
	if latest != number {
		return journal.ErrFenced
	}
	atag, err := tx.Exec(ctx, `
UPDATE kernel_attempts SET state = $4, close_evidence = $5
WHERE tenant = $1 AND namespace = $2 AND op = $3 AND attempt = $6 AND state = 'ATTEMPTING'`,
		k.Tenant, k.Namespace, k.Key, outcome, evidence, number)
	if err != nil {
		return err
	}
	if atag.RowsAffected() != 1 {
		return journal.ErrFenced
	}
	tag, err := tx.Exec(ctx, `
UPDATE kernel_effects SET state = $4, version = version + 1, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND op = $3 AND state = 'ATTEMPTING'`,
		k.Tenant, k.Namespace, k.Key, outcome)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return journal.ErrFenced
	}
	return tx.Commit(ctx)
}

func (st *JournalStore) Retry(ctx context.Context, k journal.Key, noEffectEvidence string) (journal.Attempt, error) {
	var zero journal.Attempt
	if err := k.Validate(); err != nil {
		return zero, err
	}
	if strings.TrimSpace(noEffectEvidence) == "" {
		return zero, fmt.Errorf("kernel: retry requires no-effect evidence")
	}
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var state string
	if err := tx.QueryRow(ctx,
		`SELECT state FROM kernel_effects WHERE tenant = $1 AND namespace = $2 AND op = $3 FOR UPDATE`,
		k.Tenant, k.Namespace, k.Key).Scan(&state); err != nil {
		if err == pgx.ErrNoRows {
			return zero, journal.ErrNoEffect
		}
		return zero, err
	}
	if state != journal.StateFailed {
		return zero, &journal.ErrBadTransition{From: state, Op: "retry"}
	}
	var number int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) + 1 FROM kernel_attempts WHERE tenant = $1 AND namespace = $2 AND op = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&number); err != nil {
		return zero, err
	}
	if _, err := tx.Exec(ctx, `
UPDATE kernel_effects SET state = 'ATTEMPTING', version = version + 1, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND op = $3 AND state = 'FAILED'`,
		k.Tenant, k.Namespace, k.Key); err != nil {
		return zero, err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO kernel_attempts (tenant, namespace, op, attempt, state, open_evidence)
VALUES ($1, $2, $3, $4, 'ATTEMPTING', $5)`,
		k.Tenant, k.Namespace, k.Key, number, noEffectEvidence); err != nil {
		return zero, err
	}
	if err := tx.Commit(ctx); err != nil {
		return zero, err
	}
	return journal.Attempt{Number: number, State: journal.StateAttempting, OpenEvidence: noEffectEvidence}, nil
}

func (st *JournalStore) Resolve(ctx context.Context, k journal.Key, outcome, evidence string) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if outcome != journal.StateConfirmed && outcome != journal.StateFailed {
		return fmt.Errorf("kernel: resolve target %q must be CONFIRMED or FAILED", outcome)
	}
	if strings.TrimSpace(evidence) == "" {
		return fmt.Errorf("kernel: resolve requires reconciler evidence")
	}
	tag, err := st.pool.Exec(ctx, `
UPDATE kernel_effects
SET state = $4, version = version + 1, resolved_evidence = $5, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND op = $3 AND state = 'UNKNOWN'`,
		k.Tenant, k.Namespace, k.Key, outcome, evidence)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return st.reconcileMiss(ctx, k, "resolve")
	}
	return nil
}

func (st *JournalStore) Lookup(ctx context.Context, k journal.Key) (journal.Effect, error) {
	var zero journal.Effect
	if err := k.Validate(); err != nil {
		return zero, err
	}
	var out journal.Effect
	err := st.pool.QueryRow(ctx, `
SELECT e.state, e.version, e.resolved_evidence, (SELECT count(*) FROM kernel_attempts a
 WHERE a.tenant = e.tenant AND a.namespace = e.namespace AND a.op = e.op)
FROM kernel_effects e WHERE e.tenant = $1 AND e.namespace = $2 AND e.op = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&out.State, &out.Version, &out.ResolvedEvidence, &out.Attempts)
	if err != nil {
		if err == pgx.ErrNoRows {
			return zero, journal.ErrNoEffect
		}
		return zero, err
	}
	return out, nil
}

func (st *JournalStore) Attempts(ctx context.Context, k journal.Key) ([]journal.Attempt, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	rows, err := st.pool.Query(ctx, `
SELECT a.attempt, a.state, a.open_evidence, a.close_evidence
FROM kernel_attempts a
JOIN kernel_effects e ON e.tenant = a.tenant AND e.namespace = a.namespace AND e.op = a.op
WHERE a.tenant = $1 AND a.namespace = $2 AND a.op = $3
ORDER BY a.attempt`, k.Tenant, k.Namespace, k.Key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []journal.Attempt
	for rows.Next() {
		var a journal.Attempt
		if err := rows.Scan(&a.Number, &a.State, &a.OpenEvidence, &a.CloseEvidence); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		var n int
		if err := st.pool.QueryRow(ctx,
			`SELECT count(*) FROM kernel_effects WHERE tenant = $1 AND namespace = $2 AND op = $3`,
			k.Tenant, k.Namespace, k.Key).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, journal.ErrNoEffect
		}
		// Known op, zero attempts: non-nil empty (M3 empty pin —
		// matches Memory; callers never branch on nil here).
		return []journal.Attempt{}, nil
	}
	return out, nil
}

func (st *JournalStore) reconcileMiss(ctx context.Context, k journal.Key, op string) error {
	var state string
	err := st.pool.QueryRow(ctx,
		`SELECT state FROM kernel_effects WHERE tenant = $1 AND namespace = $2 AND op = $3`,
		k.Tenant, k.Namespace, k.Key).Scan(&state)
	if err != nil {
		if err == pgx.ErrNoRows {
			return journal.ErrNoEffect
		}
		return err
	}
	return &journal.ErrBadTransition{From: state, Op: op}
}

// ReceiptStore is the K8 Postgres implementation over the canonical
// adapter. Append-only: write-once per (op, attempt) via the primary
// key — a second append fails closed.
type ReceiptStore struct {
	pool *pgxpool.Pool
}

// Receipts returns the K8 store over this handle.
func (s *Store) Receipts() *ReceiptStore { return &ReceiptStore{pool: s.pool} }

func (st *ReceiptStore) Append(ctx context.Context, k receipts.Key, r receipts.Receipt) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	ev, err := json.Marshal(r.Evidence)
	if err != nil {
		return fmt.Errorf("kernel: receipt encode: %w", err)
	}
	// Strict write-once (matches Memory): any second append fails,
	// identical or not. A caller that lost the first response
	// recovers via List, never via blind rewrite.
	var wrote bool
	err = st.pool.QueryRow(ctx, `
INSERT INTO kernel_receipts AS r (tenant, namespace, op, attempt, outcome, evidence, at, actor, digest)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (tenant, namespace, op, attempt) DO NOTHING
RETURNING true`, k.Tenant, k.Namespace, k.Op, k.Attempt, r.Outcome, ev, r.At, r.Actor, r.Digest).Scan(&wrote)
	if err != nil {
		if err == pgx.ErrNoRows {
			return receipts.ErrDuplicateReceipt
		}
		return err
	}
	return nil
}

func (st *ReceiptStore) List(ctx context.Context, tenant, namespace, op string) ([]receipts.Receipt, error) {
	rows, err := st.pool.Query(ctx, `
SELECT outcome, evidence, at, actor, digest FROM kernel_receipts
WHERE tenant = $1 AND namespace = $2 AND op = $3 ORDER BY attempt`,
		tenant, namespace, op)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []receipts.Receipt
	for rows.Next() {
		var r receipts.Receipt
		var ev []byte
		if err := rows.Scan(&r.Outcome, &ev, &r.At, &r.Actor, &r.Digest); err != nil {
			return nil, err
		}
		r.Evidence = map[string]string{}
		if err := json.Unmarshal(ev, &r.Evidence); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		// Unknown op, zero receipts: non-nil empty (M3 empty pin).
		return []receipts.Receipt{}, nil
	}
	return out, nil
}
