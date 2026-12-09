package worker

import (
	"context"
	"errors"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// DispatchWorker runs agent.dispatch: load run, gate, mark running +
// lease, wake the agent, schedule the first poll. Terminal runs and
// unknown runs converge without work (nil / JobCancel respectively);
// wake failures return errors for River retry with attempt history.
type DispatchWorker struct {
	riverqueue.WorkerDefaults[jobs.DispatchArgs]
	Deps *Deps
}

// Timeout implements riverqueue.Worker.
func (DispatchWorker) Timeout(*riverqueue.Job[jobs.DispatchArgs]) time.Duration {
	return DispatchTimeout
}

// Work implements riverqueue.Worker.
func (w *DispatchWorker) Work(ctx context.Context, job *riverqueue.Job[jobs.DispatchArgs]) error {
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
	attempt, err := d.Store.CreateNextAttempt(ctx, tenant, "at_"+runID, runID)
	if err != nil {
		return err
	}
	if attempt.N > DispatchMaxAttempts {
		return w.deadLetter(ctx, tenant, runID, "dispatch attempts exhausted")
	}
	if d.Gate != nil {
		if err := d.Gate.AuthorizeDispatch(ctx, tenant, runID); err != nil {
			return err
		}
	}
	if err := d.Store.UpdateAgentRun(ctx, tenant, runID, store.RunRunning, rn.Usage, ""); err != nil {
		return err
	}
	lease := d.now().Add(d.leaseTTL())
	if err := d.Store.TouchRun(ctx, tenant, runID, &lease); err != nil {
		return err
	}
	wakeCtx, cancel := context.WithTimeout(ctx, d.wakeTimeout())
	defer cancel()
	if err := d.Wake.Wake(wakeCtx, tenant, runID); err != nil {
		_ = d.Store.SetAttemptOutcome(ctx, tenant, attempt.ID, "wake-failed")
		return err
	}
	if err := d.Store.SetAttemptOutcome(ctx, tenant, attempt.ID, "dispatched"); err != nil {
		return err
	}
	poll := &jobs.PollArgs{
		TenantArgs: &t1river.TenantArgs{},
		RunID:      runID,
		Attempt:    1,
	}
	_, err = t1river.Enqueue(ctx, d.Client, d.Auth, tenant, poll, &riverqueue.InsertOpts{
		ScheduledAt: d.now().Add(d.pollInterval()),
	})
	return err
}

// deadLetter parks an undispatchable run with evidence and returns nil
// (the job is done; replay goes through ReplayDeadRun).
func (w *DispatchWorker) deadLetter(ctx context.Context, tenant, runID, reason string) error {
	d := w.Deps
	if err := d.Store.UpdateAgentRun(ctx, tenant, runID, store.RunDeadLetter, nil, reason); err != nil {
		return err
	}
	return recordDeadLetter(ctx, d.Store, tenant, runID, reason)
}
