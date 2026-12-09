package minirun

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
)

// checkEffectEntry validates an effect entry point's inputs uniformly:
// a policy, an attributed actor, a well-formed op, and a positive
// lease (every entry point may need K6 — uniform contract, no
// per-entry guessing).
func checkEffectEntry(spec EffectSpec, policy authz.Policy) error {
	if policy == nil {
		return fmt.Errorf("kernel: effect requires an authz policy (explicit DenyAll if unconfigured)")
	}
	if spec.Actor == "" {
		return fmt.Errorf("kernel: effect actor required (unattributed effects never act)")
	}
	if err := spec.Op.Validate(); err != nil {
		return err
	}
	if spec.Lease <= 0 {
		return fmt.Errorf("kernel: effect lease must be positive")
	}
	return nil
}

// denyEffect audits a denial and returns it (denial evidence joins
// the denial — neither is lost).
func denyEffect(ctx context.Context, s *Stores, spec EffectSpec, err error) error {
	if aerr := emit(ctx, s, spec.Op.Tenant, spec.Actor, "effect.denied", "denied",
		map[string]string{"op": spec.Op.Key}); aerr != nil {
		return errors.Join(err, aerr)
	}
	return err
}

// wrongStateError names the right call for an op in an unexpected
// state (dispatchers guide, never guess).
func wrongStateError(op Key, state, want string) error {
	return fmt.Errorf("kernel: effect %s/%s/%s is %s (use %s)", op.Tenant, op.Namespace, op.Key, state, want)
}

// DoRetry re-opens a FAILED op under fresh authorization: the caller
// asserts no-effect with evidence (idempotency-key proof, provider
// describe, or the reconciliation record DoReconcile persisted).
// Revocation between attempts denies (the policy is read fresh at
// every transition — never cached across calls).
func DoRetry(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, noEffectEvidence string) (Attempt, error) {
	var zero Attempt
	if err := checkEffectEntry(spec, policy); err != nil {
		return zero, err
	}
	if err := authz.Check(ctx, policy, spec.Perm); err != nil {
		return zero, denyEffect(ctx, s, spec, err)
	}
	att, err := s.Journal.Retry(ctx, spec.Op, noEffectEvidence)
	if err != nil {
		return zero, err
	}
	obj := idempotency.ProviderKey(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key)
	if err := emitFull(ctx, s, spec.Op.Tenant, spec.Actor, "effect.retried", "ok",
		map[string]string{"op": spec.Op.Key},
		AuditRef{Object: obj, Provenance: "kernel/minirun"}); err != nil {
		return zero, err
	}
	return att, nil
}

// DoResolve resolves an UNKNOWN op under fresh authorization,
// persisting the reconciler's evidence verbatim (quarantine
// accountability survives resolution).
func DoResolve(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, outcome, evidence string) error {
	if err := checkEffectEntry(spec, policy); err != nil {
		return err
	}
	if err := authz.Check(ctx, policy, spec.Perm); err != nil {
		return denyEffect(ctx, s, spec, err)
	}
	if err := s.Journal.Resolve(ctx, spec.Op, outcome, evidence); err != nil {
		return err
	}
	obj := idempotency.ProviderKey(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key)
	return emitFull(ctx, s, spec.Op.Tenant, spec.Actor, "effect.resolved", "ok",
		map[string]string{"op": spec.Op.Key, "outcome": outcome},
		AuditRef{Object: obj, Provenance: "kernel/minirun"})
}

// DoResume adopts a stale ATTEMPTING execution and decides it under
// fresh authorization (adopt-and-decide with the caller's outcome
// function). Live leases refuse fast (duplicate in flight — redrive
// later); wrong states name the right call.
func DoResume(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, outcomeFn AttemptFunc) error {
	if err := checkEffectEntry(spec, policy); err != nil {
		return err
	}
	if outcomeFn == nil {
		return fmt.Errorf("kernel: resume outcome func required")
	}
	if err := authz.Check(ctx, policy, spec.Perm); err != nil {
		return denyEffect(ctx, s, spec, err)
	}
	eff, err := s.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		return err
	}
	if eff.State != journal.StateAttempting {
		return wrongStateError(spec.Op, eff.State, "DoEffect/DoRetry/DoResolve/DoReconcile")
	}
	return AdoptAndDecide(ctx, s, spec, policy, eff.Attempts, outcomeFn)
}

// ResumeEffect is the state-dispatching resume: PENDING suggests
// DoEffect, FAILED suggests DoRetry, UNKNOWN suggests DoReconcile,
// CONFIRMED is already done (nil — resume is idempotent-safe), and
// ATTEMPTING checks freshness — a live holder refuses explicitly
// ("fresh — owner holds it"), a stale one adopts and decides. The
// freshness pre-check is advisory Go-time (it only errors early);
// the Adopt inside is the authoritative gate.
func ResumeEffect(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, outcomeFn AttemptFunc) error {
	if err := checkEffectEntry(spec, policy); err != nil {
		return err
	}
	if outcomeFn == nil {
		return fmt.Errorf("kernel: resume outcome func required")
	}
	if err := authz.Check(ctx, policy, spec.Perm); err != nil {
		return denyEffect(ctx, s, spec, err)
	}
	eff, err := s.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		return err
	}
	switch eff.State {
	case journal.StateConfirmed:
		return nil
	case journal.StateFailed:
		return wrongStateError(spec.Op, eff.State, "DoRetry with no-effect evidence")
	case journal.StateUnknown:
		return wrongStateError(spec.Op, eff.State, "DoReconcile with provider evidence")
	case journal.StatePending:
		return wrongStateError(spec.Op, eff.State, "DoEffect")
	case journal.StateAttempting:
		// proceed below
	default:
		return fmt.Errorf("kernel: effect in unknown state %q", eff.State)
	}
	kkey := opClaimKey(spec.Op)
	kout, err := s.Idempotency.Lookup(ctx, kkey)
	if err != nil {
		if errors.Is(err, idempotency.ErrNoClaim) {
			return AdoptAndDecide(ctx, s, spec, policy, eff.Attempts, outcomeFn)
		}
		return err
	}
	// Advisory Go-time read (it only errors early — the Adopt
	// inside AdoptAndDecide is the authoritative, DB-time gate).
	if kout.LeaseUntil.After(time.Now()) {
		return fmt.Errorf("kernel: effect %s/%s/%s fresh — owner holds it (redrive later)",
			spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key)
	}
	return AdoptAndDecide(ctx, s, spec, policy, eff.Attempts, outcomeFn)
}

// ReconcileRequest bundles one reconciliation: the provider, its
// declared key support, the exact effect params, and the provider
// evidence transcript.
type ReconcileRequest struct {
	Provider string
	Caps     idempotency.IdempotencyKeys
	Params   map[string]string
	Evidence idempotency.ReconcileEvidence
}

// DoReconcile moves an UNKNOWN op on qualifying evidence ONLY:
// evaluate the RU-R1 standard (pre-check first — garbage never
// touches stores), prove quiescence for absence claims (expiry-gated
// Adopt), persist the record via Resolve (verbatim transcript in
// ResolvedEvidence), and re-open via Retry carrying the record.
// Bare not-found and owner-approval-alone refuse with the op
// remaining UNKNOWN. Returns the reopened attempt.
func DoReconcile(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, req ReconcileRequest) (Attempt, error) {
	var zero Attempt
	if err := checkEffectEntry(spec, policy); err != nil {
		return zero, err
	}
	if err := authz.Check(ctx, policy, spec.Perm); err != nil {
		return zero, denyEffect(ctx, s, spec, err)
	}
	eff, err := s.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		return zero, err
	}
	if eff.State != journal.StateUnknown {
		return zero, wrongStateError(spec.Op, eff.State, "DoEffect/DoRetry/DoResume")
	}
	in := idempotency.ReconcileInput{
		Tenant: spec.Op.Tenant, Namespace: spec.Op.Namespace, Op: spec.Op.Key,
		ProviderCaps: req.Caps, Params: req.Params, CurrentAttempt: eff.Attempts,
	}
	if err := req.Evidence.Precheck(in); err != nil {
		return zero, err
	}
	kkey := opClaimKey(spec.Op)
	if req.Evidence.Type == idempotency.EvidenceAuthoritativeAbsent {
		// Quiescence proof (expiry-gated Adopt): fence advancement
		// + grant expiry, established atomically. A live holder
		// refuses fast (redrive later); a missing fence row
		// bootstraps fresh and proceeds (quiescence by absence —
		// legacy rows predate fencing; the proof lease re-arms
		// for the retry's execution window... note the bounded
		// stuck window below).
		// The adopted outcome is unneeded (quiescence is proven by
		// the Adopt itself); only the error branches matter. Written
		// without a blank assignment: the M4 structural sweep flags
		// every textual discard, error or value.
		if _, err := s.Idempotency.Adopt(ctx, kkey, spec.Lease); err != nil {
			switch {
			case errors.Is(err, idempotency.ErrLeaseHeld):
				return zero, &EffectInProgressError{Op: spec.Op}
			case errors.Is(err, idempotency.ErrNoClaim):
				if _, _, err := s.Idempotency.Claim(ctx, kkey, spec.Lease); err != nil {
					return zero, err
				}
			default:
				return zero, err
			}
		}
		in.FenceAdvanced, in.LeaseExpired = true, true
	}
	record, err := req.Evidence.Evaluate(in)
	if err != nil {
		return zero, err
	}
	// NOTE (bounded stuck window): the proof Adopt re-armed the K6
	// lease, so an IMMEDIATE execution of the reopened attempt
	// conflicts until it lapses (spec.Lease-sized, self-healing via
	// redrive). Operator flows never notice; scripted flows poll
	// past it. The alternative (no proof) skips the plan-mandated
	// quiescence gate — not taken.
	if err := s.Journal.Resolve(ctx, spec.Op, journal.StateFailed, record); err != nil {
		return zero, err
	}
	att, err := s.Journal.Retry(ctx, spec.Op, record)
	if err != nil {
		return zero, err
	}
	obj := idempotency.ProviderKey(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key)
	if err := emitFull(ctx, s, spec.Op.Tenant, spec.Actor, "effect.reconciled", "ok",
		map[string]string{"op": spec.Op.Key},
		AuditRef{
			Object:      obj,
			Correlation: idempotency.Join(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key, "reconcile"),
			Provenance:  "kernel/minirun",
		}); err != nil {
		return zero, err
	}
	return att, nil
}
