package worker

import (
	"context"
	"fmt"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/digests"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
)

// RunnerConfig wires one Core worker client. AgentConcurrency bounds
// the agent queue (A-09: Sprite capacity + 1); SweepTenants registers
// one periodic sweep per tenant (periodic args bypass Enqueue
// stamping, so the constructor stamps the registration-time tenant —
// a constant, never user input); SweepRunOnStart fires sweeps at
// startup (tests + scheduler-election hedge).
type RunnerConfig struct {
	AgentConcurrency int
	SweepTenants     []string
	SweepRunOnStart  bool
}

// BuildRunner assembles the six workers, four queues, per-tenant
// sweeps, and the adapter's fencing middleware over pool. Retry budget
// is the adapter default (MaxAttempts 0 → 2× durable default; never
// River's bare count by accident).
func BuildRunner(pool *pgxpool.Pool, auth t1river.TenantAuth, deps *Deps, cfg RunnerConfig) (t1river.Runner, error) {
	if deps == nil {
		return nil, fmt.Errorf("worker: deps required")
	}
	agentConc := cfg.AgentConcurrency
	if agentConc <= 0 {
		agentConc = 2
	}
	workers := riverqueue.NewWorkers()
	riverqueue.AddWorker(workers, &DispatchWorker{Deps: deps})
	riverqueue.AddWorker(workers, &PollWorker{Deps: deps})
	riverqueue.AddWorker(workers, &ExecuteWorker{Deps: deps})
	riverqueue.AddWorker(workers, &NotifyWorker{Deps: deps})
	riverqueue.AddWorker(workers, &SweepWorker{Deps: deps})
	riverqueue.AddWorker(workers, &ReconcileWorker{Deps: deps})
	var periodic []*riverqueue.PeriodicJob
	for _, tenant := range cfg.SweepTenants {
		tenant := tenant
		periodic = append(periodic, riverqueue.NewPeriodicJob(
			riverqueue.PeriodicInterval(jobs.SweepPeriod),
			func() (riverqueue.JobArgs, *riverqueue.InsertOpts) {
				return &jobs.SweepArgs{TenantArgs: &t1river.TenantArgs{TenantID: tenant}}, nil
			},
			&riverqueue.PeriodicJobOpts{ID: "sweep-" + tenant, RunOnStart: cfg.SweepRunOnStart},
		))
	}
	return t1river.NewRunner(pool, t1river.Config{
		Queues: map[string]riverqueue.QueueConfig{
			jobs.QueueInbound: {MaxWorkers: 10},
			jobs.QueueAgent:   {MaxWorkers: agentConc},
			jobs.QueueEffect:  {MaxWorkers: 10},
			jobs.QueueSweep:   {MaxWorkers: 1},
		},
		Workers:  workers,
		Periodic: periodic,
		Auth:     auth,
		Claims:   deps.Claims,
		LeaseTTL: deps.leaseTTL(),
	})
}

// ReplayDeadRun replays a dead-lettered run by lineage: it validates
// the run is dead (nothing else is replayable), creates a successor
// run on the same conversation at the current generation, and
// dispatches it. New run, new dispatch key — never a rewrite of the
// dead row, never a unique-key fight with history.
func ReplayDeadRun(ctx context.Context, d *Deps, auth t1river.TenantAuth, tenant, runID string) (string, error) {
	rn, err := d.Store.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		return "", err
	}
	if rn.Status != store.RunDeadLetter {
		return "", fmt.Errorf("worker: run %s is %s, not dead_letter (only dead runs replay)", runID, rn.Status)
	}
	conv, err := d.Store.GetConversation(ctx, tenant, rn.ConversationID)
	if err != nil {
		return "", err
	}
	next, err := store.NewID("rn")
	if err != nil {
		return "", err
	}
	// P5 digest snapshot in the creation tx (§7-minimal P4 touch):
	// the successor pins current digests atomically with its row.
	// Enqueue stays outside, exactly as before.
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s := d.Store.WithTx(tx)
	locked, err := s.LockConversation(ctx, tenant, conv.ID)
	if err != nil {
		return "", err
	}
	if _, err := s.CreateAgentRun(ctx, tenant, next, conv.ID, locked.Generation, rn.BudgetSnapshot); err != nil {
		return "", err
	}
	defPol, defKb, defPolRef, defKbRef, defVer, err := digests.DefaultPins()
	if err != nil {
		return "", err
	}
	polID, err := store.NewID("pb")
	if err != nil {
		return "", err
	}
	kbID, err := store.NewID("kp")
	if err != nil {
		return "", err
	}
	pins := store.DigestPins{Policy: defPol, Knowledge: defKb,
		PolicyRef: defPolRef, KnowledgeRef: defKbRef,
		PolicyID: polID, KnowledgeID: kbID, Version: defVer}
	if err := s.PinDefaultsAndSnapshot(ctx, tenant, conv.ID, next, pins); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	args := &jobs.DispatchArgs{
		TenantArgs:     &t1river.TenantArgs{},
		RunID:          next,
		ConversationID: conv.ID,
	}
	if _, err := t1river.Enqueue(ctx, d.Client, auth, tenant, args, nil); err != nil {
		return "", err
	}
	return next, nil
}
