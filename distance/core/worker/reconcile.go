package worker

import (
	"context"
	"errors"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// ReconcileWorker runs reconcile.unknown: subjects no longer UNKNOWN
// converge silently; UNKNOWN subjects go to the SubjectReconciler seam
// (D-P4-04: fake providers + K6 evidence evaluation). Terminal
// resolutions apply to the domain row; transient failures return for
// River retry/backoff (bounded by the client budget).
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
		if ef.Status != store.EffectUnknown {
			return nil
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
		if n.Status != "unknown" {
			return nil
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

func (w *ReconcileWorker) applyEffect(ctx context.Context, tenant, effectID string, res ReconcileResolution) error {
	switch res.Status {
	case store.EffectDone, store.EffectFailed:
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
