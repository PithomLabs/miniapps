package operator

// ListHeld (v3 §15, read-only): held/unresolved work — durable
// HELD rows, stuck turns (RUNNING untouched), uncreated intakes
// (started, no durable row — version-hold suspects + lost
// drivers), expired-unresolved waits, UNKNOWN journaled effects
// (ambiguous outcomes awaiting Resolve with evidence — §19
// visibility rule). Tenant/role scoped; pure reads (no implicit
// mutation — proven by before/after row counts in the battery).

import (
	"context"
	"fmt"
	"time"
)

// HeldItem is one unresolved unit (shapes only — D-OP1).
type HeldItem struct {
	Kind    string `json:"kind"` // held | stuck | uncreated | expired
	Op      string `json:"operation"`
	Key     string `json:"key"`
	Ref     string `json:"ref,omitempty"`
	Since   string `json:"since"`
	Detail  string `json:"detail"`
	Version int    `json:"pinned_version,omitempty"`
}

// ListHeldOptions bounds the scan (operator-paced defaults).
type ListHeldOptions struct {
	// StuckOlderThan bounds stuck-turn lag (default: 5m, the
	// sweep's bound — same definition of stuck, one rule).
	StuckOlderThan time.Duration
	// Limit caps rows per source (default 100).
	Limit int
}

func (o ListHeldOptions) withDefaults() ListHeldOptions {
	if o.StuckOlderThan <= 0 {
		o.StuckOlderThan = 5 * time.Minute
	}
	if o.Limit <= 0 {
		o.Limit = 100
	}
	return o
}

// ListHeld returns tenant-scoped unresolved work (no mutation).
func (o *Operator) ListHeld(ctx context.Context, tenant, actor string, opts ListHeldOptions) ([]HeldItem, error) {
	if err := o.authorize(ctx, actor, "listheld"); err != nil {
		return nil, err
	}
	opts = opts.withDefaults()
	var out []HeldItem
	// 1. Durable HELD rows (effect-failed + explicit holds).
	hrows, err := o.pool.Query(ctx, `SELECT id, kind, updated_at FROM durable_workflows
WHERE tenant_id = $1 AND status = 'held' ORDER BY updated_at LIMIT $2`, tenant, opts.Limit)
	if err != nil {
		return nil, err
	}
	for hrows.Next() {
		var id, kind string
		var at time.Time
		if err := hrows.Scan(&id, &kind, &at); err != nil {
			hrows.Close()
			return nil, err
		}
		out = append(out, HeldItem{Kind: "held", Op: kind, Key: id,
			Ref:    o.refOf(ctx, tenant, kind, id),
			Since:  at.UTC().Format(time.RFC3339),
			Detail: "durable HELD (operator redrives via AP1-OP, never auto-retried)",
		})
	}
	hrows.Close()
	// 2. Stuck turns (system-wide store scan, tenant-filtered in
	// Go — the frozen store offers no tenant param; operator
	// pacing makes the scan acceptable).
	stuck, err := o.t1.StuckWorkflows(ctx, time.Now().Add(-opts.StuckOlderThan), opts.Limit)
	if err != nil {
		return nil, err
	}
	for _, wf := range stuck {
		if wf.Tenant != tenant {
			continue
		}
		out = append(out, HeldItem{Kind: "stuck", Op: wf.Kind, Key: wf.ID,
			Ref:    o.refOf(ctx, tenant, wf.Kind, wf.ID),
			Since:  wf.UpdatedAt.UTC().Format(time.RFC3339),
			Detail: fmt.Sprintf("RUNNING untouched (pointer %d)", wf.NextStep),
		})
	}
	// 3. Uncreated intakes (started, no durable row): version
	// holds (worker snoozing — multi-deploy may serve) or lost
	// drivers (Redrive re-enters).
	urows, err := o.pool.Query(ctx, `SELECT i.operation, i.logical_key, i.callee_version
FROM miniapp_job_intake i LEFT JOIN durable_workflows w
ON w.tenant_id = i.tenant_id AND w.id = i.logical_key
WHERE i.tenant_id = $1 AND w.id IS NULL LIMIT $2`, tenant, opts.Limit)
	if err != nil {
		return nil, err
	}
	for urows.Next() {
		var op, key string
		var pin int
		if err := urows.Scan(&op, &key, &pin); err != nil {
			urows.Close()
			return nil, err
		}
		out = append(out, HeldItem{Kind: "uncreated", Op: op, Key: key,
			Ref: o.refOf(ctx, tenant, op, key), Version: pin,
			Detail: fmt.Sprintf("started, no durable row (pin v%d — version hold or lost driver)", pin),
		})
	}
	urows.Close()
	// 4. Expired-unresolved waits (due + still waiting — the
	// sweep drives them; listed here for visibility).
	erows, err := o.pool.Query(ctx, `SELECT e.operation, e.flow_key, e.signal, e.due
FROM miniapp_wait_expiries e JOIN durable_workflows w
ON w.tenant_id = e.tenant_id AND w.id = e.flow_key
WHERE e.tenant_id = $1 AND e.due <= now() AND w.status = 'waiting' LIMIT $2`,
		tenant, opts.Limit)
	if err != nil {
		return nil, err
	}
	for erows.Next() {
		var op, key, sig string
		var due time.Time
		if err := erows.Scan(&op, &key, &sig, &due); err != nil {
			erows.Close()
			return nil, err
		}
		out = append(out, HeldItem{Kind: "expired", Op: op, Key: key,
			Ref:    o.refOf(ctx, tenant, op, key),
			Since:  due.UTC().Format(time.RFC3339),
			Detail: fmt.Sprintf("signal %q past due, wait unresolved (sweep drives the timeout path)", sig),
		})
	}
	erows.Close()
	// 5. UNKNOWN journaled effects (ambiguous — Resolve owns
	// them; ListHeld makes them visible — §19 rule).
	krows, err := o.pool.Query(ctx, `SELECT namespace, op FROM kernel_effects
WHERE tenant = $1 AND state = 'UNKNOWN' LIMIT $2`, tenant, opts.Limit)
	if err != nil {
		return nil, err
	}
	for krows.Next() {
		var ns, key string
		if err := krows.Scan(&ns, &key); err != nil {
			krows.Close()
			return nil, err
		}
		out = append(out, HeldItem{Kind: "unknown-effect",
			Op: ns, Key: key,
			Detail: "ambiguous effect (Resolve with evidence — never auto-decided)",
		})
	}
	krows.Close()
	o.audit(ctx, tenant, actor, "listheld", "ok", fmt.Sprintf("%d items", len(out)), nil)
	return out, nil
}

// refOf resolves the exec ref (best-effort — "" when absent).
func (o *Operator) refOf(ctx context.Context, tenant, op, key string) string {
	var ref string
	_ = o.pool.QueryRow(ctx, `SELECT exec_ref FROM miniapp_exec_refs
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op, key).Scan(&ref)
	return ref
}
