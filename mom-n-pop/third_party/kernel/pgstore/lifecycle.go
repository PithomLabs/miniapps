package pgstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// Lifecycle bundles (ADR-Kernel-0001): *Store implements
// minirun.AtomicLifecycle with grant check + lifecycle transition +
// K6 close as ONE transaction per method. Lock order is fixed
// grant→lifecycle→K6 (the policy's grant-row locks first via the
// passed tx, then the lifecycle row FOR UPDATE, then K6 writes —
// deadlock-free by construction; every bundle tx follows it, never
// the reverse).
//
// Memory-equivalence, stated plainly: the Memory bundle holds one
// mutex across check+mutate, so absent-row reads and conditional
// inserts are atomic there by construction. Postgres cannot lock an
// absent row, so the PG bundle uses INSERT..ON CONFLICT DO NOTHING
// plus re-read-and-follow: a lost insert race re-reads the winner's
// row and follows its state (request recorded exactly once — a lost
// cancel is not an option). Observables match Memory in all cases;
// only the mechanism differs (documented per method).
//
// Denial audits emit AFTER rollback on a fresh statement (a denial
// rolls its tx back — an in-tx denial audit would vanish with it —
// while Memory persists its denial; post-rollback emission keeps
// both backends' denial evidence). Crash between rollback and the
// denial emit loses only the denial record (fail-closed: no grant
// was exercised, the request looks un-attempted).

// beforeLifecycleCommit is the closure-2 test seam: when non-nil it
// runs INSIDE every lifecycle-bundle transaction after all writes
// and before commit. Production leaves it nil; same-package tests
// arm it to fail the bundle mid-transaction (a non-nil return rolls
// everything back — the rollback-atomicity proof) or to pause one
// worker deterministically inside its tx (race tests).
var beforeLifecycleCommit func() error

// Compile-time: the canonical adapter carries the lifecycle bundle.
var _ minirun.AtomicLifecycle = (*Store)(nil)

// TickControlStore is the Class B lifecycle implementation over the
// canonical adapter (same pool, same migrations as everything else).
// Load-only by design: all writes go through the bundle.
type TickControlStore struct {
	pool *pgxpool.Pool
}

// TickControls returns the tick-control store over this handle.
func (s *Store) TickControls() *TickControlStore {
	return &TickControlStore{pool: s.pool}
}

// Load implements minirun.TickControlStore.
func (st *TickControlStore) Load(ctx context.Context, k minirun.TickControlKey) (minirun.TickControl, error) {
	var zero minirun.TickControl
	if err := k.Validate(); err != nil {
		return zero, err
	}
	var out minirun.TickControl
	err := st.pool.QueryRow(ctx,
		`SELECT state, version, actor, reason FROM kernel_tick_controls
		 WHERE tenant = $1 AND namespace = $2 AND tick = $3`,
		k.Tenant, k.Namespace, k.Tick).Scan(&out.State, &out.Version, &out.Actor, &out.Reason)
	if err != nil {
		if err == pgx.ErrNoRows {
			return zero, minirun.ErrNoTickControl
		}
		return zero, err
	}
	return out, nil
}

// auditTx appends one audit event inside tx (DB time — one clock per
// tx). Validation mirrors AuditSink.Append exactly (the tx never
// persists what Append would refuse).
func auditTx(ctx context.Context, tx pgx.Tx, tenant, actor, action, outcome string, details map[string]string) error {
	if err := (audit.Event{
		Tenant: tenant, Actor: actor, Action: action, Outcome: outcome,
		Details: details, At: time.Now().UTC(),
	}).Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("audit: kernel: audit encode: %w", err)
	}
	_, err = tx.Exec(ctx, `
INSERT INTO kernel_audit_events
 (tenant, actor, action, outcome, details, at, object, correlation_id, provenance, digest)
VALUES ($1, $2, $3, $4, $5, now(), '', '', '', '')`,
		tenant, actor, action, outcome, raw)
	if err != nil {
		// "audit:" prefix parity with emitFull (Memory) — M4 Join
		// shapes match across backends ("boom" + "audit").
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}

// denyTx rolls back tx and persists the denial audit on a fresh
// statement (denial evidence survives its own rollback — Memory
// parity). An audit failure joins the denial (neither is lost).
func (s *Store) denyTx(ctx context.Context, tx pgx.Tx, tenant, actor, action string, details map[string]string, denyErr error) error {
	_ = tx.Rollback(ctx)
	if aerr := s.Sink().Append(ctx, audit.Event{
		Tenant: tenant, Actor: actor, Action: action, Outcome: "denied",
		Details: details, At: time.Now().UTC(),
	}); aerr != nil {
		return errors.Join(denyErr, aerr)
	}
	return denyErr
}

// commitTx runs the test seam before commit (nil in production).
func commitTx(ctx context.Context, tx pgx.Tx) error {
	if beforeLifecycleCommit != nil {
		if err := beforeLifecycleCommit(); err != nil {
			return err // deferred rollback wipes the tx
		}
	}
	return tx.Commit(ctx)
}

// k6lookupTx reads one K6 row inside tx (no lock — callers hold the
// lifecycle lock, which serializes all K6 writers for the key).
func k6lookupTx(ctx context.Context, tx pgx.Tx, k idempotency.Key) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	var out idempotency.Outcome
	err := tx.QueryRow(ctx, `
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

// k6claimTx claims one K6 key inside tx (first-writer-wins via the
// PK — concurrent first claims serialize in Postgres, exactly one
// holds). Mirrors IdempotencyStore.Claim exactly.
func k6claimTx(ctx context.Context, tx pgx.Tx, k idempotency.Key, ttl time.Duration) (bool, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	var out idempotency.Outcome
	err := tx.QueryRow(ctx, `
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
		out, err = k6lookupTx(ctx, tx, k)
		if err != nil {
			return false, zero, err
		}
		return false, out, nil
	}
	return true, out, nil
}

// k6adoptTx adopts one expired undecided K6 row inside tx (single
// conditional statement — concurrent adopters serialize, exactly one
// wins). Mirrors IdempotencyStore.Adopt exactly, including the
// reconcile shapes.
func k6adoptTx(ctx context.Context, tx pgx.Tx, k idempotency.Key, ttl time.Duration) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	var out idempotency.Outcome
	err := tx.QueryRow(ctx, `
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
		return k6reconcileAdoptMissTx(ctx, tx, k)
	}
	return out, nil
}

// k6reconcileAdoptMissTx classifies a no-row in-tx adoption (same
// shapes as the pool-level reconcile).
func k6reconcileAdoptMissTx(ctx context.Context, tx pgx.Tx, k idempotency.Key) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	out, err := k6lookupTx(ctx, tx, k)
	if err != nil {
		return zero, err
	}
	if out.Completed || out.Failed {
		return out, idempotency.ErrAlreadyDecided
	}
	return zero, idempotency.ErrLeaseHeld
}

// loadControlTx locks and reads one tick-control row inside tx
// (found=false when absent — SELECT FOR UPDATE on a missing row
// locks nothing, so absent-row callers insert-then-re-read).
func loadControlTx(ctx context.Context, tx pgx.Tx, ck minirun.TickControlKey) (minirun.TickControl, bool, error) {
	var ctl minirun.TickControl
	err := tx.QueryRow(ctx, `
SELECT state, version, actor, reason FROM kernel_tick_controls
WHERE tenant = $1 AND namespace = $2 AND tick = $3 FOR UPDATE`,
		ck.Tenant, ck.Namespace, ck.Tick).Scan(&ctl.State, &ctl.Version, &ctl.Actor, &ctl.Reason)
	if err != nil {
		if err == pgx.ErrNoRows {
			return minirun.TickControl{}, false, nil
		}
		return minirun.TickControl{}, false, err
	}
	return ctl, true, nil
}

// insertControlTx inserts one tick-control row (version 1),
// doing nothing on PK conflict (a concurrent creator won — the
// caller re-reads and follows the winner's state). Returns the
// post-call row plus whether this call won the insert (losers must
// follow the winner's state — auditing a pre-emptive cancel over a
// lost insert would evidence a request that never landed).
func insertControlTx(ctx context.Context, tx pgx.Tx, ck minirun.TickControlKey, state, actor, reason string) (minirun.TickControl, bool, error) {
	var won bool
	err := tx.QueryRow(ctx, `
INSERT INTO kernel_tick_controls AS c (tenant, namespace, tick, state, version, actor, reason)
VALUES ($1, $2, $3, $4, 1, $5, $6)
ON CONFLICT (tenant, namespace, tick) DO NOTHING
RETURNING true`,
		ck.Tenant, ck.Namespace, ck.Tick, state, actor, reason).Scan(&won)
	if err != nil && err != pgx.ErrNoRows {
		return minirun.TickControl{}, false, err
	}
	ctl, found, err := loadControlTx(ctx, tx, ck)
	if err != nil {
		return minirun.TickControl{}, false, err
	}
	if !found {
		// Unproducible: our insert landed or a committed winner's
		// row exists (rows are never deleted) — fail loud.
		return minirun.TickControl{}, false, minirun.ErrLifecycleSkew
	}
	return ctl, won, nil
}

// setControlTx moves one locked control row to a new state (version
// bumped, provenance recorded). Callers hold the row lock, so the
// conditional write always hits — zero rows is skew, failed loud.
func setControlTx(ctx context.Context, tx pgx.Tx, ck minirun.TickControlKey, expVersion int64, to, actor, reason string) error {
	tag, err := tx.Exec(ctx, `
UPDATE kernel_tick_controls
SET state = $4, actor = $5, reason = $6, version = version + 1, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND tick = $3 AND version = $7`,
		ck.Tenant, ck.Namespace, ck.Tick, to, actor, reason, expVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return minirun.ErrLifecycleSkew
	}
	return nil
}

// RequestTickCancel implements minirun.AtomicLifecycle: grant check
// (policy locks its rows first, inside this tx) + lifecycle
// transition as one transaction. Denials roll back and audit
// post-tx; infra failures roll back raw.
func (s *Store) RequestTickCancel(ctx context.Context, pol authz.TxPolicy, req minirun.TickCancelRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if pol == nil {
		return fmt.Errorf("kernel: denied (no policy)")
	}
	key := idempotency.Key{Tenant: req.Tenant, Namespace: req.Namespace, Key: req.Tick}
	ck := minirun.TickControlKey{Tenant: req.Tenant, Namespace: req.Namespace, Tick: req.Tick}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// 1. Grant first (fixed order — the policy MUST evaluate using
	// this tx, typically SELECT .. FOR UPDATE on its grant rows).
	if err := authz.CheckTx(ctx, pol, tx, minirun.TickCancelPermission(req.Actor, req.Tenant, req.Namespace, req.Tick)); err != nil {
		if !errors.Is(err, authz.ErrDenied) {
			return err // infra/malformed: raw, never mislabeled
		}
		return s.denyTx(ctx, tx, req.Tenant, req.Actor, "tick.cancel_denied",
			map[string]string{"tick": req.Tick, "error": err.Error()}, err)
	}
	// 2. Lifecycle second: lock the control row.
	ctl, found, err := loadControlTx(ctx, tx, ck)
	if err != nil {
		return err
	}
	if !found {
		// No control row: inspect K6 to distinguish never-started
		// from legacy skew (same rule as Memory).
		out, lerr := k6lookupTx(ctx, tx, key)
		switch {
		case lerr == nil && (out.Completed || out.Failed):
			return nil // decided legacy: replay terminal, zero writes
		case lerr == nil:
			// Live legacy claim: adopt into tracking (a lost
			// insert race re-reads the winner and follows it —
			// e.g. a concurrent pre-emptive cancel's terminal
			// row replays below instead of forking).
			ctl, _, err = insertControlTx(ctx, tx, ck, minirun.TickControlRunning, "", "")
			if err != nil {
				return err
			}
		case errors.Is(lerr, idempotency.ErrNoClaim):
			// Never started: pre-emptive cancel, zero K6 state.
			// Insert FIRST, audit only on winning: a lost race
			// follows the winner (terminal replays silently —
			// Memory parity; a running winner takes the request
			// path below so the cancel is never lost).
			winner, won, err := insertControlTx(ctx, tx, ck, minirun.TickControlCanceled, req.Actor, req.Reason)
			if err != nil {
				return err
			}
			if !won {
				ctl = winner
				break
			}
			if err := auditTx(ctx, tx, req.Tenant, req.Actor, "tick.canceled",
				"ok", map[string]string{"tick": req.Tick, "reason": req.Reason, "preemptive": "true"}); err != nil {
				return err
			}
			return commitTx(ctx, tx)
		default:
			return lerr
		}
	}
	switch ctl.State {
	case minirun.TickControlCanceled, minirun.TickControlCompleted, minirun.TickControlFailed:
		return nil // idempotent replay, zero writes
	case minirun.TickControlCancelRequested:
		return nil // already requested; settle separately
	}
	// Running: audit, then the version-conditional transition (the
	// row lock makes the condition bulletproof — losers block, then
	// observe).
	if err := auditTx(ctx, tx, req.Tenant, req.Actor, "tick.cancel_requested",
		"ok", map[string]string{"tick": req.Tick, "reason": req.Reason}); err != nil {
		return err
	}
	if err := setControlTx(ctx, tx, ck, ctl.Version, minirun.TickControlCancelRequested, req.Actor, req.Reason); err != nil {
		return err
	}
	return commitTx(ctx, tx)
}

// SettleTickCancel implements minirun.AtomicLifecycle: converge a
// recorded request (control lock held across the K6 close —
// completion cannot interleave between the request check and the
// close). No policy (janitorial convergence, never initiation).
func (s *Store) SettleTickCancel(ctx context.Context, req minirun.TickCancelRequest) error {
	if req.Tenant == "" || req.Namespace == "" || req.Tick == "" || req.Actor == "" {
		return fmt.Errorf("kernel: tick settle identity/actor required")
	}
	key := idempotency.Key{Tenant: req.Tenant, Namespace: req.Namespace, Key: req.Tick}
	ck := minirun.TickControlKey{Tenant: req.Tenant, Namespace: req.Namespace, Tick: req.Tick}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ctl, found, err := loadControlTx(ctx, tx, ck)
	if err != nil {
		return err
	}
	if !found || ctl.State != minirun.TickControlCancelRequested {
		if found && ctl.State == minirun.TickControlCanceled {
			return nil // idempotent convergence
		}
		return minirun.ErrCancelNotRequested
	}
	// Close undecided K6 first (audit names the closure), then
	// transition. The control lock serializes all completers, so an
	// unconditional-on-undecided close is exact here.
	out, lerr := k6lookupTx(ctx, tx, key)
	closeK6 := lerr == nil && !out.Completed && !out.Failed
	if lerr != nil && !errors.Is(lerr, idempotency.ErrNoClaim) {
		return lerr
	}
	if err := auditTx(ctx, tx, req.Tenant, req.Actor, "tick.canceled",
		"ok", map[string]string{"tick": req.Tick, "reason": ctl.Reason, "requested_by": ctl.Actor}); err != nil {
		return err
	}
	if closeK6 {
		cancelText := (&minirun.TickCanceledError{Tick: req.Tick, Actor: ctl.Actor, Reason: ctl.Reason}).Error()
		tag, err := tx.Exec(ctx, `
UPDATE kernel_idempotency
SET failed = true, err_text = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
			key.Tenant, key.Namespace, key.Key, cancelText)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			// Unproducible under the control lock (all K6
			// writers for the key serialize behind it) — loud.
			return minirun.ErrLifecycleSkew
		}
	}
	if err := setControlTx(ctx, tx, ck, ctl.Version, minirun.TickControlCanceled, ctl.Actor, ctl.Reason); err != nil {
		return err
	}
	return commitTx(ctx, tx)
}

// loadCursorTx locks and reads one batch cursor inside tx
// (found=false when absent).
func loadCursorTx(ctx context.Context, tx pgx.Tx, ck minirun.CursorKey) (minirun.Cursor, bool, error) {
	var cur minirun.Cursor
	err := tx.QueryRow(ctx, `
SELECT "offset", status, report, version, items_digest FROM kernel_cursors
WHERE tenant = $1 AND namespace = $2 AND batch = $3 FOR UPDATE`,
		ck.Tenant, ck.Namespace, ck.Batch).Scan(&cur.Offset, &cur.Status, &cur.Report, &cur.Version, &cur.ItemsDigest)
	if err != nil {
		if err == pgx.ErrNoRows {
			return minirun.Cursor{}, false, nil
		}
		return minirun.Cursor{}, false, err
	}
	return cur, true, nil
}

// insertCursorTx inserts one cursor row, doing nothing on PK
// conflict. Returns the post-call row plus whether this call won
// (same lost-race discipline as insertControlTx).
func insertCursorTx(ctx context.Context, tx pgx.Tx, ck minirun.CursorKey, c minirun.Cursor) (minirun.Cursor, bool, error) {
	var won bool
	err := tx.QueryRow(ctx, `
INSERT INTO kernel_cursors AS c (tenant, namespace, batch, "offset", status, report, version, items_digest)
VALUES ($1, $2, $3, $4, $5, $6, 1, $7)
ON CONFLICT (tenant, namespace, batch) DO NOTHING
RETURNING true`,
		ck.Tenant, ck.Namespace, ck.Batch, c.Offset, c.Status, c.Report, c.ItemsDigest).Scan(&won)
	if err != nil && err != pgx.ErrNoRows {
		return minirun.Cursor{}, false, err
	}
	cur, found, err := loadCursorTx(ctx, tx, ck)
	if err != nil {
		return minirun.Cursor{}, false, err
	}
	if !found {
		return minirun.Cursor{}, false, minirun.ErrLifecycleSkew
	}
	return cur, won, nil
}

// setCursorTx conditionally writes one locked cursor row (full-row
// replace with version bump). Callers hold the row lock; zero rows
// is skew, failed loud.
func setCursorTx(ctx context.Context, tx pgx.Tx, ck minirun.CursorKey, expVersion int64, c minirun.Cursor) error {
	tag, err := tx.Exec(ctx, `
UPDATE kernel_cursors
SET "offset" = $4, status = $5, report = $6, items_digest = $7,
    version = version + 1, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND batch = $3 AND version = $8`,
		ck.Tenant, ck.Namespace, ck.Batch, c.Offset, c.Status, c.Report, c.ItemsDigest, expVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return minirun.ErrLifecycleSkew
	}
	return nil
}

// CancelBatch implements minirun.AtomicLifecycle: grant check +
// cursor transition as one transaction (item K6 rows deliberately
// untouched — unaddressable without item IDs; they go inert by
// gate). Denials roll back and audit post-tx.
func (s *Store) CancelBatch(ctx context.Context, pol authz.TxPolicy, req minirun.BatchCancelRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if pol == nil {
		return fmt.Errorf("kernel: denied (no policy)")
	}
	ck := minirun.CursorKey{Tenant: req.Tenant, Namespace: req.Namespace, Batch: req.Batch}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := authz.CheckTx(ctx, pol, tx, minirun.BatchCancelPermission(req.Actor, req.Tenant, req.Namespace, req.Batch)); err != nil {
		if !errors.Is(err, authz.ErrDenied) {
			return err
		}
		return s.denyTx(ctx, tx, req.Tenant, req.Actor, "batch.cancel_denied",
			map[string]string{"batch": req.Batch, "error": err.Error()}, err)
	}
	cur, found, err := loadCursorTx(ctx, tx, ck)
	if err != nil {
		return err
	}
	if !found {
		// No cursor row: pre-emptive cancel. Zero K6 reads AND zero
		// K6 writes (item keys are unknowable without a cursor;
		// in-flight first items quiesce via lifecycle gates).
		// Insert first, audit only on winning (same lost-race
		// discipline as the tick path).
		winner, won, err := insertCursorTx(ctx, tx, ck, minirun.Cursor{Status: minirun.CursorCanceled, Report: []byte("{}")})
		if err != nil {
			return err
		}
		if !won {
			cur = winner
		} else {
			if err := auditTx(ctx, tx, req.Tenant, req.Actor, "batch.canceled",
				"ok", map[string]string{"batch": req.Batch, "reason": req.Reason, "preemptive": "true"}); err != nil {
				return err
			}
			return commitTx(ctx, tx)
		}
	}
	switch cur.Status {
	case minirun.CursorCanceled, minirun.CursorCompleted:
		return nil // idempotent replay, zero writes
	case minirun.CursorCancelRequested:
		return nil // already requested; settle separately
	case minirun.CursorAborted:
		// Quiescent-direct close (same rule as Memory): aborted is
		// written only by exiting paths; a racing live holder
		// stands down via lifecycle gates regardless.
		if err := auditTx(ctx, tx, req.Tenant, req.Actor, "batch.canceled",
			"ok", map[string]string{"batch": req.Batch, "reason": req.Reason, "direct": "true"}); err != nil {
			return err
		}
		cur.Status = minirun.CursorCanceled
		if err := setCursorTx(ctx, tx, ck, cur.Version, cur); err != nil {
			return err
		}
		return commitTx(ctx, tx)
	default:
		// Running: record the request. Settle is separate.
		if err := auditTx(ctx, tx, req.Tenant, req.Actor, "batch.cancel_requested",
			"ok", map[string]string{"batch": req.Batch, "reason": req.Reason}); err != nil {
			return err
		}
		cur.Status = minirun.CursorCancelRequested
		if err := setCursorTx(ctx, tx, ck, cur.Version, cur); err != nil {
			return err
		}
		return commitTx(ctx, tx)
	}
}

// SettleBatchCancel implements minirun.AtomicLifecycle: complete a
// recorded request. No policy (janitorial convergence). Item K6 rows
// stay untouched (inert-by-gate, pinned by conformance).
func (s *Store) SettleBatchCancel(ctx context.Context, req minirun.BatchCancelRequest) error {
	if req.Tenant == "" || req.Namespace == "" || req.Batch == "" || req.Actor == "" {
		return fmt.Errorf("kernel: batch settle identity/actor required")
	}
	ck := minirun.CursorKey{Tenant: req.Tenant, Namespace: req.Namespace, Batch: req.Batch}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, found, err := loadCursorTx(ctx, tx, ck)
	if err != nil {
		return err
	}
	if !found {
		return minirun.ErrCancelNotRequested
	}
	if cur.Status == minirun.CursorCanceled {
		return nil // idempotent convergence
	}
	if cur.Status != minirun.CursorCancelRequested {
		return minirun.ErrCancelNotRequested
	}
	if err := auditTx(ctx, tx, req.Tenant, req.Actor, "batch.canceled",
		"ok", map[string]string{"batch": req.Batch, "reason": req.Reason}); err != nil {
		return err
	}
	cur.Status = minirun.CursorCanceled
	if err := setCursorTx(ctx, tx, ck, cur.Version, cur); err != nil {
		return err
	}
	return commitTx(ctx, tx)
}

// ClaimTickGated implements minirun.AtomicLifecycle: first-claim
// gated on tick lifecycle in one transaction (control lock held
// across the K6 claim — cancel cannot slip between check and
// claim). Absent control + absent K6 creates running and claims;
// terminal control refuses with zero K6 writes.
func (s *Store) ClaimTickGated(ctx context.Context, key idempotency.Key, ctl minirun.TickControlKey, ttl time.Duration) (bool, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := key.Validate(); err != nil {
		return false, zero, err
	}
	if err := ctl.Validate(); err != nil {
		return false, zero, err
	}
	if ttl <= 0 {
		return false, zero, fmt.Errorf("kernel: tick claim ttl must be positive")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, found, err := loadControlTx(ctx, tx, ctl)
	if err != nil {
		return false, zero, err
	}
	if !found {
		out, lerr := k6lookupTx(ctx, tx, key)
		switch {
		case lerr == nil && (out.Completed || out.Failed):
			return false, out, nil // decided legacy: replay, zero writes
		case lerr == nil:
			cur, _, err = insertControlTx(ctx, tx, ctl, minirun.TickControlRunning, "", "")
			if err != nil {
				return false, zero, err
			}
		case errors.Is(lerr, idempotency.ErrNoClaim):
			cur, _, err = insertControlTx(ctx, tx, ctl, minirun.TickControlRunning, "", "")
			if err != nil {
				return false, zero, err
			}
		default:
			return false, zero, lerr
		}
		// A lost insert race follows the winner below (e.g. a
		// concurrent pre-emptive cancel's terminal row refuses —
		// Memory parity via re-read-and-follow).
	}
	switch cur.State {
	case minirun.TickControlCancelRequested, minirun.TickControlCanceled:
		return false, zero, &minirun.TickCanceledError{Tick: ctl.Tick, Actor: cur.Actor, Reason: cur.Reason}
	case minirun.TickControlCompleted, minirun.TickControlFailed:
		out, lerr := k6lookupTx(ctx, tx, key)
		if lerr != nil || (!out.Completed && !out.Failed) {
			return false, zero, minirun.ErrLifecycleSkew
		}
		return false, out, nil
	default:
		held, out, err := k6claimTx(ctx, tx, key, ttl)
		if err != nil {
			return false, zero, err
		}
		if err := commitTx(ctx, tx); err != nil {
			return false, zero, err
		}
		return held, out, nil
	}
}

// AdoptTickGated implements minirun.AtomicLifecycle: adopt gated on
// lifecycle (cancel states refuse before any K6 touch; completed/
// failed replay via K6 truth with Adopt's already-decided shape).
func (s *Store) AdoptTickGated(ctx context.Context, key idempotency.Key, ctl minirun.TickControlKey, ttl time.Duration) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := key.Validate(); err != nil {
		return zero, err
	}
	if err := ctl.Validate(); err != nil {
		return zero, err
	}
	if ttl <= 0 {
		return zero, fmt.Errorf("kernel: tick adopt ttl must be positive")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, found, err := loadControlTx(ctx, tx, ctl)
	if err != nil {
		return zero, err
	}
	if !found {
		out, lerr := k6lookupTx(ctx, tx, key)
		switch {
		case lerr == nil && (out.Completed || out.Failed):
			return out, idempotency.ErrAlreadyDecided
		case lerr == nil:
			cur, _, err = insertControlTx(ctx, tx, ctl, minirun.TickControlRunning, "", "")
			if err != nil {
				return zero, err
			}
		case errors.Is(lerr, idempotency.ErrNoClaim):
			return zero, idempotency.ErrNoClaim
		default:
			return zero, lerr
		}
	}
	switch cur.State {
	case minirun.TickControlCancelRequested, minirun.TickControlCanceled:
		return zero, &minirun.TickCanceledError{Tick: ctl.Tick, Actor: cur.Actor, Reason: cur.Reason}
	case minirun.TickControlCompleted, minirun.TickControlFailed:
		out, lerr := k6lookupTx(ctx, tx, key)
		if lerr != nil || (!out.Completed && !out.Failed) {
			return zero, minirun.ErrLifecycleSkew
		}
		return out, idempotency.ErrAlreadyDecided
	default:
		out, err := k6adoptTx(ctx, tx, key, ttl)
		if err != nil {
			return zero, err
		}
		if err := commitTx(ctx, tx); err != nil {
			return zero, err
		}
		return out, nil
	}
}

// ClaimItemGated implements minirun.AtomicLifecycle: item claim
// gated on its cursor. Absent cursor proceeds ungated WITHOUT
// creating it (first-item fast path — Memory parity: the cursor is
// created by first record; a racing pre-emptive cancel wins
// cleanly, our K6 claim goes inert-by-gate and our first record
// refuses terminal). This is the ratified Decision 10(h) equivalent
// for items: absent rows cannot be locked on either backend, so
// both backends converge via the record gate (not via cursor
// creation — creating running rows here would fork version chains
// against the runner's local version tracking).
func (s *Store) ClaimItemGated(ctx context.Context, ck minirun.CursorKey, item idempotency.Key, ttl time.Duration) (bool, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := ck.Validate(); err != nil {
		return false, zero, err
	}
	if err := item.Validate(); err != nil {
		return false, zero, err
	}
	if ttl <= 0 {
		return false, zero, fmt.Errorf("kernel: item claim ttl must be positive")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, found, err := loadCursorTx(ctx, tx, ck)
	if err != nil {
		return false, zero, err
	}
	if !found {
		held, out, err := k6claimTx(ctx, tx, item, ttl)
		if err != nil {
			return false, zero, err
		}
		if err := commitTx(ctx, tx); err != nil {
			return false, zero, err
		}
		return held, out, nil
	}
	switch cur.Status {
	case minirun.CursorCancelRequested, minirun.CursorCanceled:
		return false, zero, &minirun.BatchCanceledError{Batch: ck.Batch}
	case minirun.CursorCompleted:
		out, lerr := k6lookupTx(ctx, tx, item)
		if lerr != nil || (!out.Completed && !out.Failed) {
			return false, zero, minirun.ErrLifecycleSkew
		}
		return false, out, nil
	default:
		held, out, err := k6claimTx(ctx, tx, item, ttl)
		if err != nil {
			return false, zero, err
		}
		if err := commitTx(ctx, tx); err != nil {
			return false, zero, err
		}
		return held, out, nil
	}
}

// AdoptItemGated implements minirun.AtomicLifecycle: item adopt
// gated on its cursor (same refusal rule as ClaimItemGated; Adopt
// error shapes preserved).
func (s *Store) AdoptItemGated(ctx context.Context, ck minirun.CursorKey, item idempotency.Key, ttl time.Duration) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := ck.Validate(); err != nil {
		return zero, err
	}
	if err := item.Validate(); err != nil {
		return zero, err
	}
	if ttl <= 0 {
		return zero, fmt.Errorf("kernel: item adopt ttl must be positive")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, found, err := loadCursorTx(ctx, tx, ck)
	if err != nil {
		return zero, err
	}
	if !found {
		out, err := k6adoptTx(ctx, tx, item, ttl)
		if err != nil {
			return zero, err
		}
		if err := commitTx(ctx, tx); err != nil {
			return zero, err
		}
		return out, nil
	}
	switch cur.Status {
	case minirun.CursorCancelRequested, minirun.CursorCanceled:
		return zero, &minirun.BatchCanceledError{Batch: ck.Batch}
	case minirun.CursorCompleted:
		out, lerr := k6lookupTx(ctx, tx, item)
		if lerr != nil {
			if errors.Is(lerr, idempotency.ErrNoClaim) {
				return zero, minirun.ErrLifecycleSkew
			}
			return zero, lerr
		}
		if !out.Completed && !out.Failed {
			return zero, minirun.ErrLifecycleSkew
		}
		return out, idempotency.ErrAlreadyDecided
	default:
		out, err := k6adoptTx(ctx, tx, item, ttl)
		if err != nil {
			return zero, err
		}
		if err := commitTx(ctx, tx); err != nil {
			return zero, err
		}
		return out, nil
	}
}

// RecordTickOutcome implements minirun.AtomicLifecycle:
// lifecycle-terminal + K6 decision + terminal audit as one bundle.
// Refuses (zero writes) unless the lifecycle is running: canceled/
// requested returns the recorded cancellation, completed/failed
// returns ErrFenced (lost race — same vocabulary K6 races use).
func (s *Store) RecordTickOutcome(ctx context.Context, rec minirun.TickOutcomeRecord) error {
	if err := rec.Key.Validate(); err != nil {
		return err
	}
	if err := rec.Ctl.Validate(); err != nil {
		return err
	}
	if rec.Tenant == "" || rec.Actor == "" {
		return fmt.Errorf("kernel: tick outcome tenant/actor required")
	}
	var action, state string
	switch rec.Outcome {
	case minirun.TickOutcomeCompleted:
		action, state = "tick.completed", minirun.TickControlCompleted
	case minirun.TickOutcomeTimeout:
		action, state = "tick.timeout", minirun.TickControlFailed
	case minirun.TickOutcomeFailed:
		action, state = "tick.failed", minirun.TickControlFailed
	default:
		return fmt.Errorf("kernel: tick outcome kind invalid")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ctl, found, err := loadControlTx(ctx, tx, rec.Ctl)
	if err != nil {
		return err
	}
	if !found {
		// No control row at record time means nobody gated this
		// run's claim (all claims go through the bundle): fail
		// closed, never record blind.
		return minirun.ErrLifecycleSkew
	}
	switch ctl.State {
	case minirun.TickControlCancelRequested, minirun.TickControlCanceled:
		return &minirun.TickCanceledError{Tick: rec.Ctl.Tick, Actor: ctl.Actor, Reason: ctl.Reason}
	case minirun.TickControlCompleted, minirun.TickControlFailed:
		return idempotency.ErrFenced
	}
	details := map[string]string{"tick": rec.Ctl.Tick}
	if rec.Outcome != minirun.TickOutcomeCompleted {
		details["error"] = rec.ErrText
	}
	if err := auditTx(ctx, tx, rec.Tenant, rec.Actor, action, "ok", details); err != nil {
		return err
	}
	if err := setControlTx(ctx, tx, rec.Ctl, ctl.Version, state, rec.Actor, ""); err != nil {
		return err
	}
	// K6 decision last (control lock held throughout — no cancel,
	// settle, or competing record can interleave). Zero rows is
	// skew: bundles always pair control-terminal with a K6 write.
	var tag pgconn.CommandTag
	if rec.Outcome == minirun.TickOutcomeCompleted {
		tag, err = tx.Exec(ctx, `
UPDATE kernel_idempotency
SET completed = true, result = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
			rec.Key.Tenant, rec.Key.Namespace, rec.Key.Key, rec.Result)
	} else {
		tag, err = tx.Exec(ctx, `
UPDATE kernel_idempotency
SET failed = true, err_text = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
			rec.Key.Tenant, rec.Key.Namespace, rec.Key.Key, rec.ErrText)
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return minirun.ErrLifecycleSkew
	}
	return commitTx(ctx, tx)
}

// RecordItemStep implements minirun.AtomicLifecycle: K6 decision +
// cursor advance as one bundle (cancel landing between the two is
// impossible — rollback-atomic, so PG never produces decided-ahead
// for new writes; legacy tolerance stays via the decided-skip
// path). Refuses (zero writes) unless the cursor is running at the
// expected version.
func (s *Store) RecordItemStep(ctx context.Context, rec minirun.ItemStepRecord) error {
	if err := rec.Cursor.Validate(); err != nil {
		return err
	}
	if err := rec.Item.Validate(); err != nil {
		return err
	}
	if rec.Tenant == "" || rec.Actor == "" {
		return fmt.Errorf("kernel: item step tenant/actor required")
	}
	if err := rec.New.Validate(); err != nil {
		return err
	}
	if rec.New.Status == minirun.CursorCancelRequested || rec.New.Status == minirun.CursorCanceled {
		return fmt.Errorf("kernel: item step cannot write cancel states (use the cancel bundle)")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, found, err := loadCursorTx(ctx, tx, rec.Cursor)
	if err != nil {
		return err
	}
	if !found {
		// Absent cursor: only the first save (version 0) may
		// create it (same rule as Memory).
		if rec.ExpVersion != 0 {
			return minirun.ErrLifecycleSkew
		}
		if err := decideItemTx(ctx, tx, rec); err != nil {
			return err
		}
		if _, won, err := insertCursorTx(ctx, tx, rec.Cursor, rec.New); err != nil {
			return err
		} else if !won {
			// A concurrent creator won between our miss and our
			// insert: lost race (redrive observes their row).
			return minirun.ErrStaleCursor
		}
		return commitTx(ctx, tx)
	}
	switch cur.Status {
	case minirun.CursorCancelRequested, minirun.CursorCanceled:
		return &minirun.BatchCanceledError{Batch: rec.Cursor.Batch}
	case minirun.CursorCompleted:
		return minirun.ErrTerminalCursor
	}
	if cur.Version != rec.ExpVersion {
		return minirun.ErrStaleCursor
	}
	if err := decideItemTx(ctx, tx, rec); err != nil {
		return err
	}
	if err := setCursorTx(ctx, tx, rec.Cursor, cur.Version, rec.New); err != nil {
		return err
	}
	return commitTx(ctx, tx)
}

// decideItemTx decides one item's K6 row inside tx (K6-first order —
// the cursor write follows in the same tx, so a crash rolls both
// back). Zero-row decisions classify precisely: an absent K6 row is
// skew (recording an unclaimed item — caller bug, loud); a decided
// row with a present cursor is a lost race (stale — redrive); a
// decided row with no cursor is skew (decided-ahead without a
// cursor is unreachable via runners — legacy rows skip via the
// decided path, never reaching Record).
func decideItemTx(ctx context.Context, tx pgx.Tx, rec minirun.ItemStepRecord) error {
	var tag pgconn.CommandTag
	var err error
	if rec.Failed {
		tag, err = tx.Exec(ctx, `
UPDATE kernel_idempotency
SET failed = true, err_text = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
			rec.Item.Tenant, rec.Item.Namespace, rec.Item.Key, rec.ErrText)
	} else {
		tag, err = tx.Exec(ctx, `
UPDATE kernel_idempotency
SET completed = true, result = $4, updated_at = now()
WHERE tenant = $1 AND namespace = $2 AND key = $3
  AND NOT completed AND NOT failed`,
			rec.Item.Tenant, rec.Item.Namespace, rec.Item.Key, []byte("{}"))
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	out, lerr := k6lookupTx(ctx, tx, rec.Item)
	if lerr != nil {
		if errors.Is(lerr, idempotency.ErrNoClaim) {
			return minirun.ErrLifecycleSkew
		}
		return lerr
	}
	if !out.Completed && !out.Failed {
		// Undecided yet un-writable under our cursor lock — a
		// concurrent K6 writer outside the lifecycle discipline
		// (raw store use racing a bundle): loud, never guessed.
		return minirun.ErrLifecycleSkew
	}
	_, found, err := loadCursorTx(ctx, tx, rec.Cursor)
	if err != nil {
		return err
	}
	if found {
		return minirun.ErrStaleCursor
	}
	return minirun.ErrLifecycleSkew
}
