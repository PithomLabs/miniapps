package worker

import (
	"context"
	"errors"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// ReconcileWorker runs reconcile.unknown: terminal subjects converge
// silently; UNKNOWN subjects go to the SubjectReconciler seam
// (D-P4-04: fake providers + K6 evidence evaluation); pending effects
// and queued notifications with expired undecided claims go to R1
// claim recovery (live or never-claimed keys stay out — the normal
// paths own them). Terminal resolutions apply to the domain row;
// transient failures return for River retry/backoff (bounded by the
// client budget).
type ReconcileWorker struct {
	riverqueue.WorkerDefaults[jobs.ReconcileArgs]
	Deps *Deps
}

// Timeout implements riverqueue.Worker.
func (ReconcileWorker) Timeout(*riverqueue.Job[jobs.ReconcileArgs]) time.Duration {
	return ReconcileTimeout
}

// Work implements riverqueue.Worker.
func (w *ReconcileWorker) Work(ctx context.Context, job *riverqueue.Job[jobs.ReconcileArgs]) error {
	d := w.Deps
	tenant := job.Args.TenantID
	switch job.Args.SubjectType {
	case jobs.SubjectEffect:
		ef, err := d.Store.GetEffect(ctx, tenant, job.Args.SubjectID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return riverqueue.JobCancel(err)
			}
			return err
		}
		switch ef.Status {
		case store.EffectDone, store.EffectFailed, store.EffectRefused:
			return nil
		case store.EffectUnknown:
		case store.EffectPending, store.EffectAuthorized:
			route, err := recoveryGate(ctx, d.Claims, idempotency.Key{
				Tenant: tenant, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey,
			})
			if err != nil || !route {
				return err
			}
		default:
			return riverqueue.JobCancel(errors.New("worker: reconcile effect in status " + ef.Status))
		}
		res, err := d.Reconciler.ReconcileEffect(ctx, tenant, ef.ID)
		if err != nil {
			return err
		}
		return w.applyEffect(ctx, tenant, ef.ID, res)
	case jobs.SubjectNotification:
		n, err := d.Store.GetNotification(ctx, tenant, job.Args.SubjectID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return riverqueue.JobCancel(err)
			}
			return err
		}
		switch n.Status {
		case "delivered", "failed":
			return nil
		case "unknown":
		case "queued":
			route, err := recoveryGate(ctx, d.Claims, idempotency.Key{
				Tenant: tenant, Namespace: NotifyClaimNamespace, Key: n.ID,
			})
			if err != nil || !route {
				return err
			}
		default:
			return riverqueue.JobCancel(errors.New("worker: reconcile notification in status " + n.Status))
		}
		res, err := d.Reconciler.ReconcileNotification(ctx, tenant, n.ID)
		if err != nil {
			return err
		}
		return w.applyNotification(ctx, tenant, n.ID, res)
	default:
		return riverqueue.JobCancel(errors.New("worker: unknown reconcile subject " + job.Args.SubjectType))
	}
}

// recoveryGate reports whether a non-terminal, non-UNKNOWN subject
// needs R1 claim recovery: expired + undecided claims route to the
// engine; live (holder active) and missing (never claimed) keys stay
// out — the normal claim/execute paths own them. Decided keys route
// through so the engine reports the invariant break loudly (decided
// key + non-terminal domain is unreachable: every decision path
// writes the domain row first).
func recoveryGate(ctx context.Context, claims idempotency.Store, key idempotency.Key) (bool, error) {
	out, err := claims.Lookup(ctx, key)
	if err != nil {
		if errors.Is(err, idempotency.ErrNoClaim) {
			return false, nil
		}
		return false, err
	}
	if out.Completed || out.Failed {
		return true, nil
	}
	if time.Until(out.LeaseUntil) > 0 {
		return false, nil
	}
	return true, nil
}

func (w *ReconcileWorker) applyEffect(ctx context.Context, tenant, effectID string, res ReconcileResolution) error {
	switch res.Status {
	case store.EffectDone, store.EffectFailed, store.EffectRefused:
		return w.Deps.Store.SetEffectOutcome(ctx, tenant, effectID, res.Status, res.OutcomeRef)
	case "":
		if res.RetryAfter <= 0 {
			return errors.New("worker: reconcile resolution needs status or retry")
		}
		// Deferred: River retry/backoff re-drives (bounded by the
		// client budget). D-P4-04 may upgrade this to record-driven
		// delayed re-enqueue; never sleep in-job (burns Timeout).
		return errReconcileRetry
	default:
		return errors.New("worker: reconciler returned status " + res.Status)
	}
}

// errReconcileRetry asks River to retry a deferred reconciliation.
var errReconcileRetry = errors.New("worker: reconcile deferred, retry")

func (w *ReconcileWorker) applyNotification(ctx context.Context, tenant, notifID string, res ReconcileResolution) error {
	switch res.Status {
	case "delivered", "failed":
		return w.Deps.Store.SetNotificationOutcome(ctx, tenant, notifID, res.Status, res.OutcomeRef)
	case "":
		if res.RetryAfter <= 0 {
			return errors.New("worker: reconcile resolution needs status or retry")
		}
		return errReconcileRetry
	default:
		return errors.New("worker: reconciler returned status " + res.Status)
	}
}
