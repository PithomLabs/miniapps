package worker

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// TestExecuteBudgetExhaustionCancels: authorize-time budget exhaustion
// is owner-actionable, not retryable — the worker cancels the job
// (effect stays pending, claim lapses undecided) instead of churning
// River attempts. Owner raise + Resume re-drives through R1 recovery
// (proven end to end in the authorize package).
func TestExecuteBudgetExhaustionCancels(t *testing.T) {
	p := testPool(t)
	d, _, authz, exec, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	authz.Decide = func() (AuthDecision, error) {
		return AuthDecision{}, fmt.Errorf("authorize: %w", store.ErrBudgetExhausted)
	}
	w := &ExecuteWorker{Deps: d}
	job := &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
	}}
	isCancel(t, w.Work(ctx, job))
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectPending {
		t.Fatalf("exhausted effect moved to %s (must stay pending for raise/resume)", got.Status)
	}
	if exec.Calls.Load() != 0 {
		t.Fatal("executor ran past exhaustion")
	}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	out, err := d.Claims.Lookup(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if out.Completed || out.Failed {
		t.Fatalf("exhaustion decided the key: %+v", out)
	}
	// Cancel enqueues nothing: no churn while exhausted.
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE args->>'effect_id' = $1
		AND kind IN ('effect.execute', 'reconcile.unknown')`, ef.ID); n != 0 {
		t.Fatalf("exhaustion churned %d jobs", n)
	}
}

// TestAdoptedAwayPreExecutionFence is the effects half of the R4 layer-1
// proof: a worker whose claim is adopted between acquire and provider
// entry fails its pre-execution fence and stands down — the provider
// never runs. Adoption happens deterministically inside the
// authorization seam (which the worker traverses after acquiring and
// before executing).
func TestAdoptedAwayPreExecutionFence(t *testing.T) {
	p := testPool(t)
	d, _, authz, exec, _, _ := testDeps(t, p)
	d.LeaseTTL = time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	authz.Decide = func() (AuthDecision, error) {
		time.Sleep(20 * time.Millisecond) // lapse the worker's claim
		if _, err := d.Claims.Adopt(ctx, key, time.Minute); err != nil {
			return AuthDecision{}, err
		}
		return AuthDecision{Allow: true}, nil
	}
	exec.Outcome = ExecOutcome{Status: store.EffectDone, OutcomeRef: "MUST-NOT-HAPPEN"}
	w := &ExecuteWorker{Deps: d}
	job := &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
	}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatalf("adopted-away work must stand down silently: %v", err)
	}
	if exec.Calls.Load() != 0 {
		t.Fatal("adopted-away worker entered the provider")
	}
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectPending {
		t.Fatalf("adopted-away worker moved the effect to %s", got.Status)
	}
	out, err := d.Claims.Lookup(ctx, key)
	if err != nil || out.Generation != 2 {
		t.Fatalf("adopter generation: %+v %v", out, err)
	}
}

// TestPreExecutionFenceTable pins the shared helper directly: fresh
// generations proceed, adopted-away generations stand down, and key
// lookup failures are retryable errors (never silent stand-downs and
// never treated as fencing).
func TestPreExecutionFenceTable(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := idempotency.Key{Tenant: mk(t, "tn"), Namespace: EffectClaimNamespace, Key: mk(t, "key")}
	held, out, err := d.Claims.Claim(ctx, key, time.Minute)
	if err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	if proceed, err := preExecutionFence(ctx, d.Claims, key, out.Generation); err != nil || !proceed {
		t.Fatalf("fresh fence: %v %v (must proceed)", proceed, err)
	}
	if _, err := d.Claims.Adopt(ctx, key, time.Minute); err == nil {
		t.Fatal("adopted a live lease (kernel must refuse)")
	}
	missing := idempotency.Key{Tenant: mk(t, "tn"), Namespace: EffectClaimNamespace, Key: mk(t, "nope")}
	if _, err := preExecutionFence(ctx, d.Claims, missing, 1); err == nil {
		t.Fatal("missing key stood down silently (must error for retry)")
	}
}

// TestNotifyAdoptedAwayStandsDown is the notification half of the R4
// layer-1 proof. The notify path has no interleave seam between
// acquire and send (unlike authorize for effects), so this test
// composes the real acquire + real adoption + the shared fence
// helper: after the adoption the held generation fails the fence.
// Full-Work wiring is three lines (acquire → fence → send), reviewed
// against the effects e2e above which proves the helper in situ.
func TestNotifyAdoptedAwayStandsDown(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	d.LeaseTTL = time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, d.Store)
	n, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	w := &NotifyWorker{Deps: d}
	key := idempotency.Key{Tenant: tn, Namespace: NotifyClaimNamespace, Key: n.ID}
	proceed, gen, err := w.acquire(ctx, tn, n.ID, key)
	if err != nil || !proceed {
		t.Fatalf("acquire: %v %v", proceed, err)
	}
	time.Sleep(20 * time.Millisecond)
	adopted, err := d.Claims.Adopt(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if proceed, err := preExecutionFence(ctx, d.Claims, key, gen); err != nil || proceed {
		t.Fatalf("adopted-away fence: %v %v (must stand down)", proceed, err)
	}
	if proceed, err := preExecutionFence(ctx, d.Claims, key, adopted.Generation); err != nil || !proceed {
		t.Fatalf("fresh fence: %v %v (must proceed)", proceed, err)
	}
}

// TestNotifyAdoptExecutesWithRecord mirrors the effect adopt path for
// notifications: an authorized-retry record naming the live generation
// unlocks adoption and the send proceeds exactly once.
func TestNotifyAdoptExecutesWithRecord(t *testing.T) {
	p := testPool(t)
	d, _, _, _, send, _ := testDeps(t, p)
	d.LeaseTTL = 50 * time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, d.Store)
	n, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	key := idempotency.Key{Tenant: tn, Namespace: NotifyClaimNamespace, Key: n.ID}
	if held, _, err := d.Claims.Claim(ctx, key, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := d.Store.RecordReconcile(ctx, tn, mk(t, "rc"), "notification", n.ID,
		"fake", "k", store.ReconcileAuthorizedRetry, "{}", "test-authorized", 1); err != nil {
		t.Fatal(err)
	}
	send.Outcome = SendOutcome{Status: "delivered", ProviderRef: "p1"}
	w := &NotifyWorker{Deps: d}
	job := &riverqueue.Job[jobs.NotifyArgs]{Args: jobs.NotifyArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, NotificationID: n.ID,
	}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if send.Calls.Load() != 1 {
		t.Fatalf("sender calls: %d", send.Calls.Load())
	}
	got, _ := d.Store.GetNotification(ctx, tn, n.ID)
	if got.Status != "delivered" {
		t.Fatalf("notification: %+v", got)
	}
}

// TestRecordTerminalWins: a reconciler-applied terminal row beats a
// late executor record. The late record stands down without rewriting
// history and without deciding the key (the reconciler owns the
// outcome; the key lapses and adopters converge on the terminal row).
func TestRecordTerminalWins(t *testing.T) {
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
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	held, out, err := d.Claims.Claim(ctx, key, 10*time.Minute)
	if err != nil || !held {
		t.Fatal(err)
	}
	// Reconciler applies done while the executor is still in flight.
	if err := d.Store.SetEffectOutcome(ctx, tn, ef.ID, store.EffectDone, "bk_reconciled"); err != nil {
		t.Fatal(err)
	}
	w := &ExecuteWorker{Deps: d}
	if err := w.record(ctx, tn, ef.ID, key, out.Generation,
		"", "", ExecOutcome{Status: store.EffectFailed, OutcomeRef: "late"}); err != nil {
		t.Fatalf("late record: %v", err)
	}
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectDone || got.OutcomeRef != "bk_reconciled" {
		t.Fatalf("late record rewrote: %+v", got)
	}
	after, err := d.Claims.Lookup(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if after.Completed || after.Failed {
		t.Fatalf("late record decided the key: %+v", after)
	}
}

// TestRecordTakeoverRaceStorm races the fenced record against
// conversation takeover (24 fresh episodes): every episode must land
// in exactly one legal end state — fresh outcome committed with the
// key decided, or stale marker with the key undecided. Torn states
// (fresh outcome on a mismatched generation, decided key with a
// stale marker, terminal refusal with a decided key) all fail. The
// conversation-row lock serializes the two writers; either side may
// win each episode.
func TestRecordTakeoverRaceStorm(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	m := machine.New(p)
	const episodes = 24
	var done, stale atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < episodes; i++ {
		tn, pr, ct := fixtureTenant(t, d.Store)
		cv := fixtureConv(t, d.Store, tn, pr, ct)
		if _, err := m.Transition(ctx, tn, cv, machine.AcceptInbound, ""); err != nil {
			t.Fatal(err)
		}
		ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
		if err != nil {
			t.Fatal(err)
		}
		key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
		held, out, err := d.Claims.Claim(ctx, key, 10*time.Minute)
		if err != nil || !held {
			t.Fatal(err)
		}
		gen := out.Generation
		w := &ExecuteWorker{Deps: d}
		var rerr, terr atomic.Value
		wg.Add(2)
		go func() {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			if err := w.record(c, tn, ef.ID, key, gen, "", cv,
				ExecOutcome{Status: store.EffectDone, OutcomeRef: "storm-done"}); err != nil {
				rerr.Store(err.Error())
			}
		}()
		go func() {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			if _, err := m.Transition(c, tn, cv, machine.Takeover, "storm"); err != nil {
				terr.Store(err.Error())
			}
		}()
		wg.Wait()
		if v := rerr.Load(); v != nil {
			t.Fatalf("record: %v", v)
		}
		if v := terr.Load(); v != nil {
			t.Fatalf("takeover: %v", v)
		}
		got, err := d.Store.GetEffect(ctx, tn, ef.ID)
		if err != nil {
			t.Fatal(err)
		}
		kout, err := d.Claims.Lookup(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		conv, err := d.Store.GetConversation(ctx, tn, cv)
		if err != nil {
			t.Fatal(err)
		}
		decided := kout.Completed || kout.Failed
		switch {
		case got.Status == store.EffectDone && got.OutcomeRef == "storm-done" && decided:
			done.Add(1) // record won: fresh outcome committed, key decided
		case got.Status == store.EffectUnknown && got.OutcomeRef == "stale_generation:0->1" &&
			!decided && conv.Generation == 1:
			stale.Add(1) // takeover won: stale marker, key undecided
		default:
			t.Fatalf("torn episode: effect=%+v keyDecided=%v convGen=%d",
				got, decided, conv.Generation)
		}
	}
	t.Logf("storm: done=%d stale=%d (either distribution legal, every state checked)",
		done.Load(), stale.Load())
}

// TestSweepReapsStuckNotify: long-queued notifications recover by
// claim state — expired undecided claims route to provider-evidence
// reconciliation, never-claimed keys re-enqueue the send directly,
// and live claims stay with their holder.
func TestSweepReapsStuckNotify(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, d.Store)
	mkNotif := func(t *testing.T) string {
		n, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
		if err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	expired, live, missing := mkNotif(t), mkNotif(t), mkNotif(t)
	old := time.Now().UTC().Add(-time.Hour)
	if _, err := p.Exec(ctx, `UPDATE notifications SET updated_at = $1
		WHERE id IN ($2, $3, $4)`, old, expired, live, missing); err != nil {
		t.Fatal(err)
	}
	ek := idempotency.Key{Tenant: tn, Namespace: NotifyClaimNamespace, Key: expired}
	if held, _, err := d.Claims.Claim(ctx, ek, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	lk := idempotency.Key{Tenant: tn, Namespace: NotifyClaimNamespace, Key: live}
	if held, _, err := d.Claims.Claim(ctx, lk, 10*time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	w := &SweepWorker{Deps: d}
	job := &riverqueue.Job[jobs.SweepArgs]{Args: jobs.SweepArgs{TenantArgs: &t1river.TenantArgs{TenantID: tn}}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, expired); n != 1 {
		t.Fatalf("expired-claim reconcile routes: %d", n)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'notify.send'
		AND args->>'notification_id' = $1`, missing); n != 1 {
		t.Fatalf("never-claimed re-enqueues: %d", n)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE args->>'subject_id' = $1
		OR args->>'notification_id' = $1`, live); n != 0 {
		t.Fatalf("live-claim subject reaped %d jobs (holder owns it)", n)
	}
}

// TestReconcileRoutesRecovery: the worker routes pending/authorized
// effects and queued notifications to the engine exactly when their
// claim needs recovery (expired + undecided). Live and never-claimed
// keys converge silently — the normal paths own them. Routing (not
// recovery semantics) is proven here via the scripted fake; the
// engine tests prove what recovery does.
func TestReconcileRoutesRecovery(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, rec := testDeps(t, p)
	d.LeaseTTL = time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	w := &ReconcileWorker{Deps: d}
	mkJob := func(typ, id string) *riverqueue.Job[jobs.ReconcileArgs] {
		return &riverqueue.Job[jobs.ReconcileArgs]{Args: jobs.ReconcileArgs{
			TenantArgs: &t1river.TenantArgs{TenantID: tn}, SubjectType: typ, SubjectID: id,
		}}
	}
	// Pending + expired claim routes (engine applied = routed).
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	ek := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	if held, _, err := d.Claims.Claim(ctx, ek, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	rec.Effect = ReconcileResolution{Status: store.EffectDone, OutcomeRef: "routed"}
	if err := w.Work(ctx, mkJob(jobs.SubjectEffect, ef.ID)); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Store.GetEffect(ctx, tn, ef.ID); got.Status != store.EffectDone {
		t.Fatalf("expired-claim effect not routed: %+v", got)
	}
	// Pending + live claim converges silently (engine untouched).
	ef2, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	ek2 := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef2.IdempotencyKey}
	if held, _, err := d.Claims.Claim(ctx, ek2, 10*time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	rec.Effect = ReconcileResolution{Status: store.EffectDone, OutcomeRef: "MUST-NOT-APPLY"}
	if err := w.Work(ctx, mkJob(jobs.SubjectEffect, ef2.ID)); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Store.GetEffect(ctx, tn, ef2.ID); got.Status != store.EffectPending {
		t.Fatalf("live-claim effect routed: %+v", got)
	}
	// Pending + never-claimed key converges silently.
	ef3, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, mkJob(jobs.SubjectEffect, ef3.ID)); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Store.GetEffect(ctx, tn, ef3.ID); got.Status != store.EffectPending {
		t.Fatalf("never-claimed effect routed: %+v", got)
	}
	// Queued + expired claim routes; queued + live converges.
	nf, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	nk := idempotency.Key{Tenant: tn, Namespace: NotifyClaimNamespace, Key: nf.ID}
	if held, _, err := d.Claims.Claim(ctx, nk, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	rec.Notification = ReconcileResolution{Status: "delivered", OutcomeRef: "routed"}
	if err := w.Work(ctx, mkJob(jobs.SubjectNotification, nf.ID)); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Store.GetNotification(ctx, tn, nf.ID); got.Status != "delivered" {
		t.Fatalf("expired-claim notification not routed: %+v", got)
	}
	nf2, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	nk2 := idempotency.Key{Tenant: tn, Namespace: NotifyClaimNamespace, Key: nf2.ID}
	if held, _, err := d.Claims.Claim(ctx, nk2, 10*time.Minute); err != nil || !held {
		t.Fatal(err)
	}
	rec.Notification = ReconcileResolution{Status: "delivered", OutcomeRef: "MUST-NOT-APPLY"}
	if err := w.Work(ctx, mkJob(jobs.SubjectNotification, nf2.ID)); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.Store.GetNotification(ctx, tn, nf2.ID); got.Status != "queued" {
		t.Fatalf("live-claim notification routed: %+v", got)
	}
}

// TestReconcileAppliesRefused: the R2 stale-terminal resolution
// applies verbatim — a confirmed-not-re-executable effect lands
// refused, never rewritten to failed.
func TestReconcileAppliesRefused(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, rec := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetEffectOutcome(ctx, tn, ef.ID, store.EffectUnknown, "stale_generation:0->1"); err != nil {
		t.Fatal(err)
	}
	rec.Effect = ReconcileResolution{Status: store.EffectRefused, OutcomeRef: "stale:0->1"}
	w := &ReconcileWorker{Deps: d}
	job := &riverqueue.Job[jobs.ReconcileArgs]{Args: jobs.ReconcileArgs{
		TenantArgs:  &t1river.TenantArgs{TenantID: tn},
		SubjectType: jobs.SubjectEffect, SubjectID: ef.ID,
	}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectRefused || got.OutcomeRef != "stale:0->1" {
		t.Fatalf("refused not applied verbatim: %+v", got)
	}
}
