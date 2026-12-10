package demo

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"time"

	flowtranslate "github.com/PithomLabs/miniapp-studio/flowtranslate"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	kpgstore "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	"github.com/PithomLabs/miniapp-studio/kernel/retry"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/ingress"
	"github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// demoPrincipal is the single demo actor (v3 authz subject).
// Production resolves tenant/principal from its own auth; the demo
// resolver below is test-shaped on purpose (mom precedent).
const demoPrincipal = "demo-owner"

// flowLeaseTTL paces fenced flow/resume fencing claims. Sized to
// demo turns (ms) with wide headroom — NOT to agent runs: a resume
// that loses a fence race snoozes until lease expiry, so an
// oversized TTL turns sub-second contention into minutes stuck
// (found red at 10m: immediate post-park delivery snoozed the full
// TTL; at 10s it adopts past expiry within seconds). Production
// sizes this to its longest step; crash-mid-flow recovery beyond
// adopt belongs to a dedicated sweeper (the periodic sweep here is
// best-effort: River periodic insertion is leader-gated and may
// not fire in multi-client topologies — see the WP6 card).
const flowLeaseTTL = 10 * time.Second

//go:embed flow.go
var flowSource string

// Host is the bound v3 demo runtime: Class A executor, Class B/C/D
// async host, the demo ingress mux, the plain worker client (Jobs +
// Batches on the default queue), and the fenced flow runner (flow
// starts + durable resumes — fencing required, D-04 topology).
// One Host serves all four classes.
type Host struct {
	Exec  *execa.Executor
	Async *execb.Host
	Mux   *http.ServeMux

	ks      *kpgstore.Store
	river   *riverqueue.Client[pgx.Tx]
	frunner t1river.Runner
	grants  *fx.GrantStore
	started bool
}

// NewHost builds + binds the demo runtime over pool (v3 schema must
// be release-migrated first — callers run migrate.Migrate in setup;
// serve Verifies at boot and refuses stale schema). dsn opens the
// durable kernel stores (k6 markers, journal, receipts — never
// memory: duplicate-delivery proofs must survive restarts).
// notifyURL is the notify-stub origin (required — the ack
// capability binds it; a dead URL fails closed at execution, never
// silently). Workers start via StartWorkers (explicit: tests
// control execution timing; serve starts at boot).
func NewHost(ctx context.Context, pool *pgxpool.Pool, dsn, notifyURL string) (*Host, error) {
	if pool == nil || dsn == "" {
		return nil, fmt.Errorf("demo: pool and dsn required")
	}
	if notifyURL == "" {
		return nil, fmt.Errorf("demo: notify URL required")
	}
	pol := policy.Default()
	if err := pol.Validate(); err != nil {
		return nil, err
	}
	ks, err := kpgstore.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := ks.Migrate(ctx); err != nil {
		ks.Close()
		return nil, err
	}
	grants, err := fx.NewGrantStore(pool)
	if err != nil {
		ks.Close()
		return nil, err
	}
	stores := &minirun.Stores{Idempotency: ks.Idempotency(), Journal: ks.Journal(),
		Receipts: ks.Receipts(), Audit: ks.Sink(), Cursors: ks.Cursors(),
		TickControls: ks.TickControls(), Authz: grants, Atomic: ks, Lifecycle: ks}
	driver, err := fx.NewDriver(stores, pool, grants, policy.Default(), retry.Policy{
		MaxAttempts: 4, InitialBackoff: 10 * time.Millisecond, Multiplier: 2, MaxBackoff: 200 * time.Millisecond,
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	async, err := execb.NewHost(driver, pool, ks.Idempotency(), policy.Default())
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindJob(async, App, execb.JobBinding[AckRequest]{
		Ref: AckRef, Spec: AckSpec, Handler: AckHandler,
	}); err != nil {
		ks.Close()
		return nil, err
	}
	conn, err := fx.NewConn(&http.Client{Timeout: 10 * time.Second}, notifyURL, 1<<20)
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindCapability(async, notifyCap{}, notifyDecl, conn); err != nil {
		ks.Close()
		return nil, err
	}
	// Effect authorization for the Start caller (Command-started
	// Jobs execute AS the demo principal — tenant-bound, mom shape).
	if err := grants.Grant(ctx, seed.DemoTenantID, demoPrincipal, "op:request.acknowledge", "request.acknowledge"); err != nil {
		ks.Close()
		return nil, err
	}
	// Signal-delivery authorization (guarded delivery checks the
	// grant store in-tx — the store must be bound on the host AND
	// carry the delivery grant, else every decide refuses).
	async.BindGrants(grants)
	if err := grants.Grant(ctx, seed.DemoTenantID, demoPrincipal, "op:request.approval", "request.approval-decide"); err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindBatch(async, App, execb.BatchBinding[ImportBatchInput, ImportBatchQuery, SampleRecord]{
		Ref: ImportRef, Spec: ImportSpec, Source: sampleSource{},
		QueryOf: ImportQueryOf, Handler: ImportItemHandler,
	}); err != nil {
		ks.Close()
		return nil, err
	}
	jworker, err := execb.NewWorker(async, pool)
	if err != nil {
		ks.Close()
		return nil, err
	}
	bworker, err := execb.NewBatchWorker(async, pool, stores)
	if err != nil {
		ks.Close()
		return nil, err
	}
	// Resume inserts ride a dedicated never-started client (the
	// runtime needs its EnqueueResume closure before any worker
	// exists — the stub satisfies insert validation; the fenced
	// runner below executes).
	resumeInsertWorkers := riverqueue.NewWorkers()
	riverqueue.AddWorker(resumeInsertWorkers, resumeValidationStub{})
	resumeInsert, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{
		Queues:  map[string]riverqueue.QueueConfig{"default": {MaxWorkers: 1}},
		Workers: resumeInsertWorkers,
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	// Flow runtime (durable store + runtime + facade binding) comes
	// before worker construction: NewFlowWorker requires the
	// runtime bound, and the runtime needs the insert client above
	// (never the execution clients — no cycle).
	dstore, err := durable.NewPGStore(pool)
	if err != nil {
		ks.Close()
		return nil, err
	}
	rt, err := durable.NewRuntime(durable.Config{
		Store: dstore, Claims: ks.Idempotency(), Audit: ks.Sink(),
		Receipts: ks.Receipts(), ClaimTTL: time.Second,
		EnqueueResume: async.EnqueueResumeFor(resumeInsert),
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	async.BindFlowRuntime(rt, dstore, ks.Sink())
	manifest, err := flowManifest()
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindFlow(async, App, execb.FlowBinding[ApprovalInput, ApprovalOutput]{
		Ref: ApprovalRef, Spec: ApprovalSpec, Manifest: manifest, Handler: ApprovalFlowHandler,
	}); err != nil {
		ks.Close()
		return nil, err
	}
	def, err := async.DefinitionFor("request.approval")
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := rt.Register(def); err != nil {
		ks.Close()
		return nil, err
	}
	if err := execb.BindSignal(async, "request.approval", execb.SignalBinding[string]{
		Name: "approval", Mode: sdk.DeliveryOnce,
		Permission: "request.approval-decide", NoExpiry: true,
	}); err != nil {
		ks.Close()
		return nil, err
	}
	fworker, err := execb.NewFlowWorker(async, pool)
	if err != nil {
		ks.Close()
		return nil, err
	}
	workers := riverqueue.NewWorkers()
	riverqueue.AddWorker(workers, jworker)
	riverqueue.AddWorker(workers, bworker)
	// The plain client ALSO registers flow + stub-resume workers:
	// River validates Start/deliver inserts against the bundle. It
	// never EXECUTES them (it fetches the default queue only);
	// the fenced runner below does.
	riverqueue.AddWorker(workers, fworker)
	riverqueue.AddWorker(workers, resumeValidationStub{})
	// One client serves Start (enqueue pre-Start) and Job/Batch
	// execution (post-StartWorkers): no split brain on default.
	river, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{
		Queues:  map[string]riverqueue.QueueConfig{"default": {MaxWorkers: 4}},
		Workers: workers,
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	exec, err := execa.New(execa.Config{
		Pool: pool, Pol: pol, App: App,
		Auth: authz.NewStaticPolicy(demoGrants()), River: river,
		Deliver: func(tx pgx.Tx, tn, princ string) sdk.DeliverHook {
			return async.DeliverHookFor(tx, river, tn, princ)
		},
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execa.BindJob(exec, AckRef, AckSpec); err != nil {
		ks.Close()
		return nil, err
	}
	if err := execa.BindBatch(exec, ImportRef, ImportSpec); err != nil {
		ks.Close()
		return nil, err
	}
	// The sweep redrives stuck workflows (a resume consumed
	// before wait-entry arming would otherwise strand the flow
	// with no further drive — found red, closed by the designed
	// closer, not by client retries). 10s cadence bounds demo
	// convergence; production tunes separately.
	sweep := &t1river.SweepWorker{
		Runtime: rt, EnqueueResume: async.EnqueueResumeFor(resumeInsert),
		DriverLive: t1river.LiveDriverFor(pool), StuckAfter: 5 * time.Second,
	}
	fworkers := riverqueue.NewWorkers()
	riverqueue.AddWorker(fworkers, fworker)
	riverqueue.AddWorker(fworkers, &t1river.ResumeWorker{Runtime: rt})
	riverqueue.AddWorker(fworkers, sweep)
	sweepPeriodic, err := t1river.SweepPeriodic(10*time.Second, seed.DemoTenantID, 100,
		&riverqueue.InsertOpts{Queue: "sweeps"})
	if err != nil {
		ks.Close()
		return nil, err
	}
	frunner, err := t1river.NewRunner(pool, t1river.Config{
		Queues: map[string]riverqueue.QueueConfig{
			execa.QueueFlows:   {MaxWorkers: 2},
			execb.QueueResumes: {MaxWorkers: 2},
			"sweeps":           {MaxWorkers: 1},
		},
		Workers:  fworkers,
		Auth:     auth.CoreTenantAuth{Store: store.New(pool)},
		Claims:   ks.Idempotency(),
		LeaseTTL: flowLeaseTTL,
		Periodic: []*riverqueue.PeriodicJob{sweepPeriodic},
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := execa.BindFlow(exec, ApprovalRef, ApprovalSpec); err != nil {
		ks.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	resolve := func(r *http.Request) (string, string, error) {
		return seed.DemoTenantID, demoPrincipal, nil
	}
	ingress.HandleCommand(mux, "/v1/demo/request.create", exec,
		execa.CommandOp[CreateRequest, ServiceRequest]{Ref: CreateRef, Spec: CreateSpec, Handler: CreateHandler}, resolve)
	ingress.HandleQuery(mux, "/v1/demo/request.get", exec,
		execa.QueryOp[GetRequest, ServiceRequest]{Ref: GetRef, Spec: GetSpec, Handler: GetHandler}, resolve)
	ingress.HandleCommand(mux, "/v1/demo/request.import-start", exec,
		execa.CommandOp[ImportStartInput, ImportStarted]{Ref: ImportStartRef, Spec: ImportStartSpec, Handler: ImportStartHandler}, resolve)
	ingress.HandleCommand(mux, "/v1/demo/request.approval-start", exec,
		execa.CommandOp[ApprovalStartInput, ApprovalStarted]{Ref: ApprovalStartRef, Spec: ApprovalStartSpec, Handler: ApprovalStartHandler}, resolve)
	ingress.HandleCommand(mux, "/v1/demo/request.approval-decide", exec,
		execa.CommandOp[ApprovalDecideInput, ApprovalDecided]{Ref: ApprovalDecideRef, Spec: ApprovalDecideSpec, Handler: ApprovalDecideHandler}, resolve)
	return &Host{Exec: exec, Async: async, Mux: mux, ks: ks, river: river, frunner: frunner, grants: grants}, nil
}

// resumeValidationStub satisfies River insert validation for
// durable-resume jobs on the plain client (which never fetches
// the resumes queue — execution belongs to the fenced runner).
// Unreachable in practice; loud if ever executed.
type resumeValidationStub struct {
	riverqueue.WorkerDefaults[t1river.ResumeArgs]
}

func (resumeValidationStub) Work(ctx context.Context, job *riverqueue.Job[t1river.ResumeArgs]) error {
	return fmt.Errorf("demo: resume executed on the plain client (wiring bug)")
}

// flowManifest extracts this package's approval manifest by
// translating the embedded handler source (same input the
// compiler saw — manifests can never drift from handlers).
func flowManifest() (flowtranslate.Manifest, error) {
	ms, err := flowtranslate.TranslateSource("flow.go", flowSource)
	if err != nil {
		return flowtranslate.Manifest{}, err
	}
	for _, m := range ms {
		if m.Flow == "request.approval" {
			return m, nil
		}
	}
	return flowtranslate.Manifest{}, fmt.Errorf("demo: flow manifest for request.approval not extracted (%d found)", len(ms))
}

// StartWorkers starts execution on both runners (plain: Jobs +
// Batches; fenced: flow starts + durable resumes). Idempotent
// guard: double start refuses loudly instead of double-driving.
func (h *Host) StartWorkers(ctx context.Context) error {
	if h.started {
		return fmt.Errorf("demo: workers already started")
	}
	if err := h.river.Start(ctx); err != nil {
		return err
	}
	if err := h.frunner.Start(ctx); err != nil {
		_ = h.river.Stop(ctx)
		return err
	}
	h.started = true
	return nil
}

// StopWorkers drains execution (in-flight work finishes within ctx).
func (h *Host) StopWorkers(ctx context.Context) error {
	if !h.started {
		return nil
	}
	h.started = false
	if err := h.river.Stop(ctx); err != nil {
		_ = h.frunner.Stop(ctx)
		return err
	}
	return h.frunner.Stop(ctx)
}

// demoGrants covers the demo principal for all demo ops. Start
// authz is distinct from invocation authz: starting an async op
// needs (principal, op:target, "start") on top of the Command's
// own permission (mom precedent).
func demoGrants() []authz.Grant {
	var out []authz.Grant
	for op, perm := range map[string]string{
		"request.create":          "request.create",
		"request.get":             "request.read",
		"request.import-start":    "request.import-start",
		"request.approval-start":  "request.approval-start",
		"request.approval-decide": "request.approval-decide",
	} {
		out = append(out, authz.Grant{Subject: demoPrincipal, Object: "op:" + op, Operation: perm})
	}
	out = append(out,
		authz.Grant{Subject: demoPrincipal, Object: "op:request.acknowledge", Operation: "start"},
		authz.Grant{Subject: demoPrincipal, Object: "op:request.import-samples", Operation: "start"},
		authz.Grant{Subject: demoPrincipal, Object: "op:request.approval", Operation: "start"},
	)
	return out
}

// Close stops workers (10s drain) and releases the kernel store.
func (h *Host) Close() {
	if h == nil {
		return
	}
	if h.started {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = h.StopWorkers(ctx)
	}
	if h.ks != nil {
		h.ks.Close()
	}
}
