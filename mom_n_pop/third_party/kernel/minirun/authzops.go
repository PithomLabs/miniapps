package minirun

import (
	"context"
	"errors"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// Runner K3 operations (D1: enforce at tick/batch entry, re-check at
// every required item/effect boundary). The runner CONSTRUCTS these
// permissions from the call's identity and evaluates Stores.Authz —
// it never infers authorization from a non-empty actor string.
//
// Trust boundary (same as DoEffect): Tick/RunBatch are called by
// trusted Miniapp server code that passes the authenticated
// principal as actor. The runner's job is to EVALUATE the policy
// for (actor, object, operation), not to authenticate the actor.
//
// Check-then-act scope, stated plainly: entry/item/decide checks run
// BEFORE their claim/transition (fail closed, denied actors leave
// zero state). A revocation landing between the check and the write
// is not caught here — that residual window is inherent to the
// opaque K3 Policy interface (userland-owned grant storage cannot
// join the adapter transaction). Durable tick/batch CANCELLATION
// requires that atomicity and goes through authz.TxPolicy
// (ADR-Kernel-0001): the grant check joins the lifecycle/K6 bundle
// transaction. Entry/item/effect paths follow the established
// DoEffect check-then-act precedent, which §10.5 rows 7/8/20
// require; only cancellation requires the transactional policy.
const (
	// OpTickExecute guards starting or continuing one tick (entry +
	// adoption/re-claim rechecks).
	OpTickExecute = "tick.execute"
	// OpBatchExecute guards starting or continuing one batch (entry
	// + per-item rechecks).
	OpBatchExecute = "batch.execute"
	// OpTickCancel guards requesting cancellation of one tick
	// (evaluated in-tx via TxPolicy — never check-then-act).
	OpTickCancel = "tick.cancel"
	// OpBatchCancel guards requesting cancellation of one batch
	// (evaluated in-tx via TxPolicy — never check-then-act).
	OpBatchCancel = "batch.cancel"
)

// TickObject renders one tick's authorization object: the "tick:"
// prefix plus the escaped tenant/namespace/tick identity. The prefix
// keeps tick grants disjoint from batch grants; idempotency.Join
// keeps distinct identities from aliasing (same pin as item claims).
// Over-long identities fail authz.Validate downstream (fail closed —
// unauthorizable, never silently truncated).
func TickObject(tenant, namespace, tickID string) string {
	return "tick:" + idempotency.Join(tenant, namespace, tickID)
}

// BatchObject renders one batch's authorization object (same framing
// rule as TickObject, disjoint "batch:" prefix).
func BatchObject(tenant, namespace, batchKey string) string {
	return "batch:" + idempotency.Join(tenant, namespace, batchKey)
}

// TickPermission builds the entry/adopt permission for one tick call.
func TickPermission(actor, tenant, namespace, tickID string) authz.Permission {
	return authz.Permission{
		Subject:   actor,
		Object:    TickObject(tenant, namespace, tickID),
		Operation: OpTickExecute,
	}
}

// BatchPermission builds the entry/item permission for one batch call.
func BatchPermission(actor, tenant, namespace, batchKey string) authz.Permission {
	return authz.Permission{
		Subject:   actor,
		Object:    BatchObject(tenant, namespace, batchKey),
		Operation: OpBatchExecute,
	}
}

// TickCancelPermission builds the cancellation permission for one
// tick (ADR decision 9): Subject is the authenticated actor passed
// by the trusted server boundary (never caller-controlled data),
// Object reuses the canonical TickObject renderer, Operation is the
// dedicated tick.cancel (disjoint from tick.execute grants).
func TickCancelPermission(actor, tenant, namespace, tickID string) authz.Permission {
	return authz.Permission{
		Subject:   actor,
		Object:    TickObject(tenant, namespace, tickID),
		Operation: OpTickCancel,
	}
}

// BatchCancelPermission builds the cancellation permission for one
// batch (same shape rule as TickCancelPermission).
func BatchCancelPermission(actor, tenant, namespace, batchKey string) authz.Permission {
	return authz.Permission{
		Subject:   actor,
		Object:    BatchObject(tenant, namespace, batchKey),
		Operation: OpBatchCancel,
	}
}

// denyTick audits a tick authorization denial and returns it (denial
// evidence joins the denial — neither is lost, M4 rule). Details
// carry identity only (tick id); no payloads, no secrets.
func denyTick(ctx context.Context, s *Stores, tenant, actor, tickID string, err error) error {
	if aerr := emit(ctx, s, tenant, actor, "tick.denied", "denied",
		map[string]string{"tick": tickID}); aerr != nil {
		return errors.Join(err, aerr)
	}
	return err
}

// denyBatch audits a batch authorization denial and returns it (same
// M4 Join rule as denyTick).
func denyBatch(ctx context.Context, s *Stores, tenant, actor, batchKey string, err error) error {
	if aerr := emit(ctx, s, tenant, actor, "batch.denied", "denied",
		map[string]string{"batch": batchKey}); aerr != nil {
		return errors.Join(err, aerr)
	}
	return err
}
