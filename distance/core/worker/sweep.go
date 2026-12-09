package worker

import (
	"context"
	"errors"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// SweepWorker runs sweep.stuck (one tenant per periodic registration):
// expired-lease live runs requeue (convergent dispatch keys) with a
// fresh lease; past-deadline runs dead-letter with evidence and a
// best-effort conversation escalation into needs-owner; long-UNKNOWN
// effects and notifications re-enqueue reconciliation. Per-item errors
// never fail the sweep (next pass retries); the sweep itself always
// succeeds when its own reads do.
type SweepWorker struct {
	riverqueue.WorkerDefaults[jobs.SweepArgs]
	Deps *Deps
}

// UnknownReapAfter is how long an UNKNOWN subject may sit before the
// sweep re-drives its reconciliation (covers reconcile jobs lost to
// budget exhaustion or crashes).
const UnknownReapAfter = 5 * time.Minute

// Timeout implements riverqueue.Worker.
func (SweepWorker) Timeout(*riverqueue.Job[jobs.SweepArgs]) time.Duration {
	return SweepTimeout
}

// Work implements riverqueue.Worker.
func (w *SweepWorker) Work(ctx context.Context, job *riverqueue.Job[jobs.SweepArgs]) error {
	d := w.Deps
	tenant := job.Args.TenantID
	ids, err := d.Store.ListStaleRuns(ctx, tenant, d.now(), StaleSweepLimit)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := w.reapOne(ctx, tenant, id); err != nil {
			// Poison-tolerant: one bad run must not starve the rest.
			// Persistent failures surface via repeated dead-letter
			// events, never silent drops.
			continue
		}
	}
	cutoff := d.now().Add(-UnknownReapAfter)
	effects, err := d.Store.ListUnknownEffects(ctx, tenant, cutoff, StaleSweepLimit)
	if err != nil {
		return err
	}
	for _, id := range effects {
		if err := w.reapUnknown(ctx, tenant, jobs.SubjectEffect, id); err != nil {
			continue
		}
	}
	notifs, err := d.Store.ListUnknownNotifications(ctx, tenant, cutoff, StaleSweepLimit)
	if err != nil {
		return err
	}
	for _, id := range notifs {
		if err := w.reapUnknown(ctx, tenant, jobs.SubjectNotification, id); err != nil {
			continue
		}
	}
	stuck, err := d.Store.ListStuckNotifications(ctx, tenant, cutoff, StaleSweepLimit)
	if err != nil {
		return err
	}
	for _, id := range stuck {
		if err := w.reapStuckNotify(ctx, tenant, id); err != nil {
			continue
		}
	}
	return nil
}

// reapStuckNotify recovers one long-queued notification (retryable
// sender failure whose job died): never-claimed keys re-enqueue the
// send directly (convergent unique keys — a racing live job
// converges, never duplicates); expired undecided claims go to
// provider-evidence reconciliation; live and decided keys stay out.
// Stuck-pending EFFECTS are deliberately not swept: effect
// non-progress is either budget exhaustion (owner raise + Resume
// re-drives through R1 recovery) or a transient the in-flight job's
// own retries cover; sweeping them would churn adopt/record cycles
// against still-exhausted budgets every pass.
func (w *SweepWorker) reapStuckNotify(ctx context.Context, tenant, notifID string) error {
	d := w.Deps
	key := idempotency.Key{Tenant: tenant, Namespace: NotifyClaimNamespace, Key: notifID}
	out, err := d.Claims.Lookup(ctx, key)
	if err != nil {
		if errors.Is(err, idempotency.ErrNoClaim) {
			_, err := t1river.Enqueue(ctx, d.Client, d.Auth, tenant, &jobs.NotifyArgs{
				TenantArgs: &t1river.TenantArgs{}, NotificationID: notifID,
			}, nil)
			return err
		}
		return err
	}
	if out.Completed || out.Failed {
		return nil
	}
	if time.Until(out.LeaseUntil) > 0 {
		return nil
	}
	return enqueueReconcile(ctx, d, tenant, jobs.SubjectNotification, notifID)
}

// reapUnknown re-enqueues reconciliation for one long-UNKNOWN subject
// (convergent keys: already-queued subjects converge, never duplicate).
func (w *SweepWorker) reapUnknown(ctx context.Context, tenant, subjectType, subjectID string) error {
	return enqueueReconcile(ctx, w.Deps, tenant, subjectType, subjectID)
}

func (w *SweepWorker) reapOne(ctx context.Context, tenant, runID string) error {
	d := w.Deps
	rn, err := d.Store.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	switch rn.Status {
	case store.RunSucceeded, store.RunFailed, store.RunDeadLetter:
		return nil
	}
	now := d.now()
	if rn.Deadline != nil && !now.Before(*rn.Deadline) {
		if err := d.Store.UpdateAgentRun(ctx, tenant, runID, store.RunDeadLetter, nil, "sweep: deadline exceeded"); err != nil {
			return err
		}
		if err := recordDeadLetter(ctx, d.Store, tenant, runID, "sweep: deadline exceeded"); err != nil {
			return err
		}
		_, err = d.Mach.Transition(ctx, tenant, rn.ConversationID, machine.Escalate, "run stalled past deadline")
		if err != nil {
			var illegal machine.IllegalTransition
			if errors.As(err, &illegal) {
				return nil
			}
			return err
		}
		return nil
	}
	// Expired lease, live run: requeue dispatch (unique key converges
	// if one is already queued) and refresh the lease.
	args := &jobs.DispatchArgs{
		TenantArgs:     &t1river.TenantArgs{},
		RunID:          runID,
		ConversationID: rn.ConversationID,
	}
	if _, err := t1river.Enqueue(ctx, d.Client, d.Auth, tenant, args, nil); err != nil {
		return err
	}
	lease := now.Add(d.leaseTTL())
	return d.Store.TouchRun(ctx, tenant, runID, &lease)
}
