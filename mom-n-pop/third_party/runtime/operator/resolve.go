package operator

// Resolve (v3 §15): resolve an ambiguous (UNKNOWN) effect with
// evidence. Explicit authority (operator role) + evidence
// reference (non-empty — the kernel refuses vacuous proof) +
// actor attribution + immutable audit record. Cannot fabricate
// proof: only UNKNOWN→CONFIRMED/FAILED transitions exist
// (kernel state machine); anything else refuses with the
// current state named.

import (
	"context"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// ResolveOutcome selects the resolution target (kernel vocabulary).
type ResolveOutcome string

const (
	ResolveConfirmed ResolveOutcome = "CONFIRMED"
	ResolveFailed    ResolveOutcome = "FAILED"
)

// Resolve resolves one UNKNOWN journaled effect (tenant-scoped:
// the key's tenant MUST equal the trusted tenant).
func (o *Operator) Resolve(ctx context.Context, tenant, actor string, key journal.Key, outcome ResolveOutcome, evidence string) error {
	if err := o.authorize(ctx, actor, "resolve"); err != nil {
		return err
	}
	if key.Tenant != tenant {
		o.audit(ctx, tenant, actor, "resolve", "denied", key.Key, map[string]string{"reason": "cross-tenant"})
		return fmt.Errorf("operator: denied (effect belongs to another tenant)")
	}
	if outcome != ResolveConfirmed && outcome != ResolveFailed {
		return fmt.Errorf("operator: outcome %q (want CONFIRMED|FAILED)", outcome)
	}
	// Fresh authorization + evidence persistence + audit flow
	// through the kernel's own Resolve (same authority as
	// execution-time reconciliation — no parallel path).
	spec := minirun.EffectSpec{
		Op:    key,
		Perm:  authz.Permission{Subject: actor, Object: "operator", Operation: "resolve"},
		Actor: actor,
		Lease: time.Minute,
	}
	if err := minirun.DoResolve(ctx, o.stores(), spec, o.auth, string(outcome), evidence); err != nil {
		o.audit(ctx, tenant, actor, "resolve", "refused", key.Key,
			map[string]string{"error": err.Error()})
		return fmt.Errorf("operator: resolve refused: %w", err)
	}
	o.audit(ctx, tenant, actor, "resolve", "ok", key.Key,
		map[string]string{"outcome": string(outcome), "evidence": evidence})
	return nil
}
