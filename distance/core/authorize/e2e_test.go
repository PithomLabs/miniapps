package authorize

// End-to-end R1 recovery proofs: real Authorizer + real Budgets +
// real workers + real reconcile engine sharing one K6 keyspace,
// driven through direct Work calls (deterministic; no River runner).
// River is real too (jobs enqueue into river_job), but each step is
// driven explicitly so every intermediate state is asserted.

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/budgets"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/core/reconcile"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// countingExecutor scripts one outcome and counts provider entries.
type countingExecutor struct {
	outcome worker.ExecOutcome
	calls   atomic.Int64
}

func (f *countingExecutor) Execute(context.Context, string, *store.Effect) (worker.ExecOutcome, error) {
	f.calls.Add(1)
	return f.outcome, nil
}

// e2eDeps wires one shared world: real authorizer, budgets, workers,
// and reconcile engine over a single K6 keyspace.
type e2eDeps struct {
	d    *worker.Deps
	auth *Authorizer
	bud  *budgets.Budgets
	exec *countingExecutor
	fp   *reconcile.FakeProvider
}

func buildE2E(t *testing.T, p *pgxpool.Pool, costs map[string]int64) *e2eDeps {
	t.Helper()
	s := store.New(p)
	claims := idempotency.NewMemory()
	client, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ta := auth.CoreTenantAuth{Store: s}
	a := &Authorizer{Pool: p, Costs: costs}
	exec := &countingExecutor{outcome: worker.ExecOutcome{Status: store.EffectDone, OutcomeRef: "e2e"}}
	fp := &reconcile.FakeProvider{Scripts: map[string][]reconcile.Transcript{}}
	eng := &reconcile.Reconciler{
		Pool: p, Store: s, Claims: claims, Provider: fp,
		Client: client, Auth: ta, AdoptTTL: 50 * time.Millisecond,
	}
	d := &worker.Deps{
		Pool: p, Store: s, Mach: machine.New(p), Claims: claims,
		Client: client, Auth: ta,
		Authorizer: a, Executor: exec, Reconciler: eng,
		LeaseTTL: time.Millisecond,
	}
	return &e2eDeps{d: d, auth: a, bud: &budgets.Budgets{Store: s, Client: client, Auth: ta}, exec: exec, fp: fp}
}

func isCancel(t *testing.T, err error) {
	t.Helper()
	var ce *riverqueue.JobCancelError
	if !errors.As(err, &ce) {
		t.Fatalf("want JobCancel, got %v", err)
	}
}

func jobCount(t *testing.T, p *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	var n int
	if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestBudgetExhaustResumeExecutesOnce is the R1 end-to-end proof:
// budget exhausted during real execution ⇒ job cancels (pending
// preserved, no churn); owner raises; Resume re-drives; adoption-first
// recovery proves non-execution without consulting any provider; the
// effect executes EXACTLY ONCE with a single payment. Every step is
// driven explicitly and every intermediate state asserted.
func TestBudgetExhaustResumeExecutesOnce(t *testing.T) {
	p := testPool(t)
	e := buildE2E(t, p, map[string]int64{"book": 100})
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv, rn := fixture(t, s, 0) // exhausted from birth
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: ef.IdempotencyKey}
	mkExec := func() *riverqueue.Job[jobs.ExecuteArgs] {
		return &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
			TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID, RunID: rn,
		}}
	}
	xw, rw := &worker.ExecuteWorker{Deps: e.d}, &worker.ReconcileWorker{Deps: e.d}

	// 1. Real execution hits exhaustion: cancel, pending preserved.
	isCancel(t, xw.Work(ctx, mkExec()))
	if got, _ := s.GetEffect(ctx, tn, ef.ID); got.Status != store.EffectPending {
		t.Fatalf("exhausted effect: %+v (must stay pending)", got)
	}
	if e.exec.calls.Load() != 0 {
		t.Fatal("provider ran past exhaustion")
	}
	out, err := e.d.Claims.Lookup(ctx, key)
	if err != nil || out.Completed || out.Failed {
		t.Fatalf("exhaustion decided the key: %+v %v", out, err)
	}

	// 2. Owner raises; Resume re-drives the pending effect.
	applied, err := e.bud.RaiseCap(ctx, tn, "lg_"+cv, 10000)
	if err != nil || !applied {
		t.Fatalf("raise: %v %v", applied, err)
	}
	n, err := e.bud.Resume(ctx, tn, cv)
	if err != nil || n != 1 {
		t.Fatalf("resume: %d %v", n, err)
	}
	time.Sleep(20 * time.Millisecond) // lapse the cancelled attempt's claim

	// 3. Re-driven execution defers to reconciliation (expired claim,
	// no authorized-retry yet): no provider entry.
	if err := xw.Work(ctx, mkExec()); err != nil {
		t.Fatalf("re-drive: %v", err)
	}
	if e.exec.calls.Load() != 0 {
		t.Fatal("provider ran before recovery authorized it")
	}
	if n := jobCount(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, ef.ID); n != 1 {
		t.Fatalf("reconcile routes: %d", n)
	}

	// 4. Recovery: adopt → lock + re-read (still pending) →
	// evidence-free authorized-retry → requeue. No provider query.
	if err := rw.Work(ctx, &riverqueue.Job[jobs.ReconcileArgs]{Args: jobs.ReconcileArgs{
		TenantArgs:  &t1river.TenantArgs{TenantID: tn},
		SubjectType: jobs.SubjectEffect, SubjectID: ef.ID,
	}}); err == nil || !strings.Contains(err.Error(), "deferred") {
		t.Fatalf("recovery must defer with requeue, got %v", err)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef.ID)
	if err != nil || rec.EvidenceType != store.ReconcileAuthorizedRetry || rec.Generation != 2 {
		t.Fatalf("record: %+v %v", rec, err)
	}
	if got := e.fp.JournalSnapshot(); len(got) != 0 {
		t.Fatalf("recovery queried the provider %d times (must be evidence-free)", len(got))
	}
	time.Sleep(100 * time.Millisecond) // lapse the recovery adoption

	// 5. Adopted re-execution: authorize (pays once), execute once, done.
	if err := xw.Work(ctx, mkExec()); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got, _ := s.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectDone {
		t.Fatalf("effect: %+v (want done)", got)
	}
	if e.exec.calls.Load() != 1 {
		t.Fatalf("provider calls: %d (want exactly 1)", e.exec.calls.Load())
	}
	lg, _ := s.GetLedger(ctx, tn, "lg_"+cv)
	if lg.SpentMinor != 100 {
		t.Fatalf("conv spent %d (want single payment of 100)", lg.SpentMinor)
	}
	out, _ = e.d.Claims.Lookup(ctx, key)
	if !out.Completed {
		t.Fatalf("key undecided after done: %+v", out)
	}
	if n, _ := s.CountReconcileAttempts(ctx, tn, "effect", ef.ID); n != 1 {
		t.Fatalf("reconcile records: %d (want exactly the one grant)", n)
	}

	// 6. Re-drive converges: no second execution, no second payment.
	if err := xw.Work(ctx, mkExec()); err != nil {
		t.Fatal(err)
	}
	if e.exec.calls.Load() != 1 {
		t.Fatalf("provider calls after converge: %d", e.exec.calls.Load())
	}
	lg, _ = s.GetLedger(ctx, tn, "lg_"+cv)
	if lg.SpentMinor != 100 {
		t.Fatalf("conv spent after converge: %d", lg.SpentMinor)
	}
}

// TestAuthorizedRecoveryConvergesSinglePay proves the abandon path:
// authorization committed (paid) but the holder died before executing.
// Recovery finds authorized + expired claim, abandons the fast path
// for provider evidence, reuses its adoption as the quiescence proof
// (exactly one adoption — a second against the live lease would fail
// loudly), and the re-drive authorizes WITHOUT paying twice: one
// payment, one execution.
func TestAuthorizedRecoveryConvergesSinglePay(t *testing.T) {
	p := testPool(t)
	e := buildE2E(t, p, map[string]int64{"book": 100})
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv, rn := fixture(t, s, 10000)
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	// The dead holder committed authorization (paid) but never executed.
	dec, err := e.auth.Authorize(ctx, tn, ef.ID, rn)
	if err != nil || !dec.Allow {
		t.Fatalf("authorize: %+v %v", dec, err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: ef.IdempotencyKey}
	if held, _, err := e.d.Claims.Claim(ctx, key, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // holder "dies": claim lapses
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, ef.IdempotencyKey)
	e.fp.Scripts[opKey] = []reconcile.Transcript{{Raw: `{"final":"absent"}`,
		Type: idempotency.EvidenceAuthoritativeAbsent}}

	rw := &worker.ReconcileWorker{Deps: e.d}
	if err := rw.Work(ctx, &riverqueue.Job[jobs.ReconcileArgs]{Args: jobs.ReconcileArgs{
		TenantArgs:  &t1river.TenantArgs{TenantID: tn},
		SubjectType: jobs.SubjectEffect, SubjectID: ef.ID,
	}}); err == nil || !strings.Contains(err.Error(), "deferred") {
		t.Fatalf("recovery must defer with requeue, got %v", err)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef.ID)
	if err != nil || rec.EvidenceType != store.ReconcileAuthorizedRetry || rec.Generation != 2 {
		t.Fatalf("record: %+v %v", rec, err)
	}
	if got := e.fp.JournalSnapshot(); len(got) != 1 {
		t.Fatalf("provider queried %d times (abandon path must query once)", len(got))
	}
	out, err := e.d.Claims.Lookup(ctx, key)
	if err != nil || out.Generation != 2 {
		t.Fatalf("adoption: %+v %v (want exactly one — reuse, never re-adopt)", out, err)
	}
	time.Sleep(100 * time.Millisecond)

	// Re-drive: adopt, authorize without paying, execute once, done.
	xw := &worker.ExecuteWorker{Deps: e.d}
	if err := xw.Work(ctx, &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID, RunID: rn,
	}}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	got, _ := s.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectDone {
		t.Fatalf("effect: %+v (want done)", got)
	}
	if e.exec.calls.Load() != 1 {
		t.Fatalf("provider calls: %d (want exactly 1)", e.exec.calls.Load())
	}
	lg, _ := s.GetLedger(ctx, tn, "lg_"+cv)
	if lg.SpentMinor != 100 {
		t.Fatalf("conv spent %d (want the single original payment)", lg.SpentMinor)
	}
}
