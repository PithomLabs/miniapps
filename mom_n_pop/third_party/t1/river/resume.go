package river

// River ↔ durable glue (RTD2). D1 composition: River owns delivery,
// scheduling, and queue retries; the durable runtime owns execution
// safety (claims, fencing, checkpoints). These workers are the ONLY
// bridge: resume jobs run one durable turn; sweep jobs fan due
// wakeups out to resumes. Dependency runs one way — river imports
// durable, never the reverse (durable stays engine-agnostic).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// DurableRuntime is the narrow seam River delivery drives: resume one
// workflow; list due ones; list stuck ones for recovery. *durable.Runtime
// satisfies it; tests stub it. Three methods — the seam stays reviewable.
type DurableRuntime interface {
	Resume(ctx context.Context, tenant, id string) error
	DueWakeups(ctx context.Context, now time.Time, limit int) ([]durable.Workflow, error)
	StuckWorkflows(ctx context.Context, olderThan time.Time, limit int) ([]durable.Workflow, error)
}

// ResumeArgs wakes one durable workflow. Enqueue stamps TenantID from
// the verified caller tenant; the fencing middleware re-verifies and
// binds it into the work context.
type ResumeArgs struct {
	TenantArgs
	WorkflowID string `json:"workflow_id"`
}

// Kind implements riverqueue.JobArgs (stable across deploys).
func (ResumeArgs) Kind() string { return "durable-resume" }

// ResumeWorker runs one durable turn per job. Error mapping:
//   - nil → nil (turn over: terminal, parked, held, or settled)
//   - *durable.BusyError → JobSnooze (lease live elsewhere; no attempt
//     burn; the snooze outlasts the lease by construction)
//   - durable.ErrNotFound → JobCancel (rows are never deleted, so an
//     unknown id can never become known — poison or forge, never retry)
//   - else → raw error (River retries; durable leases pace redelivery)
//
// Attempt budget (F2, enforced not hoped): the client default is
// DefaultClientMaxAttempts (durable budget + equal headroom for
// River-only burns). Exhaustion beyond that is recovered, not fatal:
// the sweep redrives stuck RUNNING workflows (see SweepWorker).
type ResumeWorker struct {
	riverqueue.WorkerDefaults[ResumeArgs]
	Runtime DurableRuntime
}

// Work implements riverqueue.Worker[ResumeArgs].
func (w *ResumeWorker) Work(ctx context.Context, job *riverqueue.Job[ResumeArgs]) error {
	// Permanent preconditions cancel: retry can never fix a missing
	// dependency or an unfenced context, so burning attempts is pure
	// waste. Only transient failures (below) retry.
	if w.Runtime == nil {
		return riverqueue.JobCancel(fmt.Errorf("river: resume runtime required"))
	}
	tenant := TenantFromContext(ctx)
	if tenant == "" {
		return riverqueue.JobCancel(fmt.Errorf("river: resume requires fenced execution (no tenant in context)"))
	}
	if strings.TrimSpace(job.Args.WorkflowID) == "" {
		return riverqueue.JobCancel(fmt.Errorf("river: resume job missing workflow_id"))
	}
	err := w.Runtime.Resume(ctx, tenant, job.Args.WorkflowID)
	if err == nil {
		return nil
	}
	var busy *durable.BusyError
	if errors.As(err, &busy) {
		return riverqueue.JobSnooze(busy.RetryAfter)
	}
	if errors.Is(err, durable.ErrNotFound) {
		return riverqueue.JobCancel(err)
	}
	return err
}

// SweepArgs triggers one due-wakeup sweep. Registered as a periodic
// job (SweepPeriodic); the host stamps TenantID at registration —
// periodic insertion bypasses Enqueue, so no per-fire verification
// happens. That is safe, not a hole: the sweep's only power is
// enqueueing per-workflow resumes, each stamped and verified under
// its OWN workflow tenant. A forged sweep merely hurries a pass that
// is idempotent and self-correcting.
type SweepArgs struct {
	TenantArgs
	Limit int `json:"limit"`
}

// Kind implements riverqueue.JobArgs (stable across deploys).
func (SweepArgs) Kind() string { return "durable-sweep" }

const (
	// DefaultSweepLimit caps one sweep pass when args omit it.
	DefaultSweepLimit = 100
	// MaxSweepLimit bounds hostile or mistaken args.
	MaxSweepLimit = 1000
	// DefaultStuckAfter bounds the stuck scan to workflows untouched
	// for longer (fresh turns are never candidates).
	DefaultStuckAfter = 2 * time.Minute
)

// SweepWorker lists due workflows and enqueues one resume per row, each
// under its own row tenant (never the sweep's host tenant). At-least-once:
// a crash between enqueues re-sweeps the same due set on retry; resumes
// are fenced, so duplicates snooze or no-op, never double-run.
//
// Recovery pass (F2): after due wakeups, the sweep also lists stuck
// RUNNING workflows and redrives the ones with no live River driver.
// Invariant: every non-terminal RUNNING workflow eventually has a valid
// driver or is detected and safely redriven. Detection lives here (the
// delivery side owns retry authority); the runtime stays scheduler-free.
type SweepWorker struct {
	riverqueue.WorkerDefaults[SweepArgs]
	Runtime DurableRuntime
	// EnqueueResume wakes one workflow (host wires river.Enqueue over
	// its client + auth; tests record calls).
	EnqueueResume func(ctx context.Context, tenant, id string) error
	// DriverLive reports whether a live River driver job exists for the
	// workflow (host wires LiveDriverFor; tests stub it). Required:
	// without it the stuck pass cannot run.
	DriverLive func(ctx context.Context, tenant, id string) (bool, error)
	// StuckAfter bounds the stuck scan to workflows untouched longer
	// than this (0 takes DefaultStuckAfter). Scan hygiene only: the
	// driver check is authoritative, so small values are safe.
	StuckAfter time.Duration
	// Now overrides the sweep instant (nil means time.Now).
	Now func() time.Time
}

// Work implements riverqueue.Worker[SweepArgs].
func (w *SweepWorker) Work(ctx context.Context, job *riverqueue.Job[SweepArgs]) error {
	if w.Runtime == nil {
		return riverqueue.JobCancel(fmt.Errorf("river: sweep runtime required"))
	}
	if w.EnqueueResume == nil {
		return riverqueue.JobCancel(fmt.Errorf("river: sweep enqueue required"))
	}
	if w.DriverLive == nil {
		return riverqueue.JobCancel(fmt.Errorf("river: sweep driver check required (stuck pass cannot run blind)"))
	}
	if TenantFromContext(ctx) == "" {
		return riverqueue.JobCancel(fmt.Errorf("river: sweep requires fenced execution (no tenant in context)"))
	}
	limit := job.Args.Limit
	if limit <= 0 {
		limit = DefaultSweepLimit
	}
	if limit > MaxSweepLimit {
		limit = MaxSweepLimit
	}
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	due, err := w.Runtime.DueWakeups(ctx, now(), limit)
	if err != nil {
		return err
	}
	for i := range due {
		if err := w.EnqueueResume(ctx, due[i].Tenant, due[i].ID); err != nil {
			return fmt.Errorf("river: sweep enqueue %s/%s: %w", due[i].Tenant, due[i].ID, err)
		}
	}
	// Recovery pass: redrive stuck RUNNING workflows with no live
	// driver (exhausted/discarded jobs, lost wakeups). Staleness only
	// bounds the scan; the driver check is authoritative, so a legit
	// long turn (live driver) is never disturbed. Duplicates are safe
	// (fenced resumes) and crashes re-detect on the next pass.
	stuckAfter := w.StuckAfter
	if stuckAfter <= 0 {
		stuckAfter = DefaultStuckAfter
	}
	stuck, err := w.Runtime.StuckWorkflows(ctx, now().Add(-stuckAfter), limit)
	if err != nil {
		return err
	}
	for i := range stuck {
		live, err := w.DriverLive(ctx, stuck[i].Tenant, stuck[i].ID)
		if err != nil {
			return fmt.Errorf("river: sweep driver check %s/%s: %w", stuck[i].Tenant, stuck[i].ID, err)
		}
		if !live {
			if err := w.EnqueueResume(ctx, stuck[i].Tenant, stuck[i].ID); err != nil {
				return fmt.Errorf("river: sweep redrive %s/%s: %w", stuck[i].Tenant, stuck[i].ID, err)
			}
		}
	}
	return nil
}

// needsDriver reports whether a stuck workflow lacks a live River driver.
// Live states (available/pending/running/retryable/scheduled — scheduled
// covers snoozed jobs whose time hasn't come) mean a driver exists or is
// coming: skip. Missing rows, discarded, cancelled, and completed jobs
// mean no driver will ever turn this workflow: redrive. Completed is
// defensive (a completed resume with a RUNNING workflow is unreachable
// through Resume's nil paths) but safe: turns are idempotent.
func needsDriver(found bool, state rivertype.JobState) bool {
	if !found {
		return true
	}
	switch state {
	case rivertype.JobStateAvailable,
		rivertype.JobStatePending,
		rivertype.JobStateRunning,
		rivertype.JobStateRetryable,
		rivertype.JobStateScheduled:
		return false
	default:
		// Discarded, cancelled, completed, and any future unknown
		// state: no driver will ever turn this workflow — redrive.
		// Completed is defensive (unreachable through Resume's nil
		// paths) but safe: turns are idempotent.
		return true
	}
}

// jobQuerier is the minimal query surface riverJobStateFor needs
// (*pgxpool.Pool satisfies it structurally; tests substitute a fake).
type jobQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// riverJobStateFor returns the newest resume-job state for a workflow
// (found=false when no resume job was ever inserted). Direct SQL on
// river_job: this package owns River interaction, the schema is pinned
// with River v0.51.2, and only an exact args match avoids window gaps.
func riverJobStateFor(ctx context.Context, q jobQuerier, tenant, id string) (rivertype.JobState, bool, error) {
	var state string
	err := q.QueryRow(ctx, `
SELECT state FROM river_job
WHERE kind = 'durable-resume'
  AND args ->> 'tenant_id' = $1
  AND args ->> 'workflow_id' = $2
ORDER BY id DESC LIMIT 1`, tenant, id).Scan(&state)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("river: driver lookup: %w", err)
	}
	return rivertype.JobState(state), true, nil
}

// LiveDriverFor reports whether a live River driver exists for the
// workflow (host wires it as SweepWorker.DriverLive).
func LiveDriverFor(pool *pgxpool.Pool) func(ctx context.Context, tenant, id string) (bool, error) {
	return func(ctx context.Context, tenant, id string) (bool, error) {
		state, found, err := riverJobStateFor(ctx, pool, tenant, id)
		if err != nil {
			return false, err
		}
		return !needsDriver(found, state), nil
	}
}

// SweepArgsFor builds a sweep args value stamped with the host tenant.
// Exported (and unit-tested) so the periodic constructor's contents
// stay observable without running a River client.
func SweepArgsFor(hostTenant string, limit int) SweepArgs {
	args := SweepArgs{Limit: limit}
	args.SetTenantID(hostTenant)
	return args
}

// SweepPeriodic builds the periodic sweep job: every interval, one
// SweepArgs stamped with the host tenant. Hosts register it in
// Config.Periodic alongside their workers; opts passes queue and
// priority through (nil means River defaults).
func SweepPeriodic(interval time.Duration, hostTenant string, limit int, opts *riverqueue.InsertOpts) (*riverqueue.PeriodicJob, error) {
	if interval <= 0 {
		return nil, fmt.Errorf("river: sweep interval must be positive")
	}
	if strings.TrimSpace(hostTenant) == "" {
		return nil, fmt.Errorf("river: sweep host tenant required")
	}
	return riverqueue.NewPeriodicJob(
		riverqueue.PeriodicInterval(interval),
		func() (riverqueue.JobArgs, *riverqueue.InsertOpts) {
			args := SweepArgsFor(hostTenant, limit)
			if opts == nil {
				return &args, nil
			}
			cp := *opts
			return &args, &cp
		},
		&riverqueue.PeriodicJobOpts{RunOnStart: false},
	), nil
}
