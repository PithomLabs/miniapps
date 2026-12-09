package execa

// Transaction-bound Start for Jobs (plan AP1-A-02, v3 §4.5/§9).
// Only Job targets in this unit (Batch/Flow intake lands with
// their hosts); the intake/attribution tables are shared by design.
//
// Convergence protocol (all inside the CALLER's tx — commit ⇒
// job+intake durable together; rollback ⇒ neither visible):
//  1. Resolve callee spec (host-bound via BindJob) + derive callee
//     key + fingerprint.
//  2. Start-authz: K3 check (principal, "op:"+callee, "start") —
//     engine convention v1: the right to INITIATE, distinct from
//     the callee's own Permission (enforced at execution, B1).
//  3. INSERT intake row ON CONFLICT DO NOTHING (the intake PK is
//     the linearization point — no advisory lock, no deadlock:
//     concurrent same-key starters converge by PK atomicity).
//  4. SELECT the row: fingerprint equal ⇒ converge (return the
//     existing exec ref); differ ⇒ ErrConflict (rollback).
//  5. EnqueueTx the River job (unique on tenant/op/key/fingerprint
//     via river:"unique" tags — backstop dedup for the
//     check-then-enqueue race; the backstop can only merge
//     identical logical starts, never conflicting ones, because
//     step 4 already rejected conflicts in-tx).
//  6. INSERT attribution row ON CONFLICT DO NOTHING (same caller
//     retrying the same site re-records nothing).
//
// Rollback interleaving (T1 inserts, T2 converges, T1 rolls back):
// T2's INSERT blocked on T1's uncommitted row, then SUCCEEDS after
// the rollback — T2 becomes the inserter and enqueues. No lost
// continuation in any interleaving (proven by test with injected
// rollback ordering).
//
// B1 WORKER OBLIGATION (recorded, not implemented here): the Job
// worker MUST claim the intake row and no-op when terminal —
// River uniqueness expires after completion, so post-completion
// duplicate starts converge by INTAKE STATUS, not by River dedup.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/ids"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/tenantctx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// JobArgs is the River payload for one v3 Job start. Identity
// fields carry river:"unique" (dedup backstop); Input is opaque
// to River (worker decodes per the callee schema).
type JobArgs struct {
	Tenant      string          `json:"tenant" river:"unique"`
	Operation   string          `json:"operation" river:"unique"`
	Key         string          `json:"key" river:"unique"`
	Fingerprint string          `json:"fingerprint" river:"unique"`
	Input       json.RawMessage `json:"input"`
}

// Kind is the single River kind for v3 Jobs (routing by Operation
// in the B1 worker). Stable across deploys by River contract.
func (JobArgs) Kind() string { return "miniapp.job" }

// BatchArgs is the River payload for one v3 Batch start. Same
// shape as JobArgs (the worker decodes per the callee schema);
// the KIND differs so Batch executions route to the Batch
// worker (RunBatch driver), never the Job worker.
type BatchArgs struct {
	Tenant      string          `json:"tenant" river:"unique"`
	Operation   string          `json:"operation" river:"unique"`
	Key         string          `json:"key" river:"unique"`
	Fingerprint string          `json:"fingerprint" river:"unique"`
	Input       json.RawMessage `json:"input"`
}

// Kind is the single River kind for v3 Batch runs.
func (BatchArgs) Kind() string { return "miniapp.batch" }

// FlowArgs is the River payload for one v3 Flow start/drive. Same
// shape as JobArgs/BatchArgs; the KIND routes to the Flow worker
// (durable Resume driver), never the Job/Batch workers.
type FlowArgs struct {
	t1river.TenantArgs
	Tenant      string          `json:"tenant" river:"unique"`
	Operation   string          `json:"operation" river:"unique"`
	Key         string          `json:"key" river:"unique"`
	Fingerprint string          `json:"fingerprint" river:"unique"`
	Input       json.RawMessage `json:"input"`
}

// Kind is the single River kind for v3 Flow runs.
func (FlowArgs) Kind() string { return "miniapp.flow" }

// jobMaxAttempts is the provisional engine retry bound for v3 Jobs
// (AP1-B1 tunes/confirms; deployment-overridable later).
const jobMaxAttempts = 25

// QueueFlows is the D-start queue (D-04 topology — the fenced D
// client consumes it; B/C kinds stay on the default queue).
const QueueFlows = "flows"

// calleeSpec is a host-bound async Start target (Job, Batch, or
// Flow; type-erased LogicalKey + class for River-kind routing;
// deffp pins the definition fingerprint for flows ("" when the
// binder predates D-04 — intake auto-pins on first sight)).
type calleeSpec struct {
	name    string
	class   sdk.OpKind // OpJob | OpBatch | OpFlow
	perm    string
	version int
	deffp   string
	key     func(any) (string, error)
	// inputShape is the canonical wireschema of the callee
	// input type (F-04: persisted at Start, compared by
	// workers before executing — same-version skew holds).
	inputShape string
}

// BindJob registers a Job as a Start target. The spec SHOULD be
// the same literal passed to sdk.Job; registry + permission +
// LogicalKey presence are re-verified (fail-closed).
func BindJob[I any](e *Executor, ref sdk.AsyncOperationRef[I], spec sdk.Spec[I]) error {
	if e == nil || ref == nil {
		return fmt.Errorf("%w: BindJob needs executor and ref", ErrInternal)
	}
	reg, ok := e.ops[ref.Name()]
	if !ok {
		return fmt.Errorf("%w: unregistered Start target %q", ErrInternal, ref.Name())
	}
	if reg.Kind != sdk.OpJob {
		return fmt.Errorf("%w: Start target %q is %s (BindJob: Job only)", ErrInternal, ref.Name(), reg.Kind)
	}
	if reg.Permission != spec.Permission {
		return fmt.Errorf("%w: permission mismatch for %q", ErrInternal, ref.Name())
	}
	if spec.LogicalKey == nil {
		return fmt.Errorf("%w: Start target %q without LogicalKey", ErrInternal, ref.Name())
	}
	if e.callees == nil {
		e.callees = map[string]calleeSpec{}
	}
	lk := spec.LogicalKey
	inShape, serr := wireschema.Of(reflect.TypeOf((*I)(nil)).Elem())
	if serr != nil {
		return fmt.Errorf("%w: input shape for %q: %v", ErrInternal, ref.Name(), serr)
	}
	e.callees[ref.Name()] = calleeSpec{name: ref.Name(), class: sdk.OpJob, perm: spec.Permission, version: spec.Version,
		inputShape: inShape.Marshal(),
		key: func(in any) (string, error) {
			typed, ok := in.(I)
			if !ok {
				return "", fmt.Errorf("input type mismatch for %q", ref.Name())
			}
			k := lk(typed)
			if k == "" {
				return "", fmt.Errorf("empty LogicalKey for %q", ref.Name())
			}
			return k, nil
		}}
	return nil
}

// BindBatch registers a Batch as a Start target (AP1-C). Same
// re-verification discipline as BindJob; the source is bound
// host-side (execb BindBatch carries the typed source + query,
// like handlers).
func BindBatch[I any](e *Executor, ref sdk.AsyncOperationRef[I], spec sdk.Spec[I]) error {
	if e == nil || ref == nil {
		return fmt.Errorf("%w: BindBatch needs executor and ref", ErrInternal)
	}
	reg, ok := e.ops[ref.Name()]
	if !ok {
		return fmt.Errorf("%w: unregistered Start target %q", ErrInternal, ref.Name())
	}
	if reg.Kind != sdk.OpBatch {
		return fmt.Errorf("%w: Start target %q is %s (BindBatch: Batch only)", ErrInternal, ref.Name(), reg.Kind)
	}
	if reg.Permission != spec.Permission {
		return fmt.Errorf("%w: permission mismatch for %q", ErrInternal, ref.Name())
	}
	if spec.LogicalKey == nil {
		return fmt.Errorf("%w: Start target %q without LogicalKey", ErrInternal, ref.Name())
	}
	if e.callees == nil {
		e.callees = map[string]calleeSpec{}
	}
	lk := spec.LogicalKey
	inShape, serr := wireschema.Of(reflect.TypeOf((*I)(nil)).Elem())
	if serr != nil {
		return fmt.Errorf("%w: input shape for %q: %v", ErrInternal, ref.Name(), serr)
	}
	e.callees[ref.Name()] = calleeSpec{name: ref.Name(), class: sdk.OpBatch, perm: spec.Permission, version: spec.Version,
		inputShape: inShape.Marshal(),
		key: func(in any) (string, error) {
			typed, ok := in.(I)
			if !ok {
				return "", fmt.Errorf("input type mismatch for %q", ref.Name())
			}
			k := lk(typed)
			if k == "" {
				return "", fmt.Errorf("empty LogicalKey for %q", ref.Name())
			}
			return k, nil
		}}
	return nil
}

// BindFlow registers a Flow as a Start target (AP1-D). Same
// re-verification discipline as BindJob/BindBatch (registry +
// permission + LogicalKey + class pin for River-kind routing).
// Prefer BindFlowManifest (pins the definition fingerprint at
// Start); plain BindFlow leaves intake unpinned (auto-pinned on
// first sight — first-driver-wins, then strict).
func BindFlow[I any](e *Executor, ref sdk.AsyncOperationRef[I], spec sdk.Spec[I]) error {
	return bindFlowFp(e, ref, spec, "")
}

// BindFlowManifest registers a Flow Start target with its bound
// manifest fingerprint (D-04 §20.7: recorded at Start; same
// version + changed fingerprint is rejected, never silently
// reinterpreted).
func BindFlowManifest[I any](e *Executor, ref sdk.AsyncOperationRef[I], spec sdk.Spec[I], manifestFp string) error {
	if manifestFp == "" {
		return fmt.Errorf("%w: BindFlowManifest needs the manifest fingerprint", ErrInternal)
	}
	return bindFlowFp(e, ref, spec, manifestFp)
}

func bindFlowFp[I any](e *Executor, ref sdk.AsyncOperationRef[I], spec sdk.Spec[I], deffp string) error {
	if e == nil || ref == nil {
		return fmt.Errorf("%w: BindFlow needs executor and ref", ErrInternal)
	}
	reg, ok := e.ops[ref.Name()]
	if !ok {
		return fmt.Errorf("%w: unregistered Start target %q", ErrInternal, ref.Name())
	}
	if reg.Kind != sdk.OpFlow {
		return fmt.Errorf("%w: Start target %q is %s (BindFlow: Flow only)", ErrInternal, ref.Name(), reg.Kind)
	}
	if reg.Permission != spec.Permission {
		return fmt.Errorf("%w: permission mismatch for %q", ErrInternal, ref.Name())
	}
	if spec.LogicalKey == nil {
		return fmt.Errorf("%w: Start target %q without LogicalKey", ErrInternal, ref.Name())
	}
	if e.callees == nil {
		e.callees = map[string]calleeSpec{}
	}
	lk := spec.LogicalKey
	inShape, serr := wireschema.Of(reflect.TypeOf((*I)(nil)).Elem())
	if serr != nil {
		return fmt.Errorf("%w: input shape for %q: %v", ErrInternal, ref.Name(), serr)
	}
	e.callees[ref.Name()] = calleeSpec{name: ref.Name(), class: sdk.OpFlow, perm: spec.Permission, version: spec.Version,
		deffp: deffp, inputShape: inShape.Marshal(),
		key: func(in any) (string, error) {
			typed, ok := in.(I)
			if !ok {
				return "", fmt.Errorf("input type mismatch for %q", ref.Name())
			}
			k := lk(typed)
			if k == "" {
				return "", fmt.Errorf("empty LogicalKey for %q", ref.Name())
			}
			return k, nil
		}}
	return nil
}

// startExec is the sdk.StarterHook for one invocation: the tenant,
// caller attribution, and executor it closes over.
type startExec struct {
	e         *Executor
	tenant    string
	principal string
	callerOp  string
	callerKey string
}

// StartHook builds the StarterHook for a caller transaction (AP1-B:
// Task-Tx Writers bind this; Command Writers bind it in Invoke).
// Same-tx Start for B targets; C/D targets resolve when their
// hosts land (unbound targets refuse with ErrInternal — never
// silently dropped).
func (e *Executor) StartHook(tenant, principal, callerOp, callerKey string) sdk.StarterHook {
	return &startExec{e: e, tenant: tenant, principal: principal, callerOp: callerOp, callerKey: callerKey}
}

var _ sdk.StarterHook = (*startExec)(nil)

// StartJob implements sdk.StarterHook (v3 §9.2): idempotent start
// by (tenant, callee, calleeKey) with per-source attribution.
func (s *startExec) StartJob(w sdk.Writer, site string, targetName string, in any) (string, error) {
	if s.e.river == nil {
		return "", fmt.Errorf("%w: Start without a bound River client", ErrInternal)
	}
	cal, ok := s.e.callees[targetName]
	if !ok {
		return "", fmt.Errorf("%w: Start target %q not bound (BindJob)", ErrInternal, targetName)
	}
	if site == "" {
		return "", fmt.Errorf("%w: Start requires a site", ErrInternal)
	}
	key, err := cal.key(in)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInternal, err)
	}
	rawIn, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("%w: input not serializable: %v", ErrInternal, err)
	}
	fp := ids.InputFingerprint("op:"+targetName, rawIn)
	ctx := w.Context()
	// F-01: the hook's explicit tenant governs; a present but
	// mismatched ambient tenant denies (confused-deputy guard).
	// Absent ambient identity is installed from the hook (writer
	// contexts built outside executor ingress).
	var verr error
	ctx, verr = tenantctx.VerifyInstall(ctx, s.tenant)
	if verr != nil {
		return "", ErrDenied
	}
	ctx = installIdentity(ctx, s.tenant, s.principal)
	// Caller authority to initiate (v3 §9.2): engine convention v1
	// (principal, "op:"+callee, "start") — distinct from the
	// callee's own Permission (checked at execution, B1).
	if err := authz.Check(ctx, s.e.auth, authz.Permission{
		Subject: s.principal, Object: "op:" + targetName, Operation: "start",
	}); err != nil {
		return "", mapAuthz(err)
	}
	// Unwrap the executor tx (foreign Writers fail closed — a
	// hand-built Writer has no tx to continue in).
	type unwrapper interface{ UnwrapTx() pgx.Tx }
	uw, ok := w.DB().(unwrapper)
	if !ok {
		return "", fmt.Errorf("%w: Start outside an executor transaction", ErrInternal)
	}
	tx := uw.UnwrapTx()
	if tx == nil {
		return "", fmt.Errorf("%w: Start outside an executor transaction", ErrInternal)
	}
	return s.e.startInTx(ctx, tx, startRequest{
		tenant: s.tenant, principal: s.principal,
		callerOp: s.callerOp, callerKey: s.callerKey, site: site,
		sourceKind: "internal",
		sourceID:   ids.InternalSourceIdentity(s.callerOp, s.callerKey, site, nil),
		target:     targetName, key: key, fp: fp, version: cal.version, deffp: cal.deffp, class: cal.class, input: rawIn,
		inputShape: cal.inputShape,
	})
}

// sqlNullIfEmpty stores empty shapes as NULL (grandfathered —
// never an invalid-JSON error).
func sqlNullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// startRequest is one logical Start (writer-bound or detached).
type startRequest struct {
	tenant, principal         string
	callerOp, callerKey, site string
	sourceKind, sourceID      string
	target, key, fp           string
	version                   int
	deffp                     string
	class                     sdk.OpKind
	input                     json.RawMessage
	inputShape                string
}

// startInTx runs intake upsert-converge + enqueue + attribution in
// the caller's tx (shared by Writer Start and detached trigger
// starts — ONE implementation, no semantic fork).
func (e *Executor) startInTx(ctx context.Context, tx pgx.Tx, r startRequest) (string, error) {
	execID := ids.LogicalExecutionID(r.tenant, r.target, r.key)
	invID := ids.StartInvocationID(r.tenant, r.target, r.key, r.sourceKind, r.sourceID)
	// Intake upsert-converge (PK = linearization point).
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_job_intake
(tenant_id, operation, logical_key, fingerprint, initiated_by, callee_version, callee_def_fp,
 input_shape)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT DO NOTHING`, r.tenant, r.target, r.key, r.fp, r.principal, r.version, r.deffp,
		sqlNullIfEmpty(r.inputShape)); err != nil {
		return "", timeoutOr(ctx, err)
	}
	var storedFp string
	if err := tx.QueryRow(ctx, `SELECT fingerprint FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		r.tenant, r.target, r.key).Scan(&storedFp); err != nil {
		return "", timeoutOr(ctx, err)
	}
	if storedFp != r.fp {
		return "", fmt.Errorf("%w: %s/%s", ErrConflict, r.target, r.key)
	}
	// M-06: intake lifecycle is row existence (Start convergence
	// via PK) + River uniqueness + result records — no status
	// transitions ever existed (the dead column is dropped).
	// River-kind routing by callee class (one intake table, two
	// workers; a Batch never routes to the Job worker or vice
	// versa — the class is pinned at Start from the callee bind).
	var insert river.JobArgs
	switch r.class {
	case sdk.OpBatch:
		insert = BatchArgs{Tenant: r.tenant, Operation: r.target, Key: r.key, Fingerprint: r.fp, Input: r.input}
	case sdk.OpFlow:
		// TenantID stamped from the trusted Start path (the D
		// client runs T1's fencing middleware, which cancels
		// unstamped jobs — B/C kinds keep their proven
		// unfenced posture on separate clients).
		insert = FlowArgs{
			TenantArgs: t1river.TenantArgs{TenantID: r.tenant},
			Tenant:     r.tenant, Operation: r.target, Key: r.key,
			Fingerprint: r.fp, Input: r.input,
		}
	default:
		insert = JobArgs{Tenant: r.tenant, Operation: r.target, Key: r.key, Fingerprint: r.fp, Input: r.input}
	}
	opts := &river.InsertOpts{
		MaxAttempts: jobMaxAttempts,
		UniqueOpts:  river.UniqueOpts{ByArgs: true},
	}
	if r.class == sdk.OpFlow {
		// D-04 topology: flow starts ride the flows queue
		// (fenced D client consumes it; the enqueueing client
		// is irrelevant — River queues are table-scoped).
		opts.Queue = QueueFlows
	}
	if _, err := e.river.InsertTx(ctx, tx, insert, opts); err != nil {
		return "", timeoutOr(ctx, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_start_attribution
(invocation_id, tenant_id, callee_operation, callee_key, caller_operation, caller_key, site)
VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`,
		invID, r.tenant, r.target, r.key, r.callerOp, r.callerKey, r.site); err != nil {
		return "", timeoutOr(ctx, err)
	}
	// AP1-D-03: exec-ref resolution row (same tx — the ref
	// resolves iff the Start committed; opaque hash, never parsed).
	if _, err := tx.Exec(ctx, `INSERT INTO miniapp_exec_refs
(exec_ref, tenant_id, operation, logical_key)
VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
		"v1:"+execID, r.tenant, r.target, r.key); err != nil {
		return "", timeoutOr(ctx, err)
	}
	return "v1:" + execID, nil
}

// TriggerSource identifies a non-Writer Start source (schedule or
// webhook trigger). Occurrence is the atomic occurrence identity
// (fire timestamp / delivery ID) — StartDetached namespaces the
// execution key by it (see detachedKey).
type TriggerSource struct {
	Kind       string // "schedule" | "webhook"
	TriggerID  string
	Occurrence string
}

// detachedKey is the execution identity for trigger starts. The
// occurrence DOMINATES: distinct fires are distinct logical
// executions, unconditionally. Replays of one occurrence converge
// (same key, same fingerprint) or conflict (same key, different
// fingerprint → 409). The callee LogicalKey is deliberately NOT
// part of the identity: for triggers the EVENT is the identity
// (two identical webhook deliveries are two events; a retried
// schedule fire is the same event), and business-level dedup is
// the handler's own idempotency concern. The occurrence is hashed,
// never embedded raw: webhook delivery IDs are sender-controlled
// bytes and could otherwise forge key collisions. (Two earlier
// designs failed here: an OccurrenceKey helper let triggers
// silently drop occurrences whenever the callee key ignored the
// marker; prefix-namespacing still let same-occurrence divergent
// payloads spawn silent second executions. Domination closes both.)
func detachedKey(kind, triggerID, occurrence string) string {
	sum := sha256.Sum256([]byte(occurrence))
	return "src:" + kind + ":" + triggerID + ":occh:" + hex.EncodeToString(sum[:16])
}

// StartDetached starts a Job without a caller Writer (trigger fires).
// The trigger principal ("trigger:"+id) is authorized EXACTLY like
// a user principal (K3 start-grant on the callee; revoking the
// grant disables the trigger — uniform, no special trigger authority).
// Own-tx with commit-ambiguity reconcile (v3 §2.1 rule).
func (e *Executor) StartDetached(ctx context.Context, tenant, targetName string, in any, src TriggerSource) (string, error) {
	if e.river == nil {
		return "", fmt.Errorf("%w: Start without a bound River client", ErrInternal)
	}
	cal, ok := e.callees[targetName]
	if !ok {
		return "", fmt.Errorf("%w: Start target %q not bound (BindJob)", ErrInternal, targetName)
	}
	if src.Kind != "schedule" && src.Kind != "webhook" {
		return "", fmt.Errorf("%w: trigger kind %q", ErrInternal, src.Kind)
	}
	if src.TriggerID == "" || src.Occurrence == "" {
		return "", fmt.Errorf("%w: trigger source needs id + occurrence", ErrInternal)
	}
	if strings.ContainsAny(src.TriggerID, ":\x1f") {
		return "", fmt.Errorf("%w: trigger id %q contains a namespace separator", ErrInternal, src.TriggerID)
	}
	// The callee key is derived for VALIDATION (unkeyable input
	// fails closed) but does not enter the identity: the
	// occurrence dominates (see detachedKey).
	if _, err := cal.key(in); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInternal, err)
	}
	key := detachedKey(src.Kind, src.TriggerID, src.Occurrence)
	rawIn, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("%w: input not serializable: %v", ErrInternal, err)
	}
	fp := ids.InputFingerprint("op:"+targetName, rawIn)
	principal := "trigger:" + src.TriggerID
	// F-01: install the explicit trusted tenant before the check
	// (policies scope by ambient identity; detached callers carry
	// no ingress identity of their own). Ambient mismatch refuses
	// (confused deputy) instead of reinterpreting.
	if _, verr := tenantctx.VerifyInstall(ctx, tenant); verr != nil {
		return "", fmt.Errorf("%w: %v", ErrDenied, verr)
	}
	ctx = installIdentity(ctx, tenant, principal)
	if err := authz.Check(ctx, e.auth, authz.Permission{
		Subject: principal, Object: "op:" + targetName, Operation: "start",
	}); err != nil {
		return "", mapAuthz(err)
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return "", timeoutOr(ctx, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	ref, err := e.startInTx(ctx, tx, startRequest{
		tenant: tenant, principal: principal,
		callerOp: "trigger:" + src.TriggerID, callerKey: src.Occurrence,
		site: "trigger:" + src.Kind, sourceKind: src.Kind, sourceID: src.Occurrence,
		target: targetName, key: key, fp: fp, version: cal.version, deffp: cal.deffp, class: cal.class, input: rawIn,
		inputShape: cal.inputShape,
	})
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		// Ambiguous commit: reconcile by intake (same v3 rule as
		// commands — commit-won returns the ref as SUCCESS).
		var stored string
		rerr := e.pool.QueryRow(context.Background(), `SELECT fingerprint FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`, tenant, targetName, key).Scan(&stored)
		if rerr == nil && stored == fp {
			return ref, nil
		}
		return "", timeoutOr(ctx, err)
	}
	committed = true
	return ref, nil
}
