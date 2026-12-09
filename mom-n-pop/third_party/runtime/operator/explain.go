package operator

// Explain (v3 §15, read-only): execution/effect/step/signal/
// timer explanation — provenance, identity, pinned version,
// current authority, last progress. Tenant/role scoped; NEVER
// emits business bytes (counts/shapes only — D-OP1).

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// StepProgress is one step's shape (never its result bytes).
type StepProgress struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Attempts int    `json:"attempts"`
	Bytes    int    `json:"result_bytes"`
}

// JobProgress is one River job's shape (never its args).
type JobProgress struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Queue    string `json:"queue"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	Error    string `json:"error,omitempty"`
}

// Explanation is the full read-only picture (D-OP1 shaped).
type Explanation struct {
	Ref       string `json:"ref"`
	Tenant    string `json:"tenant"`
	Operation string `json:"operation"`
	Key       string `json:"key"`
	Class     string `json:"class"`
	// Provenance (intake truth).
	InitiatedBy string `json:"initiated_by"`
	InputFp     string `json:"input_fingerprint"`
	Version     int    `json:"pinned_version"`
	DefFp       string `json:"def_fingerprint"`
	// Current authority (D rows; empty when not-D).
	WorkflowStatus string     `json:"workflow_status,omitempty"`
	Pointer        int        `json:"pointer,omitempty"`
	WaitChannel    string     `json:"wait_channel,omitempty"`
	WaitTimer      *time.Time `json:"wait_timer,omitempty"`
	Updated        *time.Time `json:"updated_at,omitempty"`
	// Last progress (shapes only).
	Steps     []StepProgress `json:"steps,omitempty"`
	Jobs      []JobProgress  `json:"jobs,omitempty"`
	Signals   map[string]int `json:"unconsumed_signals,omitempty"`
	Expiries  []string       `json:"expiry_signals,omitempty"`
	Adoptions []string       `json:"adoptions,omitempty"`
}

// Explain resolves the locator under the trusted tenant and
// renders the explanation (pure reads — no mutation).
func (o *Operator) Explain(ctx context.Context, tenant, actor, locator string) (*Explanation, error) {
	if err := o.authorize(ctx, actor, "explain"); err != nil {
		return nil, err
	}
	op, key, err := o.target(ctx, tenant, locator)
	if err != nil {
		return nil, err
	}
	ex := &Explanation{Tenant: tenant, Operation: op, Key: key}
	if strings.HasPrefix(locator, "v1:") {
		ex.Ref = locator
	} else if err := o.pool.QueryRow(ctx, `SELECT exec_ref FROM miniapp_exec_refs
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op, key).Scan(&ex.Ref); err != nil {
		ex.Ref = ""
	}
	var fp, by string
	var ver int
	var dfp string
	if err := o.pool.QueryRow(ctx, `SELECT fingerprint, initiated_by, callee_version, callee_def_fp
FROM miniapp_job_intake WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op, key).Scan(&fp, &by, &ver, &dfp); err != nil {
		return nil, fmt.Errorf("operator: intake unreadable: %w", err)
	}
	ex.InputFp, ex.InitiatedBy, ex.Version, ex.DefFp = fp, by, ver, dfp
	// Class: D rows first, then job kinds, else pending-unknown.
	ex.Class = "unknown"
	if wf, err := o.t1.GetWorkflow(ctx, tenant, key); err == nil {
		ex.Class = "D"
		ex.WorkflowStatus = string(wf.Status)
		ex.Pointer = int(wf.NextStep)
		ex.WaitChannel = wf.WaitChan
		if wf.WaitTimer != nil {
			ex.WaitTimer = wf.WaitTimer
		}
		ex.Updated = &wf.UpdatedAt
		steps, err := o.t1.ListSteps(ctx, tenant, key)
		if err != nil {
			return nil, err
		}
		for _, s := range steps {
			ex.Steps = append(ex.Steps, StepProgress{Name: s.Name,
				Status: s.Status, Attempts: s.Attempts, Bytes: len(s.Result)})
		}
		rows, err := o.pool.Query(ctx, `SELECT channel, count(*) FROM durable_signals
WHERE tenant_id = $1 AND workflow_id = $2 AND NOT consumed GROUP BY channel`,
			tenant, key)
		if err != nil {
			return nil, err
		}
		ex.Signals = map[string]int{}
		for rows.Next() {
			var ch string
			var n int
			if err := rows.Scan(&ch, &n); err != nil {
				rows.Close()
				return nil, err
			}
			ex.Signals[ch] = n
		}
		rows.Close()
		erows, err := o.pool.Query(ctx, `SELECT signal FROM miniapp_wait_expiries
WHERE tenant_id = $1 AND operation = $2 AND flow_key = $3`, tenant, op, key)
		if err != nil {
			return nil, err
		}
		for erows.Next() {
			var s string
			if err := erows.Scan(&s); err != nil {
				erows.Close()
				return nil, err
			}
			ex.Expiries = append(ex.Expiries, s)
		}
		erows.Close()
		arows, err := o.pool.Query(ctx, `SELECT from_version, to_version, actor, adopted_at
FROM miniapp_version_adoptions WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3
ORDER BY id`, tenant, op, key)
		if err != nil {
			return nil, err
		}
		for arows.Next() {
			var fv, tv int
			var actor string
			var at time.Time
			if err := arows.Scan(&fv, &tv, &actor, &at); err != nil {
				arows.Close()
				return nil, err
			}
			ex.Adoptions = append(ex.Adoptions,
				fmt.Sprintf("v%d→v%d by %s at %s", fv, tv, actor, at.UTC().Format(time.RFC3339)))
		}
		arows.Close()
	}
	// River jobs for this execution (args matched in JSON —
	// shapes only, args never selected).
	jrows, err := o.pool.Query(ctx, `SELECT id, kind, queue, state, attempt, COALESCE(errors::text, '')
FROM river_job WHERE args->>'tenant' = $1 AND args->>'operation' = $2 AND args->>'key' = $3
ORDER BY id`, tenant, op, key)
	if err != nil {
		return nil, err
	}
	defer jrows.Close()
	for jrows.Next() {
		var j JobProgress
		if err := jrows.Scan(&j.ID, &j.Kind, &j.Queue, &j.State, &j.Attempts, &j.Error); err != nil {
			return nil, err
		}
		ex.Jobs = append(ex.Jobs, j)
		if ex.Class == "unknown" {
			switch j.Kind {
			case "miniapp.job":
				ex.Class = "B(job)"
			case "miniapp.batch":
				ex.Class = "C(batch)"
			case "miniapp.flow":
				ex.Class = "D"
			}
		}
	}
	o.audit(ctx, tenant, actor, "explain", "ok", op+"/"+key, map[string]string{"class": ex.Class})
	return ex, nil
}
