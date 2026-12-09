package operator

// Cancel (v3 §15): cancel eligible execution (reason required —
// attested). D cancels through T1 lifecycle (any non-terminal
// → canceled; in-flight turns stand down at step boundaries).
// B/C cancel the live River job row. Cancel NEVER erases:
// confirmed effects and committed business writes are immutable
// history (lifecycle flip only — proven by the battery).

import (
	"context"
	"fmt"
)

// Cancel cancels one execution (tenant-scoped via target()).
// Terminal executions succeed idempotently (already stopped).
func (o *Operator) Cancel(ctx context.Context, tenant, actor, locator, reason string) error {
	if err := o.authorize(ctx, actor, "cancel"); err != nil {
		return err
	}
	if reason == "" {
		return fmt.Errorf("operator: cancel needs a reason (unattested cancellation refused)")
	}
	op, key, err := o.target(ctx, tenant, locator)
	if err != nil {
		return err
	}
	// D path first (durable row present ⟹ flow).
	if wf, err := o.t1.GetWorkflow(ctx, tenant, key); err == nil {
		if wf.Status.Terminal() {
			o.audit(ctx, tenant, actor, "cancel", "ok", op+"/"+key,
				map[string]string{"note": "already terminal (ensure-semantics)"})
			return nil
		}
		// Definitionless runtime: Cancel touches no defs
		// (supervised CAS + audit — verified by reading).
		if err := o.t1rt.Cancel(ctx, tenant, key, actor); err != nil {
			return fmt.Errorf("operator: cancel: %w", err)
		}
		o.audit(ctx, tenant, actor, "cancel", "ok", op+"/"+key,
			map[string]string{"class": "D", "reason": reason})
		return nil
	}
	// B/C path: cancel the latest live job row (same-row
	// identity — nothing re-enqueued, nothing erased).
	var id int64
	var state string
	err = o.pool.QueryRow(ctx, `SELECT id, state FROM river_job
WHERE args->>'tenant' = $1 AND args->>'operation' = $2 AND args->>'key' = $3
AND kind IN ('miniapp.job', 'miniapp.batch')
ORDER BY id DESC LIMIT 1`, tenant, op, key).Scan(&id, &state)
	if err != nil {
		return fmt.Errorf("operator: cancel refused (no job row for %s/%s)", op, key)
	}
	switch state {
	case "completed", "cancelled", "discarded":
		o.audit(ctx, tenant, actor, "cancel", "ok", op+"/"+key,
			map[string]string{"note": "already " + state + " (ensure-semantics)"})
		return nil
	}
	if _, err := o.river.JobCancel(ctx, id); err != nil {
		return fmt.Errorf("operator: cancel job: %w", err)
	}
	o.audit(ctx, tenant, actor, "cancel", "ok", op+"/"+key,
		map[string]string{"job": fmt.Sprint(id), "from": state, "reason": reason})
	return nil
}
