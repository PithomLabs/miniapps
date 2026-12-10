package local

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/budgets"
	"github.com/PithomLabs/miniapps/distance/core/intake"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"

	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// recordWaker records wake calls (test double for the sidecar;
// the sidecar itself is proven in distance/core/wake).
type recordWaker struct {
	mu    sync.Mutex
	calls [][2]string // (tenant, run)
}

func (w *recordWaker) Wake(_ context.Context, tenant, runID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, [2]string{tenant, runID})
	return nil
}

func (w *recordWaker) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.calls)
}

var dispSeq int64

func dispMK(t *testing.T, prefix string) string {
	t.Helper()
	dispSeq++
	return fmt.Sprintf("%s_%s_%d", prefix, strings.ReplaceAll(t.Name(), "/", "_"), dispSeq)
}

// TestDispatchRunnerProves the dispatch-only wiring: real intake
// (pending run + dispatch job) → runner marks running + wakes
// through the REAL budgets gate (funded ledger passes) and the
// recording waker. The full sidecar (real agent binary) is proven
// by the UI conversation drill.
func TestDispatchRunner(t *testing.T) {
	dsn := testDSNLifecycle(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := distancedb.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := store.New(pool)
	tn, pr, ct := dispMK(t, "tn"), dispMK(t, "pr"), dispMK(t, "ct")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
		t.Fatal(err)
	}
	client, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ta := auth.CoreTenantAuth{Store: s}
	ic := &intake.Core{Pool: pool, Client: client, Auth: ta, Mach: machine.New(pool)}
	acc, err := ic.Accept(ctx, intake.Inbound{
		TenantID: tn, ProjectID: pr, Channel: "web",
		EventID: dispMK(t, "ev"), ContactID: ct, Body: "wake me",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Fund the conv ledger (the D-P4-06 owner raise — zero-cap
	// ledgers fail closed through the real gate by design).
	if _, err := s.RaiseLedgerCap(ctx, tn, "lg_"+acc.ConversationID, 100_000); err != nil {
		t.Fatal(err)
	}
	waker := &recordWaker{}
	dr, err := StartDispatch(ctx, pool, DispatchConfig{
		DSN: dsn, Auth: ta,
		Gate: &budgets.Gate{Store: s, Mach: machine.New(pool)},
		Wake: waker,
	})
	if err != nil {
		t.Fatalf("start dispatch: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer stopCancel()
		_ = dr.Stop(stopCtx)
	}()
	// Poll for the running transition + wake (River fetch latency).
	deadline := time.Now().Add(60 * time.Second)
	for {
		rn, err := s.GetAgentRun(ctx, tn, acc.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if rn.Status == store.RunRunning && waker.count() >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dispatch stalled: status=%s wakes=%d", rn.Status, waker.count())
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Attempt outcome recorded as dispatched.
	var outcome string
	if err := pool.QueryRow(ctx, `SELECT outcome FROM run_attempts
		WHERE run_id = $1 AND tenant_id = $2 ORDER BY n DESC LIMIT 1`,
		acc.RunID, tn).Scan(&outcome); err != nil || outcome != "dispatched" {
		t.Fatalf("attempt outcome: %q %v", outcome, err)
	}
	// A poll job was chained (inert without PollWorker — asserted
	// present so the skip stays a conscious residual, not drift).
	var polls int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job
		WHERE kind = $1 AND args::text LIKE $2`,
		(&jobs.PollArgs{}).Kind(), "%"+acc.RunID+"%").Scan(&polls); err != nil || polls < 1 {
		t.Fatalf("chained polls: %d %v", polls, err)
	}
}
