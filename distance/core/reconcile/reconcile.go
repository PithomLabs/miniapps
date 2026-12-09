package reconcile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	riverqueue "github.com/riverqueue/river"
)

// Reconciler implements worker.SubjectReconciler: UNKNOWN effects and
// notifications resolve through provider evidence evaluated in K6
// vocabulary. Terminal resolutions record + decide; authorized
// retries re-enqueue execution; everything else defers (River retry)
// with its evidence recorded. Nothing here executes providers blindly
// and nothing re-executes without qualifying evidence.
type Reconciler struct {
	Store    *store.Store
	Claims   idempotency.Store
	Provider Provider
	Client   *riverqueue.Client[pgx.Tx]
	Auth     t1river.TenantAuth
	// AdoptTTL bounds quiescence adoptions (auth-absent path only).
	AdoptTTL time.Duration
}

// Compile-time seam conformance.
var _ worker.SubjectReconciler = (*Reconciler)(nil)

func (r *Reconciler) adoptTTL() time.Duration {
	if r.AdoptTTL > 0 {
		return r.AdoptTTL
	}
	return time.Minute
}

// ReconcileEffect implements worker.SubjectReconciler.
func (r *Reconciler) ReconcileEffect(ctx context.Context, tenant, effectID string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	ef, err := r.Store.GetEffect(ctx, tenant, effectID)
	if err != nil {
		return zero, err
	}
	if ef.Status != store.EffectUnknown {
		return zero, fmt.Errorf("reconcile: effect %s is %s, not unknown", effectID, ef.Status)
	}
	key := idempotency.Key{Tenant: tenant, Namespace: worker.EffectClaimNamespace, Key: ef.IdempotencyKey}
	params := map[string]string{"kind": ef.Kind, "idempotency_key": ef.IdempotencyKey}
	return r.resolve(ctx, tenant, jobs.SubjectEffect, effectID, key, params, store.EffectDone, store.EffectFailed,
		func() error {
			_, err := t1river.Enqueue(ctx, r.Client, r.Auth, tenant, &jobs.ExecuteArgs{
				TenantArgs: &t1river.TenantArgs{}, EffectID: effectID,
			}, nil)
			return err
		})
}

// ReconcileNotification implements worker.SubjectReconciler.
func (r *Reconciler) ReconcileNotification(ctx context.Context, tenant, notifID string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	n, err := r.Store.GetNotification(ctx, tenant, notifID)
	if err != nil {
		return zero, err
	}
	if n.Status != "unknown" {
		return zero, fmt.Errorf("reconcile: notification %s is %s, not unknown", notifID, n.Status)
	}
	key := idempotency.Key{Tenant: tenant, Namespace: worker.NotifyClaimNamespace, Key: notifID}
	params := map[string]string{"dest": n.Dest, "body_digest": n.BodyDigest}
	return r.resolve(ctx, tenant, jobs.SubjectNotification, notifID, key, params, "delivered", "failed",
		func() error {
			_, err := t1river.Enqueue(ctx, r.Client, r.Auth, tenant, &jobs.NotifyArgs{
				TenantArgs: &t1river.TenantArgs{}, NotificationID: notifID,
			}, nil)
			return err
		})
}

// resolve runs one UNKNOWN subject through query → evaluate → apply.
// Terminal paths decide the K6 key; retry paths leave it undecided.
// resolve evaluates one UNKNOWN subject. The reconciler records,
// decides K6 keys, and requeues; the WORKER applies resolutions to
// domain rows (single writer per row kind — never both).
func (r *Reconciler) resolve(ctx context.Context, tenant, subjectType, subjectID string, key idempotency.Key, params map[string]string, doneStatus, failedStatus string, requeue func() error) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	opKey := idempotency.ProviderKey(tenant, key.Namespace, key.Key)
	t, err := r.Provider.Query(ctx, Query{
		Tenant: tenant, Namespace: key.Namespace, Op: subjectType,
		Key: opKey, Params: params,
	})
	if err != nil {
		return zero, err
	}
	// Terminal paths deliberately do NOT Complete the execution key:
	// only executors decide keys. Late duplicates route through
	// reconcile (adoptOrDefer finds no authorized-retry record) and
	// converge on the terminal domain row. Stale leases expire
	// harmlessly; nothing replays from them.
	if t.Applied {
		if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileApplied, t.Raw, "provider-confirmed applied", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: doneStatus, OutcomeRef: t.Ref}, nil
	}
	if t.TerminalFailure {
		if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileTerminal, t.Raw, "provider-terminal refusal", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: failedStatus, OutcomeRef: t.Ref}, nil
	}
	// Ambiguous: quiescence for auth-absent via adoption (proves expiry
	// + advances the fence in one conditional statement).
	fenceAdvanced, leaseExpired := false, false
	if t.Type == idempotency.EvidenceAuthoritativeAbsent {
		if _, err := r.Claims.Adopt(ctx, key, r.adoptTTL()); err != nil {
			// Held elsewhere or already decided: not quiescent now.
			// Already-decided converges via the domain row below.
			if errors.Is(err, idempotency.ErrAlreadyDecided) {
				return r.convergeDecided(ctx, tenant, subjectType, subjectID)
			}
			return zero, fmt.Errorf("reconcile: quiescence not established: %w", err)
		}
		fenceAdvanced, leaseExpired = true, true
	}
	n, err := r.Store.CountReconcileAttempts(ctx, tenant, subjectType, subjectID)
	if err != nil {
		return zero, err
	}
	ev := idempotency.ReconcileEvidence{
		Provider: r.Provider.Name(), Key: opKey,
		Type: t.Type, Transcript: t.Raw, Attestation: t.Attestation,
	}
	rec, err := ev.Evaluate(idempotency.ReconcileInput{
		Tenant: tenant, Namespace: key.Namespace, Op: subjectType,
		ProviderCaps: r.Provider.Capabilities(), Params: params,
		CurrentAttempt: n + 1, FenceAdvanced: fenceAdvanced, LeaseExpired: leaseExpired,
	})
	if err != nil {
		_ = r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileRefused, t.Raw, err.Error(), 0)
		return zero, fmt.Errorf("reconcile: evidence refused: %w", err)
	}
	// Authorized: bind the record to the live generation (single-use;
	// UNKNOWN implies a live claim — executors claim before recording
	// ambiguity, so a missing key is a loud invariant break, not a
	// defaultable case).
	cur, err := r.Claims.Lookup(ctx, key)
	if err != nil {
		return zero, fmt.Errorf("reconcile: live claim required: %w", err)
	}
	if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileAuthorizedRetry, t.Raw, rec, cur.Generation); err != nil {
		return zero, err
	}
	if err := requeue(); err != nil {
		return zero, err
	}
	return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
}

// convergeDecided maps an already-decided execution key to the live
// domain outcome (terminal rows win; anything else defers).
func (r *Reconciler) convergeDecided(ctx context.Context, tenant, subjectType, subjectID string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	if subjectType == jobs.SubjectEffect {
		ef, err := r.Store.GetEffect(ctx, tenant, subjectID)
		if err != nil {
			return zero, err
		}
		switch ef.Status {
		case store.EffectDone:
			return worker.ReconcileResolution{Status: store.EffectDone, OutcomeRef: ef.OutcomeRef}, nil
		case store.EffectFailed, store.EffectRefused:
			return worker.ReconcileResolution{Status: store.EffectFailed, OutcomeRef: ef.OutcomeRef}, nil
		default:
			return zero, fmt.Errorf("reconcile: key decided but domain still %s", ef.Status)
		}
	}
	n, err := r.Store.GetNotification(ctx, tenant, subjectID)
	if err != nil {
		return zero, err
	}
	switch n.Status {
	case "delivered", "failed":
		// Domain-native vocabulary (the worker applies these verbatim).
		return worker.ReconcileResolution{Status: n.Status, OutcomeRef: n.ProviderRef}, nil
	default:
		return zero, fmt.Errorf("reconcile: key decided but domain still %s", n.Status)
	}
}

func (r *Reconciler) record(ctx context.Context, tenant, subjectType, subjectID, opKey, kind, transcript, evaluation string, generation int64) error {
	id, err := store.NewID("rc")
	if err != nil {
		return err
	}
	_, err = r.Store.RecordReconcile(ctx, tenant, id, subjectType, subjectID,
		r.Provider.Name(), opKey, kind, transcript, evaluation, generation)
	return err
}
