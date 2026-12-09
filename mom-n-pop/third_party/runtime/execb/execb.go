// Package execb is the Miniapp-side Class B host (plan AP1-B1):
// Task contexts bound to the fx driver, Job handler bindings,
// capability bindings, and the River worker. Single-effect slice:
// Task exposes Effect ONLY (Load/Tx arrive with AP1-B step
// journaling); the worker executes at-most-once per logical Job
// with held/terminal redelivery discipline.
package execb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/agglock"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/ids"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/tenantctx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"
	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// installWorkerIdentity attaches the trusted worker identity
// (F-01). Call ONLY after the intake gate verified the tenant
// names a real intake row (or, for triggers, after binding
// verification) — never on raw job strings.
func installWorkerIdentity(ctx context.Context, tenant, principal string) context.Context {
	return tenantctx.Install(ctx, tenant, principal)
}

// TaskHandler is Miniapp Job logic (B1: single Effect site).
type TaskHandler[I any] func(ctx sdk.Task, in I) error

// JobBinding binds a registered Job to its spec + handler.
type JobBinding[I any] struct {
	Ref     sdk.AsyncOperationRef[I]
	Spec    sdk.Spec[I]
	Handler TaskHandler[I]
}

// boundCapability is a type-erased capability implementation +
// its declaration (bound by the host, checked per call).
type boundCapability struct {
	decl      sdk.CapabilityDeclaration
	call      func(ctx context.Context, conn *fx.Conn, req any, id sdk.EffectID) (any, error)
	reconcile func(ctx context.Context, conn *fx.Conn, req any, id sdk.EffectID) (any, sdk.Outcome, error)
	classify  func(err error) sdk.Outcome
}

// boundHandler is a type-erased Job handler. decode re-inflates
// the JSON round-tripped River input back into the handler's
// typed input (built generically at Bind time — business code
// never sees map[string]any).
type boundHandler struct {
	spec    anySpec
	decode  func(json.RawMessage) (any, error)
	handler func(ctx sdk.Task, in any) error
}

type anySpec struct {
	permission string
	version    int
	keyOf      func(any) (string, error)
	keyedBy    func(any) (sdk.Aggregate, error) // nil when unkeyed
	uses       []sdk.CapabilityRef
	// inputShape is the deployed input wireschema (F-04:
	// compared vs the Start-recorded shape before decoding).
	inputShape wireschema.Schema
}

// Host wires Jobs + capabilities to the fx driver (River worker
// entry + direct invocation for tests). pol is the validated
// runtime profile (verb bounds/timeouts); k6 fences steps;
// commander (optional) enables same-tx Start from Task
// transactions (nil ⇒ Start panics loudly — no delivery).
type Host struct {
	fx            *fx.Driver
	pool          *pgxpool.Pool
	pol           policy.Profile
	k6            idempotency.Store
	commander     *execa.Executor
	conns         map[string]*fx.Conn // capability ID → bound transport
	caps          map[string]boundCapability
	readCaps      map[string]readCapability
	ops           map[string]boundHandler
	uses          map[string][]sdk.CapabilityRef // op → allowlist (from spec)
	declOf        map[string]sdk.CapabilityDeclaration
	triggers      map[string]triggerBinding
	triggerInputs map[string]func(occurrence string) (any, error)
	batches       map[string]boundBatch
	sourceConns   map[string]sourceConnFactory
	// flowsMu serializes the bind registry (M-15 flow maps;
	// NF-03 extends it to the signals map): bind/define
	// (wire-up) race worker-path reads (resolve/version
	// probes/delivery/signal lookup) without it, and the
	// forced-mark pair check needs bind-atomicity. Binds need
	// no other lock discipline — registry helpers own every
	// UNLOCKED access (never touch the maps directly outside
	// them; never call a helper while holding flowsMu — Go
	// RWMutex self-deadlocks); code under a held write lock
	// uses direct map access.
	flowsMu      sync.RWMutex
	flowVersions map[string]map[int]boundFlow
	definedFlows map[string]bool
	signals      map[string]map[string]*boundSignal
	grants       *fx.GrantStore
	river        *river.Client[pgx.Tx]
	flowrt       *tdurable.Runtime
	flowstore    FlowStore
	flowaudit    audit.Sink
}

// NewHost builds the host (policy validated — R12 everywhere).
func NewHost(driver *fx.Driver, pool *pgxpool.Pool, k6 idempotency.Store, pol policy.Profile) (*Host, error) {
	if driver == nil || pool == nil || k6 == nil {
		return nil, fmt.Errorf("execb: driver, pool, and k6 store required")
	}
	if err := pol.Validate(); err != nil {
		return nil, fmt.Errorf("execb: %w", err)
	}
	return &Host{fx: driver, pool: pool, pol: pol, k6: k6,
		conns: map[string]*fx.Conn{}, caps: map[string]boundCapability{},
		readCaps: map[string]readCapability{},
		ops:      map[string]boundHandler{}, uses: map[string][]sdk.CapabilityRef{},
		declOf:        map[string]sdk.CapabilityDeclaration{},
		triggers:      map[string]triggerBinding{},
		triggerInputs: map[string]func(occurrence string) (any, error){},
		batches:       map[string]boundBatch{},
		sourceConns:   map[string]sourceConnFactory{},
		flowVersions:  map[string]map[int]boundFlow{},
		definedFlows:  map[string]bool{},
		signals:       map[string]map[string]*boundSignal{}}, nil
}

// BindCommander enables Start from Task transactions (same
// delivery semantics as Command Start, same-tx for B targets).
func (h *Host) BindCommander(e *execa.Executor) {
	h.commander = e
}

// BindRiverClient enables Deliver from Task/Run transactions
// (the client is transport for the atomic resume enqueue —
// River's delivery authority, not a second one; nil leaves
// Tx writers delivery-unbound — Deliver panics loudly).
func (h *Host) BindRiverClient(c *river.Client[pgx.Tx]) {
	h.river = c
}

// BindCapability registers a capability implementation with its
// declaration (fail-fast on declaration violations).
func BindCapability[Req, Resp any](h *Host, cap sdk.Capability[Req, Resp], decl sdk.CapabilityDeclaration, conn *fx.Conn) error {
	if h == nil || cap == nil || conn == nil {
		return fmt.Errorf("execb: host, capability, and connection required")
	}
	if err := ValidateDeclaration(decl); err != nil {
		return err
	}
	id := cap.Ref().ID
	if id == "" {
		return fmt.Errorf("execb: capability needs an ID")
	}
	// F-04: bind-time Resp truth for erased replay comparisons.
	rshape, serr := wireschema.Of(reflect.TypeOf((*Resp)(nil)).Elem())
	if serr != nil {
		return fmt.Errorf("execb: response shape for %q: %v", id, serr)
	}
	h.fx.BindCapResp(id, rshape)
	h.caps[id] = boundCapability{
		decl: decl,
		call: func(ctx context.Context, c *fx.Conn, req any, eid sdk.EffectID) (any, error) {
			typed, ok := req.(Req)
			if !ok {
				return nil, fmt.Errorf("execb: request type mismatch for %q", id)
			}
			return cap.Call(ctx, c, typed, eid)
		},
		reconcile: func(ctx context.Context, c *fx.Conn, req any, eid sdk.EffectID) (any, sdk.Outcome, error) {
			typed, ok := req.(Req)
			if !ok {
				return nil, sdk.OutcomeUnknown, fmt.Errorf("execb: request type mismatch for %q", id)
			}
			return cap.Reconcile(ctx, c, typed, eid)
		},
		classify: cap.Classify,
	}
	h.conns[id] = conn
	h.declOf[id] = decl
	return nil
}

// ValidateDeclaration enforces v3 §11.1–11.3 declaration rules
// (fail-fast at host wiring, never at call time).
func ValidateDeclaration(d sdk.CapabilityDeclaration) error {
	if d.Name == "" {
		return fmt.Errorf("execb: declaration needs a name")
	}
	if err := fx.ValidateLimits(d.Limits); err != nil {
		return fmt.Errorf("execb: %q: %w", d.Name, err)
	}
	switch d.Kind {
	case sdk.CapabilityMutatingEffect:
		switch d.Idempotency.Mode {
		case sdk.ProviderHonorsEffectID:
			if d.Idempotency.Scope == "" {
				return fmt.Errorf("execb: %q: idempotency scope required", d.Name)
			}
			switch d.Idempotency.Retention.Kind {
			case sdk.RetentionFinite:
				if d.Idempotency.Retention.Window <= 0 {
					return fmt.Errorf("execb: %q: finite retention needs a window", d.Name)
				}
			case sdk.RetentionNeverExpires:
			default:
				return fmt.Errorf("execb: %q: retention kind required", d.Name)
			}
		case sdk.NoProviderIdempotency:
			if d.Idempotency.Retention.Kind != sdk.RetentionNotApplicable {
				return fmt.Errorf("execb: %q: retention must be N/A without provider idempotency", d.Name)
			}
		default:
			return fmt.Errorf("execb: %q: idempotency mode required", d.Name)
		}
	case sdk.CapabilityReadOnly:
		if d.Idempotency.Mode != sdk.IdempotencyNotApplicable ||
			d.Idempotency.Retention.Kind != sdk.RetentionNotApplicable {
			return fmt.Errorf("execb: %q: read-only requires N/A idempotency", d.Name)
		}
	default:
		return fmt.Errorf("execb: %q: capability kind required", d.Name)
	}
	return nil
}

// BindJob registers a Job handler (fail-fast on spec mismatch).
func BindJob[I any](h *Host, app *sdk.App, op JobBinding[I]) error {
	if h == nil {
		return fmt.Errorf("execb: host required")
	}
	if op.Ref == nil || op.Handler == nil {
		return fmt.Errorf("execb: ref and handler required")
	}
	name := op.Ref.Name()
	found := false
	for _, r := range app.Operations() {
		if r.Name == name {
			found = true
			if r.Kind != sdk.OpJob {
				return fmt.Errorf("execb: %q is %s, not Job", name, r.Kind)
			}
			if r.Permission != op.Spec.Permission {
				return fmt.Errorf("execb: permission mismatch for %q", name)
			}
		}
	}
	if !found {
		return fmt.Errorf("execb: unregistered Job %q", name)
	}
	if op.Spec.LogicalKey == nil {
		return fmt.Errorf("execb: Job %q without LogicalKey", name)
	}
	lk := op.Spec.LogicalKey
	inShape, serr := wireschema.Of(reflect.TypeOf((*I)(nil)).Elem())
	if serr != nil {
		return fmt.Errorf("execb: input shape for %q: %v", name, serr)
	}
	h.ops[name] = boundHandler{
		decode: func(raw json.RawMessage) (any, error) {
			var v I
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, err
			}
			return v, nil
		},
		spec: anySpec{permission: op.Spec.Permission, version: op.Spec.Version, inputShape: inShape,
			keyOf: func(in any) (string, error) {
				typed, ok := in.(I)
				if !ok {
					return "", fmt.Errorf("execb: input type mismatch for %q", name)
				}
				k := lk(typed)
				if k == "" {
					return "", fmt.Errorf("execb: empty LogicalKey for %q", name)
				}
				return k, nil
			},
			keyedBy: keyedByOf[I](name, op.Spec.KeyedBy),
			uses:    op.Spec.Uses},
		handler: func(ctx sdk.Task, in any) error {
			typed, ok := in.(I)
			if !ok {
				return fmt.Errorf("execb: input type mismatch for %q", name)
			}
			return op.Handler(ctx, typed)
		},
	}
	h.uses[name] = op.Spec.Uses
	return nil
}

// keyedByOf erases an optional KeyedBy func (nil stays nil).
func keyedByOf[I any](name string, kb func(I) sdk.Aggregate) func(any) (sdk.Aggregate, error) {
	if kb == nil {
		return nil
	}
	return func(in any) (sdk.Aggregate, error) {
		typed, ok := in.(I)
		if !ok {
			return sdk.Aggregate{}, fmt.Errorf("execb: input type mismatch for %q", name)
		}
		return kb(typed), nil
	}
}

// Invoke runs one Job locally (worker entry + tests): resolves the
// binding, builds the bound Task, and runs the handler. Tenant/
// principal/authority arrive per invocation (worker: from the
// intake row; tests: explicit).
func (h *Host) Invoke(ctx context.Context, op, tenant, principal string, perm authz.Permission, in any) error {
	// F-01: the explicit tenant/principal are the trusted
	// invocation identity (worker: from the verified intake row;
	// tests: explicit). Refuse on ambient mismatch (confused
	// deputy), then install for downstream checks.
	if _, verr := tenantctx.VerifyInstall(ctx, tenant); verr != nil {
		return fmt.Errorf("execb: invoke identity refused: %w", verr)
	}
	ctx = tenantctx.Install(ctx, tenant, principal)
	b, ok := h.ops[op]
	if !ok {
		return fmt.Errorf("execb: no handler bound for %q", op)
	}
	key, err := b.spec.keyOf(in)
	if err != nil {
		return err
	}
	task := sdk.NewTaskCtx(ctx, tenant, principal, sdk.TaskHooks{
		Effect: func(site string, ref sdk.CapabilityRef, rin any) (any, error) {
			return h.effect(ctx, op, tenant, principal, perm, b, key, nil, site, ref, rin)
		},
		Load: func(site string, fn any) ([]byte, error) {
			return h.loadVerb(ctx, tenant, op, key, site, nil, fn)
		},
		Tx: func(site string, fn any) ([]byte, error) {
			return h.txVerb(ctx, tenant, principal, op, key, site, nil, fn)
		},
	})
	// Aggregate serialization (v3 §4.6, per-delivery scope): the
	// aggregate lock rides its own holder tx around the handler
	// run (released on commit/rollback — parks release by
	// construction; xact locks cannot span redeliveries, so
	// per-delivery is FORCED, not chosen — see ap1-bmark-v1.log).
	if b.spec.keyedBy != nil {
		agg, aerr := b.spec.keyedBy(in)
		if aerr != nil {
			return aerr
		}
		return h.invokeLocked(ctx, tenant, agg, task, b, in)
	}
	return b.handler(task, in)
}

// invokeLocked runs one handler delivery under the aggregate lock.
func (h *Host) invokeLocked(ctx context.Context, tenant string, agg sdk.Aggregate, task sdk.Task, b boundHandler, in any) error {
	if agg.Type == "" || agg.ID == "" {
		return fmt.Errorf("execb: empty aggregate")
	}
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	if err := agglock.Lock(ctx, tx, tenant, agg.Type, agg.ID); err != nil {
		return err
	}
	if err := b.handler(task, in); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	committed = true
	return nil
}

// effect executes one Effect call: job key from the JOB input
// (captured, typed), provider request from the EFFECT input.
// The two types differ in general — never derive one from the other.
func (h *Host) effect(ctx context.Context, op, tenant, principal string, perm authz.Permission, b boundHandler, key string, recordID *string, site string, ref sdk.CapabilityRef, effectIn any) (any, error) {
	bc, ok := h.caps[ref.ID]
	if !ok {
		return nil, fmt.Errorf("fx: capability %q not bound (fail-closed)", ref.ID)
	}
	effectID := ids.EffectID(tenant, op, key, site, recordID)
	conn := h.conns[ref.ID]
	out, err := fx.Execute(ctx, h.fx, conn, fx.Call[any, any]{
		Tenant: tenant, Op: op, Key: effectID, Site: site,
		Actor: principal, Perm: perm, Uses: b.spec.uses,
		Cap: erasureCap{bc: bc}, Req: effectIn, Decl: bc.decl,
		CapID: ref.ID,
	})
	return out, err
}

// erasureCap adapts a bound (erased) capability to fx's generic
// Call shape over any/any.
type erasureCap struct {
	bc boundCapability
}

func (e erasureCap) Ref() sdk.CapabilityRef { return sdk.CapabilityRef{ID: e.bc.decl.Name} }
func (e erasureCap) Call(ctx any, conn sdk.Connection, req any, id sdk.EffectID) (any, error) {
	cctx, ok := ctx.(context.Context)
	if !ok {
		return nil, fmt.Errorf("execb: context required")
	}
	c, ok := conn.(*fx.Conn)
	if !ok {
		return nil, fmt.Errorf("execb: foreign connection refused")
	}
	return e.bc.call(cctx, c, req, id)
}
func (e erasureCap) Reconcile(ctx any, conn sdk.Connection, req any, id sdk.EffectID) (any, sdk.Outcome, error) {
	cctx, ok := ctx.(context.Context)
	if !ok {
		return nil, sdk.OutcomeUnknown, fmt.Errorf("execb: context required")
	}
	c, ok := conn.(*fx.Conn)
	if !ok {
		return nil, sdk.OutcomeUnknown, fmt.Errorf("execb: foreign connection refused")
	}
	return e.bc.reconcile(cctx, c, req, id)
}
func (e erasureCap) Classify(err error) sdk.Outcome { return e.bc.classify(err) }

// JobSnooze bounds held-work rechecks. MUST exceed the fx K6
// lease (DefaultLeaseTTL) by a wide margin: a snoozed wake before
// lease lapse just re-holds (correct but noisy); the guard test
// pins the coupling (fails loudly if the lease ever grows near).
const JobSnooze = 30 * time.Second

// VersionHoldSnooze parks version-skewed jobs (v3 §20.7 hold).
const VersionHoldSnooze = 5 * time.Minute

// Worker is the River worker for v3 Jobs (kind miniapp.job).
type Worker struct {
	river.WorkerDefaults[execa.JobArgs]
	host *Host
	pool *pgxpool.Pool
}

// NewWorker builds the River worker (intake checks need pool).
func NewWorker(host *Host, pool *pgxpool.Pool) (*Worker, error) {
	if host == nil || pool == nil {
		return nil, fmt.Errorf("execb: host and pool required")
	}
	return &Worker{host: host, pool: pool}, nil
}

// Work executes one Job: intake-gated, handler-bound, with River
// disposition mapping (nil=ack, snooze=held, cancel=terminal,
// error=transient redelivery).
func (w *Worker) Work(ctx context.Context, job *river.Job[execa.JobArgs]) error {
	args := job.Args
	// Intake gate: Start-created logical executions ONLY. Direct
	// River enqueues (no intake row) are a wiring bug → terminal.
	var fp, initiatedBy string
	var pinned int
	var shape *string
	err := w.pool.QueryRow(ctx, `SELECT fingerprint, initiated_by, callee_version, input_shape
FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		args.Tenant, args.Operation, args.Key).Scan(&fp, &initiatedBy, &pinned, &shape)
	if err != nil {
		return river.JobCancel(fmt.Errorf("execb: no intake for %s/%s (Start-only ingress)", args.Operation, args.Key))
	}
	if fp != args.Fingerprint {
		return river.JobCancel(fmt.Errorf("execb: fingerprint mismatch for %s/%s (forgery or bug)", args.Operation, args.Key))
	}
	// M-06: convergence holds via intake-row existence +
	// River-unique delivery, not a status column (the dead
	// status column is dropped; no second claim mechanism).
	// F-01: install trusted identity AFTER the intake gate (the
	// gate verified args.Tenant names a real intake row, so the
	// installed tenant is anchored, not merely claimed).
	ctx = installWorkerIdentity(ctx, args.Tenant, initiatedBy)
	b, ok := w.host.ops[args.Operation]
	if !ok {
		return river.JobCancel(fmt.Errorf("execb: no handler bound for %q", args.Operation))
	}
	// v3 §20.7: in-flight work is pinned to its Start-time callee
	// version. Skew (deploy changed the handler under a queued
	// job) HOLDS — snooze burns no River attempts and the handler
	// never runs, so work is never silently reinterpreted. The
	// operator aligns the deploy (or migrates) and the held job
	// proceeds on recheck. No auto-migration in AP1 (documented).
	// Distinct duration from JobSnooze: deploy skew resolves on
	// human timescales (recheck rarely), and tests can tell the
	// two holds apart (a version hold must never masquerade as
	// an authorization hold or vice versa).
	if b.spec.version != pinned {
		return river.JobSnooze(VersionHoldSnooze)
	}
	// F-04: same-version input-shape skew HOLDS before decode
	// (deploy-skew semantics — align or migrate; the handler
	// never runs on reinterpreted bytes). NULL shapes
	// grandfather (pre-enforcement rows flow). Silent like the
	// version hold above (durations coincide — same class).
	if hold, _ := inputShapeHold(shape, b.spec.inputShape); hold {
		return river.JobSnooze(VersionHoldSnooze)
	}
	in, err := b.decode(args.Input)
	if err != nil {
		return river.JobCancel(fmt.Errorf("execb: input undecodable: %w", err))
	}
	// Execution authority = the RECORDED initiator (first starter;
	// convergers' authority covered their own Start, recorded in
	// attribution — execution proceeds under ONE recorded identity).
	perm := authz.Permission{Subject: initiatedBy, Object: "op:" + args.Operation, Operation: b.spec.permission}
	switch herr := w.host.Invoke(ctx, args.Operation, args.Tenant, initiatedBy, perm, in); {
	case herr == nil:
		return nil // ack
	default:
		var held *fx.HeldError
		if errors.As(herr, &held) {
			// Held (denied/unresolvable/lease-live): SNOOZE past
			// the fx lease (timed recheck — reconciles may have
			// resolved; revocations need operator + redrive).
			// Never burns River MaxAttempts on unresolvable state.
			return river.JobSnooze(JobSnooze)
		}
		var failed *fx.FailedError
		if errors.As(herr, &failed) {
			// Terminal definite failure: cancel (no retry —
			// K7 budget already spent inside the attempt;
			// operator redrives via AP1-OP with evidence).
			return river.JobCancel(herr)
		}
		var biz *sdk.BusinessError
		if errors.As(herr, &biz) {
			// Definite business failure (handler-marked): cancel.
			// Unwrapped handler errors fall through to transient
			// redelivery (safe default — never lose work on
			// infra blips; bounded by River MaxAttempts).
			return river.JobCancel(herr)
		}
		// Anything else (infra, wiring): transient River redelivery
		// with River backoff (journaled state makes it idempotent).
		return herr
	}
}
