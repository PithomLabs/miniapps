package demo

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	kpgstore "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	"github.com/PithomLabs/miniapp-studio/kernel/retry"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/ingress"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"
	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// demoPrincipal is the single demo actor (v3 authz subject).
// Production resolves tenant/principal from its own auth; the demo
// resolver below is test-shaped on purpose (mom precedent).
const demoPrincipal = "demo-owner"

// Host is the bound v3 demo runtime: Class A executor, Class B/C/D
// async host, the demo ingress mux, and the v3 worker client (Job
// execution from WP4; Batch/Flow workers join in WP5/WP6). One Host
// serves all four classes.
type Host struct {
	Exec  *execa.Executor
	Async *execb.Host
	Mux   *http.ServeMux

	ks      *kpgstore.Store
	river   *riverqueue.Client[pgx.Tx]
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
	workers := riverqueue.NewWorkers()
	riverqueue.AddWorker(workers, jworker)
	riverqueue.AddWorker(workers, bworker)
	// One client serves Start (enqueue pre-Start) and execution
	// (post-StartWorkers): no second client, no split brain.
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
	return &Host{Exec: exec, Async: async, Mux: mux, ks: ks, river: river, grants: grants}, nil
}

// StartWorkers starts Job execution (idempotent guard: double
// start refuses loudly instead of double-driving the queue).
func (h *Host) StartWorkers(ctx context.Context) error {
	if h.started {
		return fmt.Errorf("demo: workers already started")
	}
	if err := h.river.Start(ctx); err != nil {
		return err
	}
	h.started = true
	return nil
}

// StopWorkers drains execution (in-flight Jobs finish within ctx).
func (h *Host) StopWorkers(ctx context.Context) error {
	if !h.started {
		return nil
	}
	h.started = false
	return h.river.Stop(ctx)
}

// demoGrants covers the demo principal for the WP3+WP5 ops (later
// WPs extend this list with their own permissions + tests). Start
// authz is distinct from invocation authz: starting an async op
// needs (principal, op:target, "start") on top of the Command's
// own permission (mom precedent).
func demoGrants() []authz.Grant {
	var out []authz.Grant
	for op, perm := range map[string]string{
		"request.create":       "request.create",
		"request.get":          "request.read",
		"request.import-start": "request.import-start",
	} {
		out = append(out, authz.Grant{Subject: demoPrincipal, Object: "op:" + op, Operation: perm})
	}
	out = append(out,
		authz.Grant{Subject: demoPrincipal, Object: "op:request.acknowledge", Operation: "start"},
		authz.Grant{Subject: demoPrincipal, Object: "op:request.import-samples", Operation: "start"},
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
