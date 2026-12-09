package worker

import (
	"context"
	"errors"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// PollWorker runs agent.poll: terminal runs converge silently; runs
// past deadline dead-letter with evidence; live runs refresh their
// lease and chain the next poll. Repeated polls are idempotent
// (unique {run_id, attempt} keys; state re-read every execution).
type PollWorker struct {
	riverqueue.WorkerDefaults[jobs.PollArgs]
	Deps *Deps
}

// Timeout implements riverqueue.Worker.
func (PollWorker) Timeout(*riverqueue.Job[jobs.PollArgs]) time.Duration {
	return PollTimeout
}

// Work implements riverqueue.Worker.
func (w *PollWorker) Work(ctx context.Context, job *riverqueue.Job[jobs.PollArgs]) error {
	d := w.Deps
	tenant, runID := job.Args.TenantID, job.Args.RunID
	rn, err := d.Store.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return riverqueue.JobCancel(err)
		}
		return err
	}
	switch rn.Status {
	case store.RunSucceeded, store.RunFailed, store.RunDeadLetter:
		return nil
	}
	now := d.now()
	if rn.Deadline != nil && !now.Before(*rn.Deadline) {
		return w.deadLetter(ctx, tenant, runID, "run deadline exceeded")
	}
	lease := now.Add(d.leaseTTL())
	if err := d.Store.TouchRun(ctx, tenant, runID, &lease); err != nil {
		return err
	}
	next := &jobs.PollArgs{
		TenantArgs: &t1river.TenantArgs{},
		RunID:      runID,
		Attempt:    job.Args.Attempt + 1,
	}
	_, err = t1river.Enqueue(ctx, d.Client, d.Auth, tenant, next, &riverqueue.InsertOpts{
		ScheduledAt: now.Add(d.pollInterval()),
	})
	return err
}

// deadLetter parks a past-deadline run and best-effort escalates its
// conversation so the stall surfaces in the owner's Needs-you bucket
// (already-routed conversations report IllegalTransition: ignored).
func (w *PollWorker) deadLetter(ctx context.Context, tenant, runID, reason string) error {
	d := w.Deps
	if err := d.Store.UpdateAgentRun(ctx, tenant, runID, store.RunDeadLetter, nil, reason); err != nil {
		return err
	}
	if err := recordDeadLetter(ctx, d.Store, tenant, runID, reason); err != nil {
		return err
	}
	rn, err := d.Store.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		return err
	}
	_, err = d.Mach.Transition(ctx, tenant, rn.ConversationID, machine.Escalate, reason)
	if err != nil {
		var illegal machine.IllegalTransition
		if errors.As(err, &illegal) {
			return nil
		}
		return err
	}
	return nil
}
