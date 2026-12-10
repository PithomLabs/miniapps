package local

import (
	"context"
	"fmt"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/budgets"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"

	kpgstore "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// DispatchRunner owns the dispatch-only River runner: the P4
// DispatchWorker on the agent queue, nothing else. It closes exactly
// the intake→running gap (pending runs become running + woken);
// effect execution, polling, sweeps, and reconciliation stay with
// the full runner (out of POC scope — the POC's effects run on the
// v3 demo host, and unprocessed poll jobs are inert).
type DispatchRunner struct {
	runner t1river.Runner
	close  func()
}

// DispatchConfig wires one DispatchRunner. DSN opens the kernel
// claim store (fencing middleware requirement — a real store, never
// memory). Gate nil allows (serve passes the D-P4-06 budgets gate).
// Wake performs the per-dispatch agent wake (sidecar locally).
type DispatchConfig struct {
	DSN              string
	Auth             t1river.TenantAuth
	Gate             worker.DispatchGate
	Wake             worker.Waker
	AgentConcurrency int
	LeaseTTL         time.Duration
}

// StartDispatch opens + migrates the claim store (idempotent;
// kernel tables already exist post-db.Migrate), builds worker Deps,
// registers DispatchWorker, and starts the runner (non-blocking —
// jobs run until Stop or process death; a dead process's jobs retry
// on the next start, and dispatch converges).
func StartDispatch(ctx context.Context, pool *pgxpool.Pool, cfg DispatchConfig) (*DispatchRunner, error) {
	if pool == nil {
		return nil, fmt.Errorf("local: dispatch pool required")
	}
	if cfg.Auth == nil {
		return nil, fmt.Errorf("local: dispatch tenant auth required")
	}
	if cfg.Wake == nil {
		return nil, fmt.Errorf("local: dispatch waker required")
	}
	if cfg.DSN == "" {
		return nil, fmt.Errorf("local: dispatch DSN required (claim store)")
	}
	ks, err := kpgstore.Open(ctx, cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("local: dispatch claim store: %w", err)
	}
	if err := ks.Migrate(ctx); err != nil {
		ks.Close()
		return nil, fmt.Errorf("local: dispatch claim migrate: %w", err)
	}
	s := store.New(pool)
	enqueue, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{})
	if err != nil {
		ks.Close()
		return nil, err
	}
	conc := cfg.AgentConcurrency
	if conc <= 0 {
		conc = 2
	}
	ttl := cfg.LeaseTTL
	if ttl <= 0 {
		ttl = worker.LeaseTTL
	}
	claims := ks.Idempotency()
	deps := &worker.Deps{
		Pool: pool, Store: s, Mach: machine.New(pool),
		Claims: claims, Client: enqueue, Auth: cfg.Auth,
		Wake: cfg.Wake, Gate: cfg.Gate,
	}
	workers := riverqueue.NewWorkers()
	riverqueue.AddWorker(workers, &worker.DispatchWorker{Deps: deps})
	runner, err := t1river.NewRunner(pool, t1river.Config{
		Queues:   map[string]riverqueue.QueueConfig{jobs.QueueAgent: {MaxWorkers: conc}},
		Workers:  workers,
		Auth:     cfg.Auth,
		Claims:   claims,
		LeaseTTL: ttl,
	})
	if err != nil {
		ks.Close()
		return nil, err
	}
	if err := runner.Start(ctx); err != nil {
		ks.Close()
		return nil, fmt.Errorf("local: dispatch start: %w", err)
	}
	return &DispatchRunner{runner: runner, close: ks.Close}, nil
}

// Stop drains the runner (in-flight jobs finish within ctx) and
// closes the claim store.
func (d *DispatchRunner) Stop(ctx context.Context) error {
	defer d.close()
	return d.runner.Stop(ctx)
}

// ServeDispatch starts the dispatch runner for serve-core: the real
// D-P4-06 budgets gate over the pool, Core tenant auth, and the
// caller's waker (sidecar when an agent binary resolves, manual
// otherwise — the caller decides and logs).
func ServeDispatch(ctx context.Context, pool *pgxpool.Pool, dsn string, waker worker.Waker) (*DispatchRunner, error) {
	s := store.New(pool)
	return StartDispatch(ctx, pool, DispatchConfig{
		DSN:  dsn,
		Auth: auth.CoreTenantAuth{Store: s},
		Gate: &budgets.Gate{Store: s, Mach: machine.New(pool)},
		Wake: waker,
	})
}
