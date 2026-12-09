package execb

// Wait-entry arming (AP1-D-03): expiry deadlines, approval
// shown-state bindings, and policy pins, written when a flow
// first parks on a signal — BEFORE the Park returns (park ⟹
// armed; a crash between leaves binding-without-park, which is
// benign and convergent: re-park re-arms idempotently; a
// delivery landing in the gap waits unconsumed for the park
// (RTD6 arrived-path), never strands).
//
// First-arms-wins (both the wait marker and the approval
// binding are park-immutable — ON CONFLICT DO NOTHING): re-parks
// under crash recovery must not extend expiries or move shown
// state. The ONLY writer that advances a binding after arming is
// reject-and-reshow (deliver.go D3 — a stale decision is never
// consumed, but the pin advances to current so the next UI read
// shows reviewable state; NoExpiry approvals never strand).
// Delivery revalidation guards staleness either way
// (binding-vs-current compare); the parked wait's own deadline is
// per-(flow, signal) since FIRST Wait entry (re-waits on one
// channel share it — conservative, fail-closed; D-04 may refine
// to per-wait pointer resolution).
//
// Blind-retry note: after a reshow, a client that retries the
// SAME decision bytes without reviewing would accept against the
// new pin. Values SHOULD echo the reviewed subject_revision and
// the authorizer SHOULD enforce the echo (it can read the binding
// row through its querier) — engine-supported pattern, proven in
// the D-03 battery.
//
// requested_by is the flow principal (intake initiated_by — the
// identity the flow acts for): a human initiator cannot approve
// their own request; system-started flows exclude no one (there
// is no human requester to exclude).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/PithomLabs/miniapp-studio/runtime/fx"
)

// waitMarkerContent is the wait marker body (wait markers live in
// the step-marker table under "waitsig:"+signal — the SAME id the
// delivery path reads (waitDeadline); Due empty ⟺ no expiry).
type waitMarkerContent struct {
	Due    string `json:"due,omitempty"`
	Auth   string `json:"auth,omitempty"`
	Binder string `json:"binder,omitempty"`
}

// waitSignalStepID is the wait-marker StepID for one (flow, signal).
func waitSignalStepID(tenant, op, key, signal string) string {
	return flowStepID(tenant, op, key, "waitsig:"+signal)
}

// signalLockKey is the advisory-serialization key shared by
// deliveries (deliverTx) and timeout decisions
// (waitTimeoutCheck) for one channel — identical construction
// on both paths (the "sig" prefix namespaces it away from
// per-identity keys).
func signalLockKey(tenant, key, signal string) string {
	return "sig\x1f" + tenant + "\x1f" + key + "\x1f" + signal
}

// timeoutFrame marks recorded wait timeouts (leading \x1f —
// unframeable by business payloads, which are always valid
// JSON through Deliver; disjoint from the pad frame).
const timeoutFrame = "\x1ftimeout:"

func timeoutRecord(due time.Time) []byte {
	return []byte(timeoutFrame + due.UTC().Format(time.RFC3339Nano))
}

func isTimeoutRecord(raw []byte) bool {
	return strings.HasPrefix(string(raw), timeoutFrame)
}

func parseTimeoutRecord(raw []byte) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, strings.TrimPrefix(string(raw), timeoutFrame))
}

// waitTimeoutCheck decides timeout-vs-park for one Execute-mode
// Wait (D-04): unarmed/unexpiring/future ⟹ park (false); past
// due ⟹ the signal lock + an unconsumed peek decide: present ⟹
// park (consume wins — the delivery was on time); absent ⟹
// timeout (true). The lock linearizes the decision against
// deliveries: post-decision arrivals either consume (we parked)
// or reject past-due (we timed out) — an accepted delivery is
// never lost to a timeout decided before it landed.
func (h *Host) waitTimeoutCheck(fc *flowStepCtx, signal string) (bool, time.Time, error) {
	sig, ok := h.lookupSignal(fc.op, signal)
	if !ok || sig.decl.NoExpiry {
		return false, time.Time{}, nil // unbound or unexpiring: no deadline
	}
	ctx := fc.ctx
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return false, time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return false, time.Time{}, err
	}
	now = now.UTC()
	raw, found, err := readMarkerTx(ctx, tx, waitSignalStepID(fc.tenant, fc.op, fc.key, signal))
	if err != nil || !found {
		return false, time.Time{}, err // unarmed (first park): no deadline yet
	}
	var m waitMarkerContent
	if err := json.Unmarshal(raw, &m); err != nil || m.Due == "" {
		return false, time.Time{}, nil
	}
	due, err := time.Parse(time.RFC3339Nano, m.Due)
	if err != nil {
		return false, time.Time{}, nil // unreadable due: park (delivery-side still enforces)
	}
	if now.Before(due) {
		return false, time.Time{}, nil
	}
	// Past due: lock + peek (consume wins ties).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`,
		signalLockKey(fc.tenant, fc.key, signal)); err != nil {
		return false, time.Time{}, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM durable_signals
WHERE tenant_id = $1 AND workflow_id = $2 AND channel = $3 AND NOT consumed`,
		fc.tenant, fc.key, signal).Scan(&n); err != nil {
		return false, time.Time{}, err
	}
	if n > 0 {
		return false, time.Time{}, nil
	}
	return true, due, nil
}

// waitPark arms wait-entry state for one Wait park (nil ⟹
// armed; the caller returns the Park to the cursor protocol).
// Plain signals (no expiry, no policy, no approval) arm nothing —
// there is no deadline to miss, no version to pin, no shown
// state to bind; the parked wait consumes on arrival.
func (h *Host) waitPark(fc *flowStepCtx, site, signal string) error {
	sig, ok := h.lookupSignal(fc.op, signal)
	if !ok {
		// Unbound channel: park WITHOUT arming. Parking is a
		// T1-level act (D-01 raw-injection proofs rely on it);
		// binding declares DELIVERY validation, and delivery to
		// an unbound signal rejects at DeliverSignal — an
		// unbound wait simply has no validated delivery path
		// (undeclared waits are refused statically by the
		// translator, so production flows never land here).
		return nil
	}
	decl := sig.decl
	if decl.NoExpiry && sig.authorize == nil && !decl.IsApproval {
		return nil // nothing to arm
	}
	stepID := waitSignalStepID(fc.tenant, fc.op, fc.key, signal)
	ctx := fc.ctx
	// Fast path: already armed (re-park — first-arms-wins).
	if _, found, err := readMarker(ctx, h.pool, stepID); err != nil {
		return err
	} else if found {
		return nil
	}
	// Arm under the step fence (same protocol as sleepPark —
	// concurrent first-parks converge by PK, never double-arm).
	key, _ := StepKey(fc.tenant, fc.op, fc.key, site, nil)
	claim, err := ClaimStep(ctx, h.k6, h.pool, key, stepID, fx.DefaultLeaseTTL)
	if err != nil {
		return err
	}
	switch claim.Outcome {
	case StepRecorded:
		return nil // lost the race — armed by the winner
	case StepHeld:
		return &fx.HeldError{Reason: "wait marker fence held; redrive", Evidence: stepID}
	}
	if err := h.armWaitTx(ctx, fc, sig, stepID); err != nil {
		return err
	}
	CompleteStep(ctx, h.k6, key)
	return nil
}

// armWaitTx writes the wait marker + approval binding in one tx
// (authoritative tx time; idempotent inserts — first-arms-wins
// survives any interleaving the fence let through).
func (h *Host) armWaitTx(ctx context.Context, fc *flowStepCtx, sig *boundSignal, stepID string) error {
	decl := sig.decl
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	now = now.UTC()
	m := waitMarkerContent{Auth: decl.AuthName, Binder: decl.BinderName}
	if !decl.NoExpiry {
		due := now.Add(decl.Expiry)
		m.Due = due.Format(time.RFC3339Nano)
	}
	raw, _ := json.Marshal(m)
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_step_markers
(step_id, tenant, operation, result, schema_id) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING`, stepID, fc.tenant, fc.op, raw, markerSchema); err != nil {
		return err
	}
	if !decl.NoExpiry {
		// Sweep index (same tx — visible iff the marker
		// committed; DO NOTHING keeps the FIRST due on
		// re-parks — crash loops never extend expiry).
		due, _ := time.Parse(time.RFC3339Nano, m.Due)
		if _, err := tx.Exec(ctx, `INSERT INTO miniapp_wait_expiries
(tenant_id, operation, flow_key, signal, due) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING`, fc.tenant, fc.op, fc.key, decl.Name, due); err != nil {
			return err
		}
	}
	if decl.IsApproval {
		// NOTE: b.encode is OUTPUT-typed — inputs marshal
		// directly (intake-bounded at Start/worker admission).
		in, err := json.Marshal(fc.input)
		if err != nil {
			return fmt.Errorf("execb: approval input unencodable: %w", err)
		}
		sub, err := sig.bind(ctx, txQuerier{tx: tx}, now, in)
		if err != nil {
			return fmt.Errorf("execb: approval BindTo failed at wait entry: %w", err)
		}
		// F-03: coordinates pin at show (the exact subject
		// row the engine serializes against at delivery +
		// apply). No usable coordinates ⇒ the approval cannot
		// meet the serialization contract ⇒ inadmissible
		// (terminal — a deterministic Miniapp bug; the turn
		// must not spin redriving it).
		if _, _, _, verr := splitSubjectRef(sub.lock); verr != nil {
			return &ApprovalInadmissibleError{Reason: fmt.Sprintf(
				"approval %q names no lockable subject row: %v", decl.Name, verr)}
		}
		keyJSON, kerr := encodeSubjectKey(sub.lock.Key)
		if kerr != nil {
			return &ApprovalInadmissibleError{Reason: fmt.Sprintf(
				"approval %q subject key unencodable: %v", decl.Name, kerr)}
		}
		digest := approvalDigest(sub.id, sub.rev, sub.view)
		if _, err := tx.Exec(ctx, `INSERT INTO miniapp_approval_bindings
(tenant_id, flow_key, signal, subject_id, subject_revision, digest, view_json, requested_by,
 subject_table, subject_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT DO NOTHING`,
			fc.tenant, fc.key, decl.Name, sub.id, sub.rev, digest, sub.view,
			fc.perm.Subject, sub.lock.Table, keyJSON); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
