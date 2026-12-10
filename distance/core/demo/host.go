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
// async host, and the demo ingress mux. WP3 wires create/get +
// the acknowledge Job binding + Start callee; WP4 adds capability
// + workers, WP5/WP6 their bindings. One Host serves all four.
type Host struct {
	Exec  *execa.Executor
	Async *execb.Host
	Mux   *http.ServeMux

	ks     *kpgstore.Store
	river  *riverqueue.Client[pgx.Tx]
	grants *fx.GrantStore
}

// NewHost builds + binds the demo runtime over pool (v3 schema must
// be release-migrated first — callers run migrate.Migrate in setup;
// serve Verifies at boot and refuses stale schema). dsn opens the
// durable kernel stores (k6 markers, journal, receipts — never
// memory: duplicate-delivery proofs must survive restarts).
func NewHost(ctx context.Context, pool *pgxpool.Pool, dsn string) (*Host, error) {
	if pool == nil || dsn == "" {
		return nil, fmt.Errorf("demo: pool and dsn required")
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
		Receipts: ks.Receipts(), Audit: ks.Sink(), Authz: grants, Atomic: ks}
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
	// Insert-only River client (Start enqueues in-tx; WP4 starts
	// workers on a separate client for execution).
	river, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{})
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
	mux := http.NewServeMux()
	resolve := func(r *http.Request) (string, string, error) {
		return seed.DemoTenantID, demoPrincipal, nil
	}
	ingress.HandleCommand(mux, "/v1/demo/request.create", exec,
		execa.CommandOp[CreateRequest, ServiceRequest]{Ref: CreateRef, Spec: CreateSpec, Handler: CreateHandler}, resolve)
	ingress.HandleQuery(mux, "/v1/demo/request.get", exec,
		execa.QueryOp[GetRequest, ServiceRequest]{Ref: GetRef, Spec: GetSpec, Handler: GetHandler}, resolve)
	return &Host{Exec: exec, Async: async, Mux: mux, ks: ks, river: river, grants: grants}, nil
}

// demoGrants covers the demo principal for the WP3 ops (later WPs
// extend this list with their own permissions + tests). The Start
// authz is distinct from invocation authz: starting a Job needs
// (principal, op:target, "start") on top of the Command's own
// permission (mom precedent).
func demoGrants() []authz.Grant {
	var out []authz.Grant
	for op, perm := range map[string]string{
		"request.create": "request.create",
		"request.get":    "request.read",
	} {
		out = append(out, authz.Grant{Subject: demoPrincipal, Object: "op:" + op, Operation: perm})
	}
	out = append(out, authz.Grant{Subject: demoPrincipal, Object: "op:request.acknowledge", Operation: "start"})
	return out
}

// Close releases the kernel store (call after workers stop; WP3
// starts no workers, but the Close contract holds regardless).
func (h *Host) Close() {
	if h != nil && h.ks != nil {
		h.ks.Close()
	}
}
