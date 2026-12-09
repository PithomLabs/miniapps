package minirun

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// Bundle is the opaque Miniapp-facing API (RU-A8): the object
// returned by OpenStores exposes ONLY authorized compositions —
// raw journal/retry/resolve, receipt mutation, pools, transactions,
// and stores are unreachable from Miniapp code by construction.
// Its fields are unexported; its method set is reflect-asserted in
// kerneltest (no Store/pool/tx/client-returning method, ever).
type Bundle struct {
	stores *Stores
}

// OpenStores wraps a store bundle in the opaque API. Wiring (the
// Miniapp composition root, outside handler files) assembles Stores
// from the canonical adapter and hands the Bundle — never Stores —
// to handlers.
func OpenStores(s *Stores) *Bundle {
	if s == nil {
		panic("kernel: OpenStores requires stores")
	}
	return &Bundle{stores: s}
}

// Tick executes one scheduled one-shot under the Bundle's stores
// (same contract as the package-level Tick).
func (b *Bundle) Tick(ctx context.Context, tenant, namespace, tickID, actor string, pol TickPolicy, fn TickFunc) ([]byte, bool, error) {
	return Tick(ctx, b.stores, tenant, namespace, tickID, actor, pol, fn)
}

// RunBatch executes items under the Bundle's stores (same contract
// as the package-level RunBatch).
func (b *Bundle) RunBatch(ctx context.Context, tenant, namespace, batchKey string, items []Item, pol BatchPolicy, actor string, handler BatchFunc) (BatchReport, bool, error) {
	return RunBatch(ctx, b.stores, tenant, namespace, batchKey, items, pol, actor, handler)
}

// RequestTickCancel records tick cancellation (operator-facing, like
// Tick — scalar signature keeps the Bundle method-set assertion green).
func (b *Bundle) RequestTickCancel(ctx context.Context, tenant, namespace, tickID, actor, reason string) error {
	return RequestTickCancel(ctx, b.stores, tenant, namespace, tickID, actor, reason)
}

// CancelBatch records batch cancellation (operator-facing).
func (b *Bundle) CancelBatch(ctx context.Context, tenant, namespace, batchKey, actor, reason string) error {
	return CancelBatch(ctx, b.stores, tenant, namespace, batchKey, actor, reason)
}

// SettleTickCancel converges a recorded tick cancel request
// (operator-facing janitorial — see the package-level contract).
func (b *Bundle) SettleTickCancel(ctx context.Context, tenant, namespace, tickID, actor, reason string) error {
	return SettleTickCancel(ctx, b.stores, tenant, namespace, tickID, actor, reason)
}

// SettleBatchCancel converges a recorded batch cancel request
// (operator-facing janitorial — see the package-level contract).
func (b *Bundle) SettleBatchCancel(ctx context.Context, tenant, namespace, batchKey, actor, reason string) error {
	return SettleBatchCancel(ctx, b.stores, tenant, namespace, batchKey, actor, reason)
}

// DoEffect executes one effectful operation under the Bundle's
// stores (same contract as the package-level DoEffect).
func (b *Bundle) DoEffect(ctx context.Context, spec EffectSpec, attempt AttemptFunc) error {
	return DoEffect(ctx, b.stores, spec, attempt)
}

// DoRetry re-opens a FAILED op under fresh authorization.
func (b *Bundle) DoRetry(ctx context.Context, spec EffectSpec, policy authz.Policy, noEffectEvidence string) (Attempt, error) {
	return DoRetry(ctx, b.stores, spec, policy, noEffectEvidence)
}

// DoResume adopts a stale ATTEMPTING execution and decides it under
// fresh authorization.
func (b *Bundle) DoResume(ctx context.Context, spec EffectSpec, policy authz.Policy, outcomeFn AttemptFunc) error {
	return DoResume(ctx, b.stores, spec, policy, outcomeFn)
}

// DoResolve resolves an UNKNOWN op under fresh authorization.
func (b *Bundle) DoResolve(ctx context.Context, spec EffectSpec, policy authz.Policy, outcome, evidence string) error {
	return DoResolve(ctx, b.stores, spec, policy, outcome, evidence)
}

// DoReconcile moves an UNKNOWN op on qualifying evidence ONLY.
func (b *Bundle) DoReconcile(ctx context.Context, spec EffectSpec, policy authz.Policy, req ReconcileRequest) (Attempt, error) {
	return DoReconcile(ctx, b.stores, spec, policy, req)
}

// ResumeEffect is the state-dispatching resume under fresh
// authorization.
func (b *Bundle) ResumeEffect(ctx context.Context, spec EffectSpec, policy authz.Policy, outcomeFn AttemptFunc) error {
	return ResumeEffect(ctx, b.stores, spec, policy, outcomeFn)
}

// TickResult replays one tick's committed outcome (values only, no
// handles — duplicates read, never re-execute).
func (b *Bundle) TickResult(ctx context.Context, tenant, namespace, tickID string) ([]byte, error) {
	return tickResult(ctx, b.stores, tenant, namespace, tickID)
}

// BatchReport reads one batch's durable report (values only).
func (b *Bundle) BatchReport(ctx context.Context, tenant, namespace, batchKey string) (BatchReport, error) {
	return batchReport(ctx, b.stores, tenant, namespace, batchKey)
}

// EffectOutcome reads one operation's journal record (values only;
// ErrNoEffect when nothing was journaled).
func (b *Bundle) EffectOutcome(ctx context.Context, op Key) (Effect, error) {
	return b.stores.Journal.Lookup(ctx, op)
}

// Close releases Bundle resources. Pools stay owned by their opener
// (pgstore.Store / test constructors) — Close currently releases
// nothing and reserves the lifecycle hook.
func (b *Bundle) Close() error { return nil }

// tickResult replays a tick's committed outcome without executing:
// completed results return bytes, failed ticks return the recorded
// error (cancel-closed ticks replay the typed TickCanceledError),
// unknown keys report ErrNoClaim, in-progress ticks report loudly
// (never a guessed result).
func tickResult(ctx context.Context, s *Stores, tenant, namespace, tickID string) ([]byte, error) {
	key := idempotency.Key{Tenant: tenant, Namespace: namespace, Key: tickID}
	if err := key.Validate(); err != nil {
		return nil, err
	}
	out, err := s.Idempotency.Lookup(ctx, key)
	if err != nil {
		return nil, err
	}
	switch {
	case out.Completed:
		return out.Result, nil
	case out.Failed:
		return nil, failedTickError(ctx, s, TickControlKey{Tenant: tenant, Namespace: namespace, Tick: tickID}, out)
	default:
		return nil, fmt.Errorf("kernel: tick still in progress")
	}
}

// batchReport reads a batch cursor's durable report. First runs
// (no cursor) report ErrNoCursor; canceled batches report the typed
// cancellation (never a zero report masquerading as success).
func batchReport(ctx context.Context, s *Stores, tenant, namespace, batchKey string) (BatchReport, error) {
	var zero BatchReport
	cur, err := s.Cursors.Load(ctx, CursorKey{Tenant: tenant, Namespace: namespace, Batch: batchKey})
	if err != nil {
		return zero, err
	}
	if cur.Status == CursorCanceled || cur.Status == CursorCancelRequested {
		return zero, &BatchCanceledError{Batch: batchKey}
	}
	var rep BatchReport
	if err := json.Unmarshal(cur.Report, &rep); err != nil {
		return zero, fmt.Errorf("kernel: stored batch report unreadable: %w", err)
	}
	if rep.Errors == nil {
		rep.Errors = map[string]string{}
	}
	return rep, nil
}
