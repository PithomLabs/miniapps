package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/httpbound"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapp-studio/t1/webauth"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/followup"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/persist"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/server"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/worker"
	riverqueue "github.com/riverqueue/river"
)

// Compile-time: the kernel PG store is the reference atomic bundle.
var (
	_ minirun.AtomicEffectDecider = (*pgstore.Store)(nil)
	_ minirun.AtomicLifecycle     = (*pgstore.Store)(nil)
)

// opHandles owns the wired stores behind an Ops (close releases).
type opHandles struct {
	st     *persist.Store
	kpg    *pgstore.Store
	flow   *approval.Flow
	sender *simSender
}

// Close releases the stores.
func (h *opHandles) Close() {
	if h.kpg != nil {
		h.kpg.Close()
	}
	if h.st != nil {
		h.st.Close()
	}
}

// openOps wires the canonical operations over Miniapp-owned
// Postgres (no server, no runner, no tokens): the CLI path.
// ESTIMATOR_DATABASE_URL is required.
func openOps(ctx context.Context, cfg AppConfig) (*usecase.Ops, *opHandles, error) {
	dsn := cfg.DSN
	card, err := persist.LoadRateCard(cfg.RateCard)
	if err != nil {
		return nil, nil, err
	}
	st, err := persist.Open(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*usecase.Ops, *opHandles, error) {
		st.Close()
		return nil, nil, err
	}
	if err := st.Migrate(ctx); err != nil {
		return fail(err)
	}
	// Kernel tables share the Miniapp-owned database (one pool per
	// owner: domain Store + kernel Store; no shared pool).
	kpg, err := pgstore.Open(ctx, dsn)
	if err != nil {
		return fail(err)
	}
	failK := func(err error) (*usecase.Ops, *opHandles, error) {
		kpg.Close()
		st.Close()
		return nil, nil, err
	}
	if err := kpg.Migrate(ctx); err != nil {
		return failK(err)
	}
	// Durable tables live on the domain pool (H5: fresh boots
	// failed here before — the approval Flow needs its tables).
	if _, err := durable.MigrateUp(ctx, st.Pool()); err != nil {
		return failK(err)
	}
	dstore, err := durable.NewPGStore(st.Pool())
	if err != nil {
		return failK(err)
	}
	// Approvals tables likewise (B1: decisions must survive
	// process replacement on Miniapp-owned Postgres).
	if _, err := approvals.MigrateUp(ctx, st.Pool()); err != nil {
		return failK(err)
	}
	appr, err := approvals.NewPGStore(st.Pool())
	if err != nil {
		return failK(err)
	}
	committer, err := approval.NewPGCommitter(st.Pool())
	if err != nil {
		return failK(err)
	}
	runs := &minirun.Stores{
		Idempotency: kpg.Idempotency(), Journal: kpg.Journal(),
		Receipts: kpg.Receipts(), Audit: kpg.Sink(),
		Cursors: kpg.Cursors(), TickControls: kpg.TickControls(),
		Authz: appPolicy{}, Atomic: kpg, Lifecycle: kpg,
	}
	sender, err := openSender(cfg.Sender)
	if err != nil {
		return failK(err)
	}
	// One evidence store: workflow receipts (proposal/verdict) must
	// reach the Receipts screen through the canonical op. Durable
	// PG (M4): memory evidence would not survive restart.
	if _, err := evidence.MigrateUp(ctx, st.Pool()); err != nil {
		return failK(err)
	}
	ev, err := evidence.NewPGStore(st.Pool())
	if err != nil {
		return failK(err)
	}
	flow, err := approval.NewFlow(approval.Config{
		Store: dstore, Approvals: appr,
		Runs: runs, Sender: sender, Evidence: ev, Card: card,
		Committer: committer,
	})
	if err != nil {
		return failK(err)
	}
	ops, err := usecase.New(usecase.Deps{
		Leads: st.Leads(), Estimates: st, Inbox: st, Runs: runs,
		Sink: st.ContactSink(), Evidence: ev,
		Flow: flow, Sender: sender, Card: card,
	})
	if err != nil {
		return failK(err)
	}
	return ops, &opHandles{st: st, kpg: kpg, flow: flow, sender: sender}, nil
}

// app is the serving deployment: ops + UI server + River runner
// (followup jobs + durable wakes via the periodic sweep).
type app struct {
	ops    *usecase.Ops
	h      *opHandles
	hb     *httpbound.Server
	runner river.Runner
	addr   string
}

// Close releases the deployment.
func (a *app) Close() {
	if a.h != nil {
		a.h.Close()
	}
}

// openApp wires the full serving deployment (openOps + river +
// server). Serve requires the operator/webhook tokens.
func openApp(ctx context.Context, cfg AppConfig) (*app, error) {
	if cfg.OpToken == "" || cfg.WhToken == "" {
		return nil, fmt.Errorf("serve requires ESTIMATOR_OPERATOR_TOKEN and ESTIMATOR_WEBHOOK_TOKEN")
	}
	ops, h, err := openOps(ctx, cfg)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*app, error) { h.Close(); return nil, err }
	if _, err := river.MigrateUp(ctx, h.st.Pool()); err != nil {
		return fail(err)
	}
	tenantCSV := cfg.Tenants
	if tenantCSV == "" {
		tenantCSV = cfg.Tenant
	}
	tenants := splitCSV(tenantCSV)
	workers := riverqueue.NewWorkers()
	riverqueue.AddWorker(workers, &worker.FollowupWorker{Ops: ops})
	riverqueue.AddWorker(workers, &river.ResumeWorker{Runtime: h.flow})
	// Sweep-driven wakes: Decide only signals; the periodic sweep
	// enqueues resume turns (30s decision→completion latency).
	sweep, err := river.SweepPeriodic(30*time.Second, tenants[0], 100, nil)
	if err != nil {
		return fail(err)
	}
	runner, err := river.NewRunner(h.st.Pool(), river.Config{
		Queues:   map[string]riverqueue.QueueConfig{"default": {MaxWorkers: 8}},
		Workers:  workers,
		Periodic: []*riverqueue.PeriodicJob{sweep},
		Auth:     worker.NewTenantAuth(tenants),
		Claims:   h.kpg.Idempotency(), LeaseTTL: time.Minute,
	})
	if err != nil {
		return fail(err)
	}
	hb, err := server.New(server.Config{
		Ops: ops, Sessions: webauth.NewMemory(),
		OperatorToken: cfg.OpToken,
		WebhookToken:  cfg.WhToken,
		HTTP: httpbound.Config{ReadTimeout: 10 * time.Second,
			WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute,
			MaxBodyBytes: 1 << 20},
	})
	if err != nil {
		return fail(err)
	}
	return &app{ops: ops, h: h, hb: hb, runner: runner,
		addr: cfg.Addr}, nil
}

// cliIdentity builds the CLI's ambient identity from the
// environment (operator-attributed, single-tenant invocation).
func cliIdentity(ctx context.Context, cfg AppConfig) context.Context {
	return identity.WithIdentity(ctx, identity.Identity{
		Tenant:    cfg.Tenant,
		Principal: cfg.Actor,
	})
}

func splitCSV(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if q := strings.TrimSpace(p); q != "" {
			out = append(out, q)
		}
	}
	if len(out) == 0 {
		out = []string{"local"}
	}
	return out
}

// simSender is the default provider: it records the send to the
// log and returns a deterministic ref. Live providers plug in
// here (ESTIMATOR_SENDER names the implementation; unknown names
// fail closed).
type simSender struct {
	w    io.Writer
	mu   sync.Mutex
	sent map[string]string // issuance key -> ref (dev query log)
}

// Issue records the send under its idempotency key (repeat Issues
// with the same key replay the original ref: provider-side
// dedup, mirrored from production provider contracts).
func (s *simSender) Issue(_ context.Context, to, subject, body, key string) (string, error) {
	fmt.Fprintf(s.w, "sim-issue to_bytes=%d subject_bytes=%d body_bytes=%d key_bytes=%d\n",
		len(to), len(subject), len(body), len(key))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent == nil {
		s.sent = map[string]string{}
	}
	if ref, ok := s.sent[key]; ok {
		return ref, nil
	}
	ref := fmt.Sprintf("sim-%d", len(s.sent)+1)
	s.sent[key] = ref
	return ref, nil
}

// Query resolves by key from the sent log (unknown keys report
// DeliveryUnknown — the sim never invents provider state).
func (s *simSender) Query(_ context.Context, key string) (approval.DeliveryState, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ref, ok := s.sent[key]; ok {
		return approval.DeliveryConfirmed, ref, nil
	}
	return approval.DeliveryUnknown, "", nil
}

var (
	_ followup.Sender = (*simSender)(nil)
	_ approval.Sender = (*simSender)(nil)
)

func openSender(name string) (*simSender, error) {
	switch name {
	case "sim", "":
		return &simSender{w: os.Stderr}, nil
	default:
		return nil, fmt.Errorf("unknown ESTIMATOR_SENDER %q (have: sim)", name)
	}
}
