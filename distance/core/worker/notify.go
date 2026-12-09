package worker

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// NotifyClaimNamespace is the K6 namespace for delivery claims, keyed
// by notification row ID.
const NotifyClaimNamespace = "distance/notify"

// NotifyWorker runs notify.send: terminal notifications converge;
// otherwise claim, send via the Sender seam, and record. UNKNOWN
// enqueues reconciliation and leaves the K6 key undecided (same rule
// as effects). Transport errors return for River retry with the
// attempt counter advanced.
type NotifyWorker struct {
	riverqueue.WorkerDefaults[jobs.NotifyArgs]
	Deps *Deps
}

// Timeout implements riverqueue.Worker.
func (NotifyWorker) Timeout(*riverqueue.Job[jobs.NotifyArgs]) time.Duration {
	return NotifyTimeout
}

// Work implements riverqueue.Worker.
func (w *NotifyWorker) Work(ctx context.Context, job *riverqueue.Job[jobs.NotifyArgs]) error {
	d := w.Deps
	tenant, notifID := job.Args.TenantID, job.Args.NotificationID
	n, err := d.Store.GetNotification(ctx, tenant, notifID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return riverqueue.JobCancel(err)
		}
		return err
	}
	switch n.Status {
	case "delivered", "failed":
		return nil
	}
	key := idempotency.Key{Tenant: tenant, Namespace: NotifyClaimNamespace, Key: notifID}
	proceed, generation, err := w.acquire(ctx, tenant, notifID, key)
	if err != nil {
		return err
	}
	if !proceed {
		return nil
	}
	if proceed, err := preExecutionFence(ctx, d.Claims, key, generation); err != nil || !proceed {
		return err
	}
	outcome, err := d.Sender.Send(ctx, tenant, n)
	if err != nil {
		_ = d.Store.SetNotificationOutcome(ctx, tenant, notifID, "queued", "")
		return err
	}
	if err := idempotency.NewFence(d.Claims, key, generation).Check(ctx); err != nil {
		return nil
	}
	switch outcome.Status {
	case "delivered", "failed":
		if err := d.Store.SetNotificationOutcome(ctx, tenant, notifID, outcome.Status, outcome.ProviderRef); err != nil {
			return err
		}
		return d.Claims.Complete(ctx, key, encodeOutcome(outcome.Status, outcome.ProviderRef))
	case "unknown":
		if err := d.Store.SetNotificationOutcome(ctx, tenant, notifID, "unknown", outcome.ProviderRef); err != nil {
			return err
		}
		rec := &jobs.ReconcileArgs{
			TenantArgs:  &t1river.TenantArgs{},
			SubjectType: jobs.SubjectNotification,
			SubjectID:   notifID,
		}
		_, err = t1river.Enqueue(ctx, d.Client, d.Auth, tenant, rec, nil)
		return err
	default:
		return errors.New("worker: sender returned unknown status " + outcome.Status)
	}
}

// acquire mirrors the execute worker's claim protocol (proceed +
// generation, replay convergence, busy retry, adopt).
func (w *NotifyWorker) acquire(ctx context.Context, tenant, notifID string, key idempotency.Key) (bool, int64, error) {
	d := w.Deps
	held, out, err := d.Claims.Claim(ctx, key, d.leaseTTL())
	if err != nil {
		return false, 0, err
	}
	if held {
		return true, out.Generation, nil
	}
	if out.Completed || out.Failed {
		return false, 0, w.replay(ctx, tenant, notifID, out)
	}
	if time.Until(out.LeaseUntil) > 0 {
		return false, 0, errLeaseBusy
	}
	// Expired and undecided: adopt only with a recorded
	// authorized-retry naming this generation (ADR-0001 adopt path).
	proceed, generation, replayOut, err := adoptOrDefer(ctx, d, tenant, jobs.SubjectNotification, notifID, key)
	if err != nil || replayOut != nil {
		if replayOut != nil {
			return false, 0, w.replay(ctx, tenant, notifID, *replayOut)
		}
		return false, 0, err
	}
	if !proceed {
		return false, 0, nil
	}
	return true, generation, nil
}

// replay applies a decided delivery without re-sending. A reconciled
// domain row wins over a stale UNKNOWN record.
func (w *NotifyWorker) replay(ctx context.Context, tenant, notifID string, out idempotency.Outcome) error {
	d := w.Deps
	n, err := d.Store.GetNotification(ctx, tenant, notifID)
	if err != nil {
		return err
	}
	switch n.Status {
	case "delivered", "failed":
		return nil
	}
	var rec recordedOutcome
	if err := json.Unmarshal(out.Result, &rec); err != nil {
		return err
	}
	return d.Store.SetNotificationOutcome(ctx, tenant, notifID, rec.Status, rec.Ref)
}
