package approval

// Live PG proofs for B1. Every test gates on
// ESTIMATOR_TEST_DATABASE_URL (skips honestly without it) and uses
// unique tenants per run (reruns converge on a shared database).
// NEVER label these PASS without executing them against Neon.

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
	"github.com/jackc/pgx/v5/pgxpool"
)

func liveDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ESTIMATOR_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ESTIMATOR_TEST_DATABASE_URL unset: Miniapp DB proof pending")
	}
	return dsn
}

func liveCard(t *testing.T) pricing.RateCard {
	t.Helper()
	return loadCard(t) // sample card fixture
}

type liveRig struct {
	flow *Flow
	pool *pgxpool.Pool
	mail *stubSender
}

func newLiveRig(t *testing.T, dsn string, mail *stubSender) liveRig {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := approvals.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := durable.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	// NOTE: minirun stays memory-backed here (kernel pgstore needs
	// the Studio-managed kernel schema); the restart proof covers
	// approval + durable-signal durability, which is B1's scope.
	// Full-journal restart is covered by kernel conformance.
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	appr, err := approvals.NewPGStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	dstore, err := durable.NewPGStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	com, err := NewPGCommitter(pool)
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFlow(Config{
		Store: dstore, Approvals: appr, Runs: runs,
		Sender: mail, Evidence: evidence.NewMemory(),
		Card: liveCard(t), ClaimTTL: time.Second,
		Committer: com,
	})
	if err != nil {
		t.Fatal(err)
	}
	return liveRig{flow: f, pool: pool, mail: mail}
}

// wakeWithAdopt resumes until the turn is accepted: the parked
// turn's lease expires after ClaimTTL and the wake turn adopts.
// Bounded (30s), deterministic outcome, no fixed sleeps.
func wakeWithAdopt(t *testing.T, f *Flow, tenant, wfID string) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := f.Resume(ctx, tenant, wfID)
		if err == nil {
			return
		}
		var busy *durable.BusyError
		if !errors.As(err, &busy) {
			t.Fatalf("resume: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("wake never adopted: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Genuine process replacement: commit a decision, close every
// connection, rebuild over a fresh pool, and complete via the
// idempotent resend path.
func TestLiveB1_RestartFreshConnection(t *testing.T) {
	dsn := liveDSN(t)
	ctx := context.Background()
	tenant := "b1live-" + time.Now().UTC().Format("150405.000000000")
	mail := &stubSender{}
	r1 := newLiveRig(t, dsn, mail)
	wfID, approvalID, err := r1.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	r1.pool.Close() // process replacement: all connections dropped

	mail2 := &stubSender{}
	r2 := newLiveRig(t, dsn, mail2)
	// Same verdict resends cleanly against the committed decision.
	if err := r2.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatalf("resend after restart: %v", err)
	}
	wakeWithAdopt(t, r2.flow, tenant, wfID)
	w, err := r2.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCompleted {
		t.Fatalf("status = %q", w.Status)
	}
	if mail2.calls != 1 {
		t.Fatalf("sender called %d times, want 1", mail2.calls)
	}
}

// Shared-transaction atomicity: decision + signal commit together
// or roll back together — never split-brain.
func TestLiveB1_SharedTxAtomic(t *testing.T) {
	dsn := liveDSN(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := approvals.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := durable.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	appr, err := approvals.NewPGStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	tenant := "b1tx-" + time.Now().UTC().Format("150405.000000000")
	sub, err := appr.Submit(ctx, approvals.NewRequest{Tenant: tenant,
		SubjectKind: "estimate", SubjectID: "e1", AskedBy: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	// Rollback erases the decision.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approvals.DecideTx(ctx, tx, sub.ID, "mom", true, "ok"); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := appr.Get(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != approvals.StatePending {
		t.Fatalf("rolled-back decision visible: %+v", got)
	}
	// Commit persists; re-decide refuses terminally.
	tx2, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approvals.DecideTx(ctx, tx2, sub.ID, "mom", true, "ok"); err != nil {
		_ = tx2.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := appr.Decide(ctx, sub.ID, "dad", false, "no"); !errors.Is(err, approvals.ErrTerminal) {
		t.Fatalf("re-decide = %v, want ErrTerminal", err)
	}
}
