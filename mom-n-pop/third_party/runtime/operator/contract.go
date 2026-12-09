package operator

// ContractCheck + ContractDiff (v3 §15, read-only): declaration
// validation and derived-contract change classification.
// Code-scoped (per §20.9 no tenant isolation requirement — but
// affected-work listing REQUIRES a tenant (fail-closed: no
// platform-wide work enumeration from this API).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/PithomLabs/miniapp-studio/admit"
)

// ContractCheck runs full admission over a Miniapp dir (manifest
// + source) and returns the findings (empty = MATCH).
func (o *Operator) ContractCheck(ctx context.Context, actor, dir string) ([]admit.Finding, error) {
	if err := o.authorize(ctx, actor, "contractcheck"); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "miniapp.json"))
	if err != nil {
		return nil, fmt.Errorf("operator: manifest unreadable: %w", err)
	}
	fs, err := admit.Check(raw, dir)
	if err != nil {
		return nil, err
	}
	o.audit(ctx, "", actor, "contractcheck", "ok", dir,
		map[string]string{"findings": fmt.Sprint(len(fs))})
	return fs, nil
}

// ContractChange is one classified derived-contract delta.
type ContractChange struct {
	Severity string `json:"severity"` // breaking | additive | migration
	Subject  string `json:"subject"`  // op or signal name
	Detail   string `json:"detail"`
}

// ContractDiffResult is the classified diff + affected work.
type ContractDiffResult struct {
	Changes      []ContractChange `json:"changes"`
	AffectedWork []string         `json:"affected_work"` // op/key refs (tenant-scoped)
}

// ContractDiff derives both contracts, classifies every delta,
// and lists affected in-flight work for the trusted tenant.
//
// Classification (breaking/additive/migration):
//   - op/signal removed, permission/key/source/auth/mode
//     changed, site removed, site verb/cap/signal changed,
//     site inserted mid-list (positional shift), same-version
//     changed fingerprint ⟹ BREAKING.
//   - op/signal/site appended (end-only), anything purely new
//     ⟹ ADDITIVE.
//   - version bump (any fingerprint) ⟹ MIGRATION (old
//     executions hold until bound/adopted — compatible, not
//     silent).
func (o *Operator) ContractDiff(ctx context.Context, actor, oldDir, newDir, tenant string) (*ContractDiffResult, error) {
	if err := o.authorize(ctx, actor, "contractdiff"); err != nil {
		return nil, err
	}
	if tenant == "" {
		return nil, fmt.Errorf("operator: contractdiff needs a tenant (no platform-wide work listing)")
	}
	oldC, _, err := admit.DeriveContractFiles(oldDir)
	if err != nil {
		return nil, fmt.Errorf("operator: derive old: %w", err)
	}
	newC, _, err := admit.DeriveContractFiles(newDir)
	if err != nil {
		return nil, fmt.Errorf("operator: derive new: %w", err)
	}
	out := &ContractDiffResult{}
	touched := map[string]bool{}
	oldOps := map[string]admit.DerivedOp{}
	for _, op := range oldC.Operations {
		oldOps[op.Name] = op
	}
	newOps := map[string]admit.DerivedOp{}
	for _, op := range newC.Operations {
		newOps[op.Name] = op
	}
	for name, no := range newOps {
		oo, ok := oldOps[name]
		if !ok {
			out.Changes = append(out.Changes, ContractChange{"additive", name, "operation added"})
			continue
		}
		touched[name] = true
		if no.Permission != oo.Permission {
			out.Changes = append(out.Changes, ContractChange{"breaking", name,
				fmt.Sprintf("permission %q → %q", oo.Permission, no.Permission)})
		}
		// F-04: type-identity swaps are breaking (the runtime
		// holds skewed in-flight work; same-name field edits
		// are the runtime's catch — invisible here by design).
		// Absent prints (old extractions) skip quietly.
		if no.InputType != oo.InputType && no.InputType != "" && oo.InputType != "" {
			out.Changes = append(out.Changes, ContractChange{"breaking", name,
				fmt.Sprintf("input type %q → %q", oo.InputType, no.InputType)})
		}
		if no.ResultType != oo.ResultType && no.ResultType != "" && oo.ResultType != "" {
			out.Changes = append(out.Changes, ContractChange{"breaking", name,
				fmt.Sprintf("result type %q → %q", oo.ResultType, no.ResultType)})
		}
		if no.KeyPrint != oo.KeyPrint && no.KeyPrint != "" && oo.KeyPrint != "" {
			out.Changes = append(out.Changes, ContractChange{"breaking", name, "logical-key derivation changed"})
		}
		if no.SourcePrint != oo.SourcePrint && no.SourcePrint != "" && oo.SourcePrint != "" {
			out.Changes = append(out.Changes, ContractChange{"breaking", name, "batch source changed"})
		}
		if no.Version != oo.Version {
			out.Changes = append(out.Changes, ContractChange{"migration", name,
				fmt.Sprintf("version %d → %d (old executions hold until bound/adopted)", oo.Version, no.Version)})
		}
		out.Changes = append(out.Changes, diffSites(name, oo.Sites, no.Sites)...)
	}
	for name := range oldOps {
		if _, ok := newOps[name]; !ok {
			out.Changes = append(out.Changes, ContractChange{"breaking", name, "operation removed"})
			touched[name] = true
		}
	}
	oldSigs := map[string]admit.DerivedSignal{}
	for _, s := range oldC.Signals {
		oldSigs[s.Name] = s
	}
	newSigs := map[string]admit.DerivedSignal{}
	for _, s := range newC.Signals {
		newSigs[s.Name] = s
	}
	for name, ns := range newSigs {
		os, ok := oldSigs[name]
		if !ok {
			out.Changes = append(out.Changes, ContractChange{"additive", "signal:" + name, "signal added"})
			continue
		}
		if ns.Mode != os.Mode && ns.Mode != "" && os.Mode != "" {
			out.Changes = append(out.Changes, ContractChange{"breaking", "signal:" + name,
				fmt.Sprintf("mode %q → %q", os.Mode, ns.Mode)})
		}
		if ns.AuthPrint != os.AuthPrint && ns.AuthPrint != "" && os.AuthPrint != "" {
			out.Changes = append(out.Changes, ContractChange{"breaking", "signal:" + name, "Authorize policy changed"})
		}
		if ns.Expiry != os.Expiry || ns.Bind != os.Bind || ns.Auth != os.Auth {
			out.Changes = append(out.Changes, ContractChange{"breaking", "signal:" + name, "declaration shape changed"})
		}
	}
	for name := range oldSigs {
		if _, ok := newSigs[name]; !ok {
			out.Changes = append(out.Changes, ContractChange{"breaking", "signal:" + name, "signal removed"})
		}
	}
	// Same-version fingerprint backstop (F-04; the doc comment
	// always claimed this — now implemented): a fingerprint
	// change with zero classified deltas means drift in a
	// field no rule names yet (class/key-presence/uses/
	// serialization or a future field) with no version bump
	// to disposition it. Breaking, never silent.
	if oldC.Fingerprint() != newC.Fingerprint() && len(out.Changes) == 0 {
		out.Changes = append(out.Changes, ContractChange{"breaking", "*",
			"derived contract changed without version bump (re-declare + bump version)"})
		for name := range newOps {
			touched[name] = true
		}
	}
	// Affected in-flight work (tenant-scoped, non-terminal).
	for name := range touched {
		rows, err := o.pool.Query(ctx, `SELECT i.logical_key FROM miniapp_job_intake i
LEFT JOIN durable_workflows w ON w.tenant_id = i.tenant_id AND w.id = i.logical_key
WHERE i.tenant_id = $1 AND i.operation = $2
AND (w.id IS NULL OR w.status NOT IN ('completed', 'failed', 'canceled'))`, tenant, name)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return nil, err
			}
			out.AffectedWork = append(out.AffectedWork, name+"/"+k)
		}
		rows.Close()
	}
	o.audit(ctx, tenant, actor, "contractdiff", "ok", oldDir+"→"+newDir,
		map[string]string{"changes": fmt.Sprint(len(out.Changes)), "affected": fmt.Sprint(len(out.AffectedWork))})
	return out, nil
}

// diffSites classifies site-list deltas positionally (append at
// end = additive; anything else structural = breaking).
func diffSites(op string, old, new []admit.DerivedSite) []ContractChange {
	var out []ContractChange
	oldIdx := map[string]int{}
	for i, s := range old {
		oldIdx[s.Site] = i
	}
	newIdx := map[string]int{}
	for i, s := range new {
		newIdx[s.Site] = i
	}
	for name, ni := range newIdx {
		oi, ok := oldIdx[name]
		if !ok {
			if ni == len(old) {
				out = append(out, ContractChange{"additive", op, fmt.Sprintf("site %q appended", name)})
			} else {
				out = append(out, ContractChange{"breaking", op,
					fmt.Sprintf("site %q inserted at %d (positional shift)", name, ni)})
			}
			continue
		}
		if oi != ni {
			out = append(out, ContractChange{"breaking", op,
				fmt.Sprintf("site %q moved %d → %d", name, oi, ni)})
		}
		os, ns := old[oi], new[ni]
		if os.Verb != ns.Verb || os.Capability != ns.Capability || os.Signal != ns.Signal {
			out = append(out, ContractChange{"breaking", op,
				fmt.Sprintf("site %q binding changed (%s/%s/%s)", name, ns.Verb, ns.Capability, ns.Signal)})
		}
	}
	for name := range oldIdx {
		if _, ok := newIdx[name]; !ok {
			out = append(out, ContractChange{"breaking", op, fmt.Sprintf("site %q removed", name)})
		}
	}
	return out
}
