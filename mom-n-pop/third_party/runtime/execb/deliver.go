package execb

// Signal + approval delivery validation (AP1-D-03, v3 §10/§20.2).
// See signals.go for the engine contract; this file runs validation
// inside the caller tx (deliverTx): permission → expiry → identity
// → policy → approval revalidation → insert + enqueue (atomic).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
)

// deliverTx runs the §10.2 validation chain inside the caller tx.
func (d *deliverHook) deliverTx(ctx context.Context, op, key string, sig *boundSignal, eventID string, raw json.RawMessage, now time.Time) error {
	decl := sig.decl
	id := eventID
	if decl.Mode == sdk.DeliveryOnce {
		id = "once"
	}
	// Signal-level serialization FIRST, then per-identity (both
	// advisory xact locks — released at commit/rollback). The
	// signal lock linearizes deliveries against the wait hook's
	// timeout decisions (waitTimeoutCheck takes the same key):
	// a delivery and a timeout-decision for one channel never
	// interleave — either the signal lands (then consume wins)
	// or the timeout decides first (then late deliveries reject
	// past-due). The identity lock then converges concurrent
	// identical deliveries on the winner's recorded decision
	// (never double-accept; conflicts serialize
	// deterministically). 32-bit hash collisions only serialize unrelated
	// keys unnecessarily — never incorrect. Lock order (signal
	// → identity → row locks) is total on this path — no cycle.
	if _, err := d.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`,
		signalLockKey(d.tenant, key, decl.Name)); err != nil {
		return err
	}
	if _, err := d.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`,
		d.tenant+"\x1f"+key+"\x1f"+decl.Name+"\x1f"+id); err != nil {
		return err
	}
	if decl.Permission != "" {
		if d.host.grants == nil {
			return fmt.Errorf("execb: guarded delivery without bound grants (BindGrants first)")
		}
		// F-01: explicit trusted tenant (the hook carries it;
		// CheckTx additionally refuses on ambient mismatch).
		// Denial (ok=false) rejects the delivery; a store error
		// fails the tx (sick is never mislabeled denied).
		ok, err := d.host.grants.CheckTx(ctx, d.tx, d.tenant, authz.Permission{
			Subject: d.principal, Object: "op:" + op, Operation: decl.Permission})
		if err != nil {
			return err
		}
		if !ok {
			d.audit(ctx, op, key, decl.Name, "rejected", "permission",
				"principal lacks "+decl.Permission)
			return &DeliveryRejected{Reason: "permission denied"}
		}
	}
	if !decl.NoExpiry {
		due, ok, err := d.waitDeadline(ctx, op, key, decl.Name)
		if err != nil {
			return err
		}
		if ok && !now.Before(due) {
			d.audit(ctx, op, key, decl.Name, "rejected", "expired", "late delivery past deadline")
			return &DeliveryRejected{Reason: "signal expired (late delivery)"}
		}
	}
	sum := sha256.Sum256(raw)
	fp := hex.EncodeToString(sum[:])
	var prevFp, prevDecision string
	err := d.tx.QueryRow(ctx, `SELECT value_fp, decision FROM miniapp_delivery_identities
WHERE tenant_id = $1 AND flow_key = $2 AND signal = $3 AND event_id = $4`,
		d.tenant, key, decl.Name, id).Scan(&prevFp, &prevDecision)
	if err == nil {
		if prevFp != fp {
			if decl.Mode == sdk.DeliveryOnce {
				d.audit(ctx, op, key, decl.Name, "rejected", "consumed", "one-shot already consumed")
				return &DeliveryConflict{Reason: "one-shot already consumed (distinct second delivery)"}
			}
			d.audit(ctx, op, key, decl.Name, "rejected", "conflict", "same event ID, different value")
			return &DeliveryConflict{Reason: "same event ID with conflicting value"}
		}
		return nil
	}
	if err != nil && !isNoRows(err) {
		return err
	}
	if err := d.checkPolicy(ctx, op, key, sig, raw, now); err != nil {
		return err
	}
	if decl.IsApproval {
		if err := d.revalidateApproval(ctx, op, key, sig, now); err != nil {
			return err
		}
	}
	if _, err := d.tx.Exec(ctx, `INSERT INTO miniapp_delivery_identities
(tenant_id, flow_key, signal, event_id, value_fp, decision, decided_at)
VALUES ($1, $2, $3, $4, $5, 'accepted', now())
ON CONFLICT DO NOTHING`, d.tenant, key, decl.Name, id, fp); err != nil {
		return err
	}
	if err := tdurable.InsertSignalTx(ctx, d.tx, d.tenant, tdurable.SignalRecord{
		WorkflowID: key, Channel: decl.Name, Payload: raw,
	}); err != nil {
		return fmt.Errorf("execb: deliver insert: %w", err)
	}
	d.audit(ctx, op, key, decl.Name, "accepted", "ok", "delivered")
	if d.client == nil {
		return fmt.Errorf("execb: delivery without river client (pass one to DeliverHookFor)")
	}
	_, err = d.client.InsertTx(ctx, d.tx, &t1river.ResumeArgs{
		TenantArgs: t1river.TenantArgs{TenantID: d.tenant},
		WorkflowID: key,
	}, &river.InsertOpts{Queue: QueueResumes, UniqueOpts: resumeUniqueOpts()})
	if err != nil {
		return fmt.Errorf("execb: deliver resume enqueue: %w", err)
	}
	return nil
}

// waitMarker reads the armed wait marker (expiry + policy pin),
// if the wait parked yet (unparked ⟹ no deadline, no pin).
func (d *deliverHook) waitMarker(ctx context.Context, op, key, signal string) (waitMarkerContent, bool, error) {
	raw, found, err := readMarkerTx(ctx, d.tx, waitSignalStepID(d.tenant, op, key, signal))
	if err != nil || !found {
		return waitMarkerContent{}, false, err
	}
	var m waitMarkerContent
	if err := json.Unmarshal(raw, &m); err != nil {
		return waitMarkerContent{}, false, nil
	}
	return m, true, nil
}

// waitDeadline reads the armed expiry deadline (wait marker), if any.
func (d *deliverHook) waitDeadline(ctx context.Context, op, key, signal string) (time.Time, bool, error) {
	m, found, err := d.waitMarker(ctx, op, key, signal)
	if err != nil || !found || m.Due == "" {
		return time.Time{}, false, err
	}
	due, err := time.Parse(time.RFC3339Nano, m.Due)
	if err != nil {
		return time.Time{}, false, nil
	}
	return due, true, nil
}

// checkPolicy enforces the pinned policy identity, then evaluates
// the bound authorizer over the delivery value. A bound-vs-pinned
// mismatch REJECTS in D-03 (fail-closed — old pendings are never
// silently evaluated under new semantics; D-04 upgrades the
// reject to hold+route once the routing registry exists to
// resolve it).
func (d *deliverHook) checkPolicy(ctx context.Context, op, key string, sig *boundSignal, raw json.RawMessage, now time.Time) error {
	if sig.authorize == nil {
		return nil
	}
	m, found, err := d.waitMarker(ctx, op, key, sig.decl.Name)
	if err != nil {
		return err
	}
	if found && m.Auth != "" && m.Auth != sig.decl.AuthName {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "policy-changed",
			"pinned "+m.Auth+" vs bound "+sig.decl.AuthName)
		return &DeliveryRejected{Reason: "policy changed since wait parked (re-bind required; D-04 routes)"}
	}
	if err := sig.authorize(ctx, txQuerier{tx: d.tx}, now, d.principal, raw); err != nil {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "policy", err.Error())
		return &DeliveryRejected{Reason: "policy rejected: " + err.Error()}
	}
	return nil
}

// revalidateApproval serializes + revalidates the approval in
// the delivery tx (F-03 §10.4 row lock): the ENGINE holds the
// pinned subject row FOR SHARE BEFORE re-running BindTo, so no
// subject mutation commits between revalidation and acceptance
// unnoticed — regardless of Miniapp locking discipline. Then
// identity/revision/digest + requester exclusion. Any
// difference rejects (no consume); missing binding (not shown
// yet) rejects fail-closed.
func (d *deliverHook) revalidateApproval(ctx context.Context, op, key string, sig *boundSignal, now time.Time) error {
	var subjectID, digest, viewJSON, requestedBy string
	var revision uint64
	var coordTable, coordKey *string
	err := d.tx.QueryRow(ctx, `SELECT subject_id, subject_revision, digest, view_json, requested_by,
subject_table, subject_key
FROM miniapp_approval_bindings
WHERE tenant_id = $1 AND flow_key = $2 AND signal = $3`,
		d.tenant, key, sig.decl.Name).Scan(&subjectID, &revision, &digest, &viewJSON, &requestedBy,
		&coordTable, &coordKey)
	if err != nil {
		if isNoRows(err) {
			d.audit(ctx, op, key, sig.decl.Name, "rejected", "not-shown", "no shown state (wait unparked?)")
			return &DeliveryRejected{Reason: "approval not shown yet (no binding)"}
		}
		return err
	}
	if d.principal == requestedBy {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "self-approval", "requester cannot approve")
		return &DeliveryRejected{Reason: "self-approval refused (requester exclusion)"}
	}
	// Lock the PINNED subject row before re-reading (the
	// §20.2 linearization point — advisory locks already held
	// above; row lock nests inside them, total order kept).
	// NULL coordinates (pre-enforcement park) adopt from the
	// current bind below — but the lock needs coordinates
	// FIRST, so NULL takes one unlocked read to learn them,
	// then locks, then re-reads authoritatively under the lock
	// (a mutation between the two reads surfaces as a digest
	// difference, never a silent accept — the re-read is the
	// verdict, the first read only names the row).
	var input json.RawMessage
	if err := d.tx.QueryRow(ctx, `SELECT input FROM durable_workflows
WHERE tenant_id = $1 AND id = $2`, d.tenant, key).Scan(&input); err != nil {
		return fmt.Errorf("execb: approval input unreadable: %w", err)
	}
	lockRef, adopted, err := d.approvalLockRef(ctx, op, key, sig, now, input, coordTable, coordKey, subjectID)
	if err != nil {
		return err
	}
	if err := lockSubjectRow(ctx, d.tx, lockRef); err != nil {
		if errors.Is(err, ErrSubjectRowMissing) {
			d.audit(ctx, op, key, sig.decl.Name, "rejected", "subject-missing", "subject row vanished")
			return &DeliveryRejected{Reason: "approval subject no longer exists"}
		}
		return err
	}
	if adopted {
		// Converge the pre-enforcement row (same subject ID
		// verified — the adoption names the shown row).
		keyJSON, kerr := encodeSubjectKey(lockRef.Key)
		if kerr != nil {
			return kerr
		}
		if _, err := d.tx.Exec(ctx, `UPDATE miniapp_approval_bindings
SET subject_table = $4, subject_key = $5
WHERE tenant_id = $1 AND flow_key = $2 AND signal = $3`,
			d.tenant, key, sig.decl.Name, lockRef.Table, keyJSON); err != nil {
			return err
		}
	}
	got, err := sig.bind(ctx, txQuerier{tx: d.tx}, now, input)
	if err != nil {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "bind-error", err.Error())
		return &DeliveryRejected{Reason: "subject revalidation failed: " + err.Error()}
	}
	gotDigest := approvalDigest(got.id, got.rev, got.view)
	if got.id != subjectID || got.rev != revision || gotDigest != digest {
		// Reject-and-reshow (D3): the decision is never consumed
		// (the stale guarantee holds absolutely), but the binding
		// advances to current — the delivery attempt proves an
		// approver is actively deciding, and the next UI read
		// shows them current state to review. Without the reshow,
		// a NoExpiry approval under a changed subject would strand
		// (every future deliver re-rejects the same stale pin).
		// Atomic with the reject; concurrent reshowers converge
		// (same current values, row-serialized).
		if _, err := d.tx.Exec(ctx, `UPDATE miniapp_approval_bindings
SET subject_id = $4, subject_revision = $5, digest = $6, view_json = $7, bound_at = now()
WHERE tenant_id = $1 AND flow_key = $2 AND signal = $3`,
			d.tenant, key, sig.decl.Name, got.id, got.rev, gotDigest, got.view); err != nil {
			return err
		}
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "changed",
			fmt.Sprintf("shown rev %d, now rev %d (binding re-shown)", revision, got.rev))
		return &DeliveryRejected{Reason: "subject changed after display (stale approval; current state re-shown)"}
	}
	// Accept: pin the accepted (subject, revision, digest +
	// coordinates) IMMUTABLY for the apply-time rule (the
	// binding row keeps evolving via reshow — never re-read as
	// accepted truth). One-shot ⇒ single accept; converge
	// defensively (concurrent identicals serialize on the
	// identity lock above and converge before reaching here).
	keyJSON, kerr := encodeSubjectKey(lockRef.Key)
	if kerr != nil {
		return kerr
	}
	if _, err := d.tx.Exec(ctx, `INSERT INTO miniapp_approval_accepts
(tenant_id, flow_key, signal, subject_id, subject_revision, digest,
 subject_table, subject_key) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT DO NOTHING`,
		d.tenant, key, sig.decl.Name, got.id, got.rev, gotDigest, lockRef.Table, keyJSON); err != nil {
		return err
	}
	return nil
}

// approvalLockRef resolves the row to lock: pinned coordinates
// when present (validated); NULL (pre-enforcement park) adopts
// from one unlocked bind read (same subject ID required — the
// adoption names the shown row, never a stranger). Malformed
// coordinates reject (inadmissible — fail closed).
func (d *deliverHook) approvalLockRef(ctx context.Context, op, key string, sig *boundSignal, now time.Time,
	input json.RawMessage, coordTable, coordKey *string, subjectID string) (sdk.ApprovalSubjectRef, bool, error) {
	if coordTable != nil && coordKey != nil {
		km, derr := decodeSubjectKey(*coordKey)
		if derr != nil {
			d.audit(ctx, op, key, sig.decl.Name, "rejected", "admissibility", "stored coordinates undecodable")
			return sdk.ApprovalSubjectRef{}, false,
				&DeliveryRejected{Reason: "approval coordinates undecodable (inadmissible)"}
		}
		ref := sdk.ApprovalSubjectRef{Table: *coordTable, Key: km}
		if _, _, _, verr := splitSubjectRef(ref); verr != nil {
			d.audit(ctx, op, key, sig.decl.Name, "rejected", "admissibility", verr.Error())
			return sdk.ApprovalSubjectRef{}, false,
				&DeliveryRejected{Reason: "approval coordinates invalid (inadmissible): " + verr.Error()}
		}
		return ref, false, nil
	}
	learned, err := sig.bind(ctx, txQuerier{tx: d.tx}, now, input)
	if err != nil {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "bind-error", err.Error())
		return sdk.ApprovalSubjectRef{}, false,
			&DeliveryRejected{Reason: "subject revalidation failed: " + err.Error()}
	}
	if learned.id != subjectID {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "identity", "subject identity changed")
		return sdk.ApprovalSubjectRef{}, false,
			&DeliveryRejected{Reason: "subject identity changed after display (stale approval)"}
	}
	if _, _, _, verr := splitSubjectRef(learned.lock); verr != nil {
		d.audit(ctx, op, key, sig.decl.Name, "rejected", "admissibility", verr.Error())
		return sdk.ApprovalSubjectRef{}, false,
			&DeliveryRejected{Reason: "approval names no lockable subject row (inadmissible): " + verr.Error()}
	}
	return learned.lock, true, nil
}

// approvalDigest canonicalizes subject identity + revision + view.
func approvalDigest(id string, rev uint64, view []byte) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x1f%d\x1f%s", id, rev, view)))
	return hex.EncodeToString(sum[:])
}

// audit records delivery evidence in-tx (narrative-grade: nothing
// reads it back for correctness).
func (d *deliverHook) audit(ctx context.Context, op, key, signal, outcome, reason, detail string) {
	details, _ := json.Marshal(map[string]string{
		"signal": signal, "reason": reason, "detail": detail, "flow": key})
	_, _ = d.tx.Exec(ctx, `INSERT INTO kernel_audit_events
(tenant, actor, action, outcome, details, at)
VALUES ($1, $2, $3, $4, $5, now())`,
		d.tenant, d.principal, "flow.deliver", outcome, string(details))
}

// readMarkerTx reads one marker in-tx (delivery/validation reads).
func readMarkerTx(ctx context.Context, tx pgx.Tx, stepID string) ([]byte, bool, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT result FROM miniapp_step_markers WHERE step_id = $1`, stepID).Scan(&raw)
	if err == nil {
		return raw, true, nil
	}
	if isNoRows(err) {
		return nil, false, nil
	}
	return nil, false, err
}

func isNoRows(err error) bool {
	return err != nil && (errors.Is(err, pgx.ErrNoRows) ||
		strings.Contains(err.Error(), "no rows"))
}
