package execb

// Step protocol (ADR-0018 SG-1): K6-claim fencing + business-tx-
// embedded markers. Per step, in order:
//  1. Derive StepID (ids.StepID over tenant/op/key/site).
//  2. K6 Claim(StepKey): held → proceed; decided → marker-read
//     path; live-lease → Held (timed redelivery); expired →
//     Adopt → proceed (lost race → Held).
//  3. Marker read: present → return recorded (NEVER re-execute).
//  4. Execute with lease renewal: business work + marker INSERT
//     in ONE tx (Load: read+insert; Tx: fn writes+insert).
//  5. K6 Complete (terminal flag; marker is the truth — Complete
//     failure degrades to adopt-churn, never incorrectness).
// Renewal loss aborts the business tx (fencing beats progress).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/ids"
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// StepKeyNamespace is the K6 namespace for step claims (constant —
// the StepID hex already binds tenant/op/key/site).
const StepKeyNamespace = "v3step"

// StepKey derives the K6 claim key for one step. recordID must be
// present for Batch items and nil otherwise (ids record
// discipline — per-item SG-1 markers share this ONE protocol).
func StepKey(tenant, op, logicalKey, site string, recordID *string) (idempotency.Key, string) {
	stepID := ids.StepID(tenant, op, logicalKey, site, recordID)
	return idempotency.Key{Tenant: tenant, Namespace: StepKeyNamespace, Key: stepID}, stepID
}

// StepOutcome is the claim protocol's verdict for one step.
type StepOutcome int

const (
	// StepExecute means this worker owns the step (held or adopted).
	StepExecute StepOutcome = iota
	// StepRecorded means a marker row already exists (return it).
	StepRecorded
	// StepHeld means another live lease owns it (timed redelivery).
	StepHeld
)

// StepClaim is the fencing prologue's verdict. Generation is valid
// iff Outcome == StepExecute (the caller renews it during work).
type StepClaim struct {
	Outcome    StepOutcome
	Recorded   []byte // valid iff Outcome == StepRecorded
	Key        idempotency.Key
	Generation int64
}

// ClaimStep runs the fencing prologue: MARKER FIRST, then K6.
// Committed truth short-circuits fencing entirely (a recorded
// marker returns regardless of lease state — the business outcome
// is durable, so who holds the lease is irrelevant). Unrecorded
// steps fence via claim/adopt/decided lookup. Infra failures
// return (nil, err) — NEVER mapped to StepHeld (a store outage is
// not a live lease). On StepExecute the caller MUST run renewWhile
// during execution and Complete after the marker commits.
// Complete itself is best-effort everywhere (marker-first makes
// redelivery converge with or without it — wait/load/tx share
// this rule, M-02).
func ClaimStep(ctx context.Context, k6 idempotency.Store, pool *pgxpool.Pool, key idempotency.Key, stepID string, ttl time.Duration) (*StepClaim, error) {
	raw, found, err := readMarker(ctx, pool, stepID)
	if err != nil {
		return nil, err
	}
	if found {
		return &StepClaim{Outcome: StepRecorded, Recorded: raw, Key: key}, nil
	}
	held, out, err := k6.Claim(ctx, key, ttl)
	if err != nil {
		return nil, err
	}
	if held {
		return &StepClaim{Outcome: StepExecute, Key: key, Generation: out.Generation}, nil
	}
	if out.Completed || out.Failed {
		// Decided without a marker at first read — but the
		// marker may have committed between our read and
		// this check (benign race, M-02). Re-read: found ⇒
		// converge (self-heal, no alarm); still absent ⇒
		// genuinely impossible by construction (Complete runs
		// strictly after the marker commit; no delete path) —
		// fail LOUD, never re-execute into contradiction.
		if raw, found, rerr := readMarker(ctx, pool, stepID); rerr == nil && found {
			return &StepClaim{Outcome: StepRecorded, Recorded: raw, Key: key}, nil
		} else if rerr != nil {
			return nil, rerr
		}
		return nil, fmt.Errorf("execb: step %s decided without a marker (store corruption?)", stepID)
	}
	// Live lease → hold for timed redelivery (never spin, never
	// bypass — leases pace redrives by kernel design).
	if time.Now().Before(out.LeaseUntil) {
		return &StepClaim{Outcome: StepHeld, Key: key}, nil
	}
	// Expired + undecided → adopt (single-winner). Lost race →
	// the winner's lease is live → hold. Decided meanwhile →
	// re-read-then-alarm (same M-02 rule as above).
	adopted, aerr := k6.Adopt(ctx, key, ttl)
	if aerr != nil {
		if errors.Is(aerr, idempotency.ErrLeaseHeld) {
			return &StepClaim{Outcome: StepHeld, Key: key}, nil
		}
		if errors.Is(aerr, idempotency.ErrAlreadyDecided) {
			if raw, found, rerr := readMarker(ctx, pool, stepID); rerr == nil && found {
				return &StepClaim{Outcome: StepRecorded, Recorded: raw, Key: key}, nil
			} else if rerr != nil {
				return nil, rerr
			}
			return nil, fmt.Errorf("execb: step %s decided without a marker (store corruption?)", stepID)
		}
		return nil, aerr
	}
	return &StepClaim{Outcome: StepExecute, Key: key, Generation: adopted.Generation}, nil
}

// markerOrExecute is the execution-skipping truth: marker present
// ⇒ recorded bytes (never re-execute); absent ⇒ execute. A K6-
// decided state WITHOUT a marker is impossible by construction
// (Complete runs strictly after the marker commit) — reported
// loudly, never papered over.
// readMarker fetches a recorded step result (found=false when absent).
func readMarker(ctx context.Context, pool *pgxpool.Pool, stepID string) ([]byte, bool, error) {
	var raw []byte
	err := pool.QueryRow(ctx, `SELECT result FROM miniapp_step_markers WHERE step_id = $1`, stepID).Scan(&raw)
	if err == nil {
		return raw, true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return nil, false, err
}

// readMarkerShape fetches a recorded result shape (nil when
// absent or pre-enforcement — grandfathered).
func readMarkerShape(ctx context.Context, pool *pgxpool.Pool, stepID string) (*string, error) {
	var shape *string
	err := pool.QueryRow(ctx, `SELECT shape FROM miniapp_step_markers WHERE step_id = $1`, stepID).Scan(&shape)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return shape, nil
}

// recordMarker inserts the step result, converging on a
// concurrent winner (M-02): 23505 means a peer committed
// first — our tx is dead (caller rolls back via defer, so
// only the winner's business effects exist) and we return
// the authoritative recorded bytes (first-wins, verified by
// same-stepID re-read). Returns (recorded, mine): mine=true
// ⇒ caller commits; mine=false ⇒ caller rolls back and
// returns recorded (after its own schema check). Any
// non-conflict error propagates (fail closed).
func recordMarker(ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx, stepID, tenant, op string, raw []byte, schemaID, shape string) ([]byte, bool, error) {
	_, err := tx.Exec(ctx, `INSERT INTO miniapp_step_markers
(step_id, tenant, operation, result, schema_id, shape) VALUES ($1, $2, $3, $4, $5, $6)`,
		stepID, tenant, op, raw, schemaID, nullString(shape))
	if err == nil {
		return nil, true, nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return nil, false, err
	}
	rec, found, rerr := readMarker(ctx, pool, stepID)
	if rerr != nil {
		return nil, false, rerr
	}
	if !found {
		// Conflict without a row: someone deleted (no delete
		// path exists) or rolled back a speculative insert —
		// fail LOUD, never invent bytes.
		return nil, false, fmt.Errorf("execb: step %s insert conflicted without a recorded marker", stepID)
	}
	return rec, false, nil
}

// nullString stores empty shapes as NULL (grandfathered).
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// resultShapeOf derives the recordable shape of a step result
// value (nil value ⟹ "" — unshaped, grandfathered on replay).
func resultShapeOf(out any) string {
	if out == nil {
		return ""
	}
	s, err := wireschema.OfValue(out)
	if err != nil {
		return ""
	}
	return s.Marshal()
}

// CompleteStep marks the K6 claim terminal after the marker commit.
// Convergence is STATE-based (Lookup shows Completed), not string-
// based: duplicate Complete has no exported sentinel, so on ANY
// Complete error we re-read — Completed ⇒ success (somebody's
// marker commit won; ours is identical by PK), else the error
// stands (redelivery converges on the marker — present ⇒ skip —
// so a Complete failure degrades to adopt-churn, never
// incorrectness).
func CompleteStep(ctx context.Context, k6 idempotency.Store, key idempotency.Key) error {
	if err := k6.Complete(ctx, key, []byte("{}")); err != nil {
		out, lerr := k6.Lookup(ctx, key)
		if lerr == nil && out.Completed {
			return nil
		}
		return err
	}
	return nil
}

// renewWhile renews the K6 lease every ttl/3 until stop is closed
// (same discipline as minirun's unexported renewer). On renewal
// loss (fenced/decided/unreachable) it cancels workCtx — the
// business tx MUST run under workCtx so a lost fence aborts the
// write (fencing beats progress, always). Returns a stop func +
// a channel closed with the loss error (nil = clean stop).
func renewWhile(ctx context.Context, k6 idempotency.Store, key idempotency.Key, gen int64, ttl time.Duration, workCtx context.Context, cancel context.CancelFunc) (stop func(), lost <-chan error) {
	lostCh := make(chan error, 1)
	stopCh := make(chan struct{})
	interval := ttl / 3
	if interval <= 0 {
		interval = time.Millisecond
	}
	go func() {
		defer close(lostCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				lostCh <- nil
				return
			case <-ctx.Done():
				lostCh <- ctx.Err()
				return
			case <-t.C:
				if err := k6.Renew(ctx, key, gen, ttl); err != nil {
					cancel() // abort the business tx FIRST
					lostCh <- err
					return
				}
			}
		}
	}()
	return func() { close(stopCh) }, lostCh
}
