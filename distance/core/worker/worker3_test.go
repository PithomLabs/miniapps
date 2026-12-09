package worker

import (
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// TestAdoptDefersWithoutRecord: an expired, undecided claim with NO
// authorized-retry record must NOT execute inline — the worker routes
// to reconciliation and stands down.
func TestAdoptDefersWithoutRecord(t *testing.T) {
	p := testPool(t)
	d, _, authz, exec, _, _ := testDeps(t, p)
	d.LeaseTTL = 50 * time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	if held, _, err := d.Claims.Claim(ctx, key, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	exec.Outcome = ExecOutcome{Status: store.EffectDone, OutcomeRef: "MUST-NOT-HAPPEN"}
	w := &ExecuteWorker{Deps: d}
	job := &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
	}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if exec.Calls.Load() != 0 {
		t.Fatal("executed without reconcile authorization")
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, ef.ID); n != 1 {
		t.Fatalf("reconcile routes: %d", n)
	}
	_ = authz
}

// TestAdoptExecutesWithRecord: with a recorded authorized-retry naming
// the live generation, the adopter proceeds through fresh
// authorization to execution.
func TestAdoptExecutesWithRecord(t *testing.T) {
	p := testPool(t)
	d, _, _, exec, _, _ := testDeps(t, p)
	d.LeaseTTL = 50 * time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	if held, _, err := d.Claims.Claim(ctx, key, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := d.Store.RecordReconcile(ctx, tn, mk(t, "rc"), "effect", ef.ID,
		"fake", "k", store.ReconcileAuthorizedRetry, "{}", "test-authorized", 1); err != nil {
		t.Fatal(err)
	}
	exec.Outcome = ExecOutcome{Status: store.EffectDone, OutcomeRef: "bk_7"}
	w := &ExecuteWorker{Deps: d}
	job := &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
	}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if exec.Calls.Load() != 1 {
		t.Fatalf("executor calls: %d", exec.Calls.Load())
	}
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectDone {
		t.Fatalf("effect: %+v", got)
	}
}

// TestAdoptRejectsStaleRecord: an authorized-retry record naming an
// OLD generation does not unlock a newer one — the worker defers.
func TestAdoptRejectsStaleRecord(t *testing.T) {
	p := testPool(t)
	d, _, _, exec, _, _ := testDeps(t, p)
	d.LeaseTTL = 50 * time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	if held, _, err := d.Claims.Claim(ctx, key, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := d.Claims.Adopt(ctx, key, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	// Record names gen 1; live generation is now 2: stale.
	if _, err := d.Store.RecordReconcile(ctx, tn, mk(t, "rc"), "effect", ef.ID,
		"fake", "k", store.ReconcileAuthorizedRetry, "{}", "test-authorized", 1); err != nil {
		t.Fatal(err)
	}
	exec.Outcome = ExecOutcome{Status: store.EffectDone, OutcomeRef: "MUST-NOT-HAPPEN"}
	w := &ExecuteWorker{Deps: d}
	job := &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
	}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if exec.Calls.Load() != 0 {
		t.Fatal("executed on a stale authorization")
	}
}

// TestSweepReapsUnknown subjects long-UNKNOWN effects and notifications
// for reconciliation.
func TestSweepReapsUnknown(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetEffectOutcome(ctx, tn, ef.ID, store.EffectUnknown, "u0"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-time.Hour)
	if _, err := p.Exec(ctx, `UPDATE effects SET updated_at = $1 WHERE id = $2`, old, ef.ID); err != nil {
		t.Fatal(err)
	}
	w := &SweepWorker{Deps: d}
	job := &riverqueue.Job[jobs.SweepArgs]{Args: jobs.SweepArgs{TenantArgs: &t1river.TenantArgs{TenantID: tn}}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, ef.ID); n != 1 {
		t.Fatalf("reap jobs: %d", n)
	}
	// Fresh unknowns are left alone.
	ef2, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetEffectOutcome(ctx, tn, ef2.ID, store.EffectUnknown, "u0"); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, ef2.ID); n != 0 {
		t.Fatalf("fresh reaped: %d", n)
	}
}
