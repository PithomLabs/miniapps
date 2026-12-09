package operator

// Redrive (v3 §15): re-enter eligible work. Reuses identity
// (LogicalKey, StepID, EffectID — redrive NEVER manufactures
// replacements): D re-enters via a fresh wake for the SAME
// workflow row; B/C retry the SAME River job row (same args).
// Cannot bypass UNKNOWN: redrive routes ONLY through normal
// enqueue — there are no force/skip flags in this API, so
// reconciliation gates (journal UNKNOWN, fences, cursors)
// apply exactly as on any other turn. Terminal work refuses;
// live work succeeds idempotently (ensure-semantics).

import (
	"context"
	"fmt"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
)

// resumeQueue is the D wake queue (mirrors the facade topology
// const — pinned equal by TestOperatorTopologyPins; local copy
// keeps operator hostless (no execb edge in production code)).
const resumeQueue = "resumes"

// Redrive re-enters one execution (tenant-scoped via target()).
func (o *Operator) Redrive(ctx context.Context, tenant, actor, locator string) error {
	if err := o.authorize(ctx, actor, "redrive"); err != nil {
		return err
	}
	op, key, err := o.target(ctx, tenant, locator)
	if err != nil {
		return err
	}
	// D path: durable row present ⟹ flow redrive (unhold when
	// held, then wake — same wake any delivery/sweep sends).
	if wf, err := o.t1.GetWorkflow(ctx, tenant, key); err == nil {
		return o.redriveFlow(ctx, tenant, actor, op, key, wf)
	}
	// B/C path: latest River job row for (op, key).
	return o.redriveJob(ctx, tenant, actor, op, key)
}

// redriveFlow wakes one flow (held rows unhold first — pure
// unhold, no pin move (that's AdoptVersion's job, in-process)).
func (o *Operator) redriveFlow(ctx context.Context, tenant, actor, op, key string, wf tdurable.Workflow) error {
	if wf.Status.Terminal() {
		return fmt.Errorf("operator: redrive refused (%s is terminal)", wf.Status)
	}
	if wf.Status == tdurable.StatusHeld {
		// Unhold = held→pending under the SAME row version
		// (store-level: no defs needed — the row version is
		// the facade protocol, unchanged by redrive).
		if err := o.t1.AdoptVersion(ctx, tenant, key, wf.Version); err != nil {
			o.audit(ctx, tenant, actor, "redrive", "refused", op+"/"+key,
				map[string]string{"error": err.Error()})
			return fmt.Errorf("operator: redrive unhold: %w", err)
		}
	}
	if _, err := o.river.Insert(ctx, &t1river.ResumeArgs{
		TenantArgs: t1river.TenantArgs{TenantID: tenant},
		WorkflowID: key,
	}, &river.InsertOpts{
		Queue:      resumeQueue,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: liveStates()},
	}); err != nil {
		return fmt.Errorf("operator: redrive enqueue: %w", err)
	}
	o.audit(ctx, tenant, actor, "redrive", "ok", op+"/"+key, map[string]string{"class": "D"})
	return nil
}

// redriveJob retries the latest River job row for one B/C
// execution (same row ⟹ same args ⟹ same LogicalKey/StepID/
// EffectID — identity reuse is structural, not hoped).
func (o *Operator) redriveJob(ctx context.Context, tenant, actor, op, key string) error {
	var id int64
	var kind, state string
	err := o.pool.QueryRow(ctx, `SELECT id, kind, state FROM river_job
WHERE args->>'tenant' = $1 AND args->>'operation' = $2 AND args->>'key' = $3
AND kind IN ('miniapp.job', 'miniapp.batch')
ORDER BY id DESC LIMIT 1`, tenant, op, key).Scan(&id, &kind, &state)
	if err != nil {
		return fmt.Errorf("operator: redrive refused (no job row for %s/%s — input unrecoverable; re-Start instead)", op, key)
	}
	switch state {
	case "completed":
		return fmt.Errorf("operator: redrive refused (already completed)")
	case "available", "pending", "running", "retryable", "scheduled":
		o.audit(ctx, tenant, actor, "redrive", "ok", op+"/"+key,
			map[string]string{"note": "already live (ensure-semantics)", "job": fmt.Sprint(id)})
		return nil // live driver exists — nothing to do
	}
	if _, err := o.river.JobRetry(ctx, id); err != nil {
		return fmt.Errorf("operator: redrive retry: %w", err)
	}
	o.audit(ctx, tenant, actor, "redrive", "ok", op+"/"+key,
		map[string]string{"job": fmt.Sprint(id), "from": state})
	return nil
}

// liveStates single-flights live wakes (same rule as the D
// sweep — completed never blocks future turns; pinned by
// TestOperatorTopologyPins).
func liveStates() []rivertype.JobState {
	return []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending,
		rivertype.JobStateRunning, rivertype.JobStateScheduled,
		rivertype.JobStateRetryable,
	}
}
