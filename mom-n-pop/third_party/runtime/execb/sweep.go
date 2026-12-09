package execb

// Flow sweep + production River topology (AP1-D-04).
//
// TOPOLOGY (D4 decision — the security property is queue
// separation, not just middleware): exactly two client shapes,
// both over the ONE shared river_job table (enqueueing client
// never matters — consumption does):
//   - FENCED D client: queues {flows, resumes}; workers
//     {FlowWorker, t1river.ResumeWorker}; T1 fencing
//     middleware (tenant-stamped jobs only — unstamped
//     cancel; K6 delivery fencing per job). Serves starts
//     (flows queue) + wakes (resumes queue). NEVER consumes
//     default (a D job on default would run unfenced —
//     prevented by construction: every D insert names its
//     queue).
//   - UNFENCED ops client: queues {default, sweep}; workers
//     {JobWorker, BatchWorker, TriggerWorker, SweepWorker};
//     NO middleware (B/C keep their proven unfenced posture;
//     triggers verify tenant against their static bindings;
//     the sweep only reads + unique-enqueues stamped resumes
//     — idempotent, no tenant authority of its own).
// The sweep lives HERE (facade userland), not in T1: T1 is
// frozen, and its DueWakeups/StuckWorkflows seam exists
// precisely for this composition (F2's defined backstop role).
// River remains the ONLY scheduler (the sweep enqueues driver
// jobs; it never executes turns) — D1 holds.
//
// SWEEP (SweepWorker, periodic SweepInterval on the ops
// client): three wake sources, each filtered by LOCAL
// servability (intake pin bound HERE — multi-deploy: the
// deploy holding the version sweeps it; bound-nowhere
// candidates are swept by NOBODY (no burn — OP surfaces them
// via stuck+unservable and the operator binds or adopts)):
//   1. DueWakeups (T1 timers due + stale-signal backstop),
//   2. StuckWorkflows (RUNNING untouched past SweepStuckAfter
//      — crash-orphaned turns; unique-enqueue single-flights
//      the redrive — no explicit driver check needed),
//   3. due wait expiries (facade business deadlines — the
//      hook decides consume-vs-timeout on the wake; every
//      sweep wake RESOLVES (timeout-record or consume), so
//      expired waits never re-park past due — termination by
//      construction).
// Sweeps are read-heavy + write-idempotent (unique resumes):
// N deploys sweeping concurrently is safe (duplicated scans,
// single-flighted wakes). Cadence/threshold/limit are
// provisional numerics (guard-pinned like all engine tunables).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
)

// resumeUniqueOpts single-flights LIVE wakes per workflow
// (ByArgs over tenant+id; ByState EXCLUDES completed —
// completed wakes must never block future wakes (every turn
// needs its own driver); cancelled/discarded are dead (re-wake
// allowed); available/pending/running/scheduled/retryable
// single-flight (a pending wake makes another redundant).
// River REQUIRES the live states present (insert rejects
// otherwise); completed/discarded/cancelled are freely
// excludable. ALL ResumeArgs inserts use this (deliver, sweep,
// T1-enqueue seam) — one rule, no drift.
func resumeUniqueOpts() river.UniqueOpts {
	return river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending,
		rivertype.JobStateRunning, rivertype.JobStateScheduled,
		rivertype.JobStateRetryable,
	}}
}

// D sweep queues (see topology above; flows queue lives with
// FlowArgs in execa — single definition per value).
const (
	QueueResumes = "resumes"
	QueueSweep   = "sweep"
)

// Provisional sweep numerics (guard-pinned; deployment-tuned later).
const (
	// SweepInterval paces the periodic sweep job (expiry-wake
	// latency bound ≈ interval + turn time).
	SweepInterval = 30 * time.Second
	// SweepStuckAfter bounds stuck-turn redrive lag (RUNNING
	// untouched longer than this gets a driver).
	SweepStuckAfter = 5 * time.Minute
	// SweepBatchLimit caps candidates per sweep tick (bounded
	// work per tick; the next tick continues).
	SweepBatchLimit = 100
)

// SweepArgs is the periodic sweep job (system-wide, tenantless
// by design — runs on the UNFENCED client (the fencing
// middleware would cancel unstamped jobs); it only reads +
// unique-enqueues tenant-stamped resumes, which re-fence at
// consumption).
type SweepArgs struct{}

func (SweepArgs) Kind() string { return "miniapp.flow.sweep" }

// SweepPeriodicJob builds the River periodic entry (ops client).
func SweepPeriodicJob(sched river.PeriodicSchedule) *river.PeriodicJob {
	return river.NewPeriodicJob(sched, func() (river.JobArgs, *river.InsertOpts) {
		return SweepArgs{}, &river.InsertOpts{Queue: QueueSweep}
	}, &river.PeriodicJobOpts{ID: "flow-sweep"})
}

// SweepWorker runs one sweep tick (see package doc).
type SweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	host   *Host
	client *river.Client[pgx.Tx]
	now    func() time.Time
}

// NewSweepWorker builds the worker (host for store+versions,
// client for resume enqueue — any client on the shared DB).
func NewSweepWorker(host *Host, client *river.Client[pgx.Tx]) (*SweepWorker, error) {
	if host == nil || client == nil {
		return nil, fmt.Errorf("execb: host and river client required")
	}
	if host.flowrt == nil || host.pool == nil {
		return nil, fmt.Errorf("execb: flow runtime not bound")
	}
	return &SweepWorker{host: host, client: client, now: time.Now}, nil
}

// Work sweeps the three wake sources (errors retry via River;
// periodic ticks make every sweep redundant-safe). M-17: each
// source progresses independently — one source's failure is
// collected, never starves the others; per-resume failures
// likewise collect. Partial ticks report what ran (enqueued
// count + per-source errors); everything retried is idempotent
// (unique resumes converge), and River stays the sole
// scheduling authority (the sweep only enqueues).
func (w *SweepWorker) Work(ctx context.Context, job *river.Job[SweepArgs]) error {
	now := w.now().UTC()
	var errs []error
	type cand struct{ tenant, op, id string }
	seen := map[cand]bool{}
	var cands []cand
	add := func(tenant, op, id string) {
		c := cand{tenant, op, id}
		if !seen[c] {
			seen[c] = true
			cands = append(cands, c)
		}
	}
	if due, err := w.host.flowrt.DueWakeups(ctx, now, SweepBatchLimit); err != nil {
		errs = append(errs, fmt.Errorf("due wakeups: %w", err))
	} else {
		for _, wf := range due {
			add(wf.Tenant, wf.Kind, wf.ID)
		}
	}
	if stuck, err := w.host.flowrt.StuckWorkflows(ctx, now.Add(-SweepStuckAfter), SweepBatchLimit); err != nil {
		errs = append(errs, fmt.Errorf("stuck workflows: %w", err))
	} else {
		for _, wf := range stuck {
			add(wf.Tenant, wf.Kind, wf.ID)
		}
	}
	if exp, err := w.dueExpiries(ctx, now); err != nil {
		errs = append(errs, fmt.Errorf("expiries: %w", err))
	} else {
		for _, e := range exp {
			add(e.tenant, e.op, e.id)
		}
	}
	enqueued := 0
	for _, c := range cands {
		if !w.host.versionServable(ctx, c.op, c.tenant, c.id) {
			continue // another deploy serves (or none — OP surfaces)
		}
		if _, err := w.client.Insert(ctx, &t1river.ResumeArgs{
			TenantArgs: t1river.TenantArgs{TenantID: c.tenant},
			WorkflowID: c.id,
		}, &river.InsertOpts{
			Queue:      QueueResumes,
			UniqueOpts: resumeUniqueOpts(),
		}); err != nil {
			errs = append(errs, fmt.Errorf("resume %s/%s: %w", c.tenant, c.id, err))
			continue
		}
		enqueued++
	}
	if len(errs) > 0 {
		return fmt.Errorf("execb: sweep partial (%d enqueued): %w", enqueued, errors.Join(errs...))
	}
	return nil
}

type expiryCand struct{ tenant, op, id string }

// dueExpiries lists due business deadlines over waiting rows.
func (w *SweepWorker) dueExpiries(ctx context.Context, now time.Time) ([]expiryCand, error) {
	rows, err := w.host.pool.Query(ctx, `SELECT e.tenant_id, e.operation, e.flow_key
FROM miniapp_wait_expiries e
JOIN durable_workflows w ON w.tenant_id = e.tenant_id AND w.id = e.flow_key
WHERE e.due <= $1 AND w.status = 'waiting'
LIMIT $2`, now, SweepBatchLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []expiryCand
	for rows.Next() {
		var c expiryCand
		if err := rows.Scan(&c.tenant, &c.op, &c.id); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// versionServable probes local servability WITHOUT side effects
// (read-only — scanners never pin; resolvePinned pins on turns).
func (h *Host) versionServable(ctx context.Context, op, tenant, id string) bool {
	var pin int
	if err := h.pool.QueryRow(ctx, `SELECT callee_version FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op, id).Scan(&pin); err != nil {
		return false
	}
	_, ok := h.flowVersion(op, pin)
	return ok
}
