package worker

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

func pollJob(tenant, run string, attempt int) *riverqueue.Job[jobs.PollArgs] {
	return &riverqueue.Job[jobs.PollArgs]{Args: jobs.PollArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tenant}, RunID: run, Attempt: attempt,
	}}
}

func TestPollChainsAndDeadLetters(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	rn, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.UpdateAgentRun(ctx, tn, rn.ID, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	w := &PollWorker{Deps: d}
	if err := w.Work(ctx, pollJob(tn, rn.ID, 1)); err != nil {
		t.Fatal(err)
	}
	// Chained poll scheduled with attempt+1; lease refreshed.
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.poll'
		AND args->>'run_id' = $1 AND (args->>'attempt')::int = 2`, rn.ID); n != 1 {
		t.Fatalf("chained polls: %d", n)
	}
	got, err := d.Store.GetAgentRun(ctx, tn, rn.ID)
	if err != nil || got.LeaseUntil == nil {
		t.Fatalf("lease: %+v %v", got, err)
	}
	// Terminal runs converge silently.
	if err := d.Store.UpdateAgentRun(ctx, tn, rn.ID, store.RunSucceeded, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, pollJob(tn, rn.ID, 2)); err != nil {
		t.Fatalf("terminal poll: %v", err)
	}
	isCancel(t, w.Work(ctx, pollJob(tn, "rn_nobody", 1)))
	// Past-deadline run dead-letters with evidence + escalation.
	rn2, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	if _, err := p.Exec(ctx, `UPDATE agent_runs SET status = 'running',
		deadline = $1 WHERE id = $2`, past, rn2.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, pollJob(tn, rn2.ID, 1)); err != nil {
		t.Fatal(err)
	}
	got2, err := d.Store.GetAgentRun(ctx, tn, rn2.ID)
	if err != nil || got2.Status != store.RunDeadLetter {
		t.Fatalf("dead run: %+v %v", got2, err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM interaction_events
		WHERE conversation_id = $1 AND kind = $2`, cv, DeadLetterEventKind); n != 1 {
		t.Fatalf("dead-letter events: %d", n)
	}
}

func TestExecuteHappyAndReplay(t *testing.T) {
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
	exec.Outcome = ExecOutcome{Status: store.EffectDone, OutcomeRef: "bk_1", ReceiptID: mk(t, "rc")}
	w := &ExecuteWorker{Deps: d}
	mkJob := func() *riverqueue.Job[jobs.ExecuteArgs] {
		return &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
			TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
		}}
	}
	if err := w.Work(ctx, mkJob()); err != nil {
		t.Fatal(err)
	}
	got, err := d.Store.GetEffect(ctx, tn, ef.ID)
	if err != nil || got.Status != store.EffectDone || got.OutcomeRef != "bk_1" {
		t.Fatalf("effect: %+v %v", got, err)
	}
	if _, err := d.Store.GetReceipt(ctx, tn, exec.Outcome.ReceiptID); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	// Replay: second execution converges without re-executing.
	exec.Outcome = ExecOutcome{Status: store.EffectDone, OutcomeRef: "OTHER"}
	if err := w.Work(ctx, mkJob()); err != nil {
		t.Fatal(err)
	}
	if exec.Calls.Load() != 1 {
		t.Fatalf("executor calls: %d", exec.Calls.Load())
	}
	got, _ = d.Store.GetEffect(ctx, tn, ef.ID)
	if got.OutcomeRef != "bk_1" {
		t.Fatalf("replay rewrote: %+v", got)
	}
	_ = authz
}

func TestExecuteRefusalAndUnknown(t *testing.T) {
	p := testPool(t)
	d, _, authz, exec, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	w := &ExecuteWorker{Deps: d}
	mkJob := func(id string) *riverqueue.Job[jobs.ExecuteArgs] {
		return &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
			TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: id,
		}}
	}
	// Refused authorization: terminal, decided, executor untouched.
	authz.Decide = func() (AuthDecision, error) { return AuthDecision{Reason: "stale_generation"}, nil }
	efR, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, mkJob(efR.ID)); err != nil {
		t.Fatal(err)
	}
	got, _ := d.Store.GetEffect(ctx, tn, efR.ID)
	if got.Status != store.EffectRefused || got.OutcomeRef != "stale_generation" {
		t.Fatalf("refused: %+v", got)
	}
	if exec.Calls.Load() != 0 {
		t.Fatal("executor ran past refusal")
	}
	// UNKNOWN: domain row marked, reconcile enqueued, K6 key undecided.
	authz.Decide = func() (AuthDecision, error) { return AuthDecision{Allow: true}, nil }
	exec.Outcome = ExecOutcome{Status: store.EffectUnknown, OutcomeRef: "provref-1"}
	efU, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, mkJob(efU.ID)); err != nil {
		t.Fatal(err)
	}
	got, _ = d.Store.GetEffect(ctx, tn, efU.ID)
	if got.Status != store.EffectUnknown {
		t.Fatalf("unknown: %+v", got)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, efU.ID); n != 1 {
		t.Fatalf("reconcile jobs: %d", n)
	}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: efU.IdempotencyKey}
	out, err := d.Claims.Lookup(ctx, key)
	if err != nil || out.Completed || out.Failed {
		t.Fatalf("unknown decided the key: %+v %v", out, err)
	}
}

func TestExecuteFencedStandDown(t *testing.T) {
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
	w := &ExecuteWorker{Deps: d}
	key := idempotency.Key{Tenant: tn, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	// Direct record() with a stale generation: stands down silently —
	// no domain write, no K6 decision.
	if err := w.record(ctx, tn, ef.ID, key, 999,
		"", "", ExecOutcome{Status: store.EffectDone, OutcomeRef: "x"}); err != nil {
		t.Fatalf("stale record: %v", err)
	}
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectPending {
		t.Fatalf("stale wrote: %+v", got)
	}
	if _, err := d.Claims.Lookup(ctx, key); err != idempotency.ErrNoClaim {
		t.Fatalf("stale decided key: %v", err)
	}
}

func TestNotifyDelivery(t *testing.T) {
	p := testPool(t)
	d, _, _, _, send, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, d.Store)
	n, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	w := &NotifyWorker{Deps: d}
	mkJob := func(id string) *riverqueue.Job[jobs.NotifyArgs] {
		return &riverqueue.Job[jobs.NotifyArgs]{Args: jobs.NotifyArgs{
			TenantArgs: &t1river.TenantArgs{TenantID: tn}, NotificationID: id,
		}}
	}
	send.Outcome = SendOutcome{Status: "delivered", ProviderRef: "p1"}
	if err := w.Work(ctx, mkJob(n.ID)); err != nil {
		t.Fatal(err)
	}
	got, _ := d.Store.GetNotification(ctx, tn, n.ID)
	if got.Status != "delivered" || got.Attempts != 1 {
		t.Fatalf("sent: %+v", got)
	}
	// Replay converges without re-sending.
	if err := w.Work(ctx, mkJob(n.ID)); err != nil {
		t.Fatal(err)
	}
	if send.Calls.Load() != 1 {
		t.Fatalf("sender calls: %d", send.Calls.Load())
	}
	isCancel(t, w.Work(ctx, mkJob("nf_nobody")))
	// UNKNOWN path.
	n2, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	send.Outcome = SendOutcome{Status: "unknown", ProviderRef: "u1"}
	if err := w.Work(ctx, mkJob(n2.ID)); err != nil {
		t.Fatal(err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'reconcile.unknown'
		AND args->>'subject_id' = $1`, n2.ID); n != 1 {
		t.Fatalf("reconcile jobs: %d", n)
	}
}

func TestSweepReapsAndDeadLetters(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	if _, err := d.Mach.Transition(ctx, tn, cv, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	rn, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.UpdateAgentRun(ctx, tn, rn.ID, store.RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	if err := d.Store.TouchRun(ctx, tn, rn.ID, &past); err != nil {
		t.Fatal(err)
	}
	w := &SweepWorker{Deps: d}
	job := &riverqueue.Job[jobs.SweepArgs]{Args: jobs.SweepArgs{TenantArgs: &t1river.TenantArgs{TenantID: tn}}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	// Expired lease, no deadline: requeued + lease refreshed.
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.dispatch'
		AND args->>'run_id' = $1`, rn.ID); n != 1 {
		t.Fatalf("requeue: %d", n)
	}
	got, _ := d.Store.GetAgentRun(ctx, tn, rn.ID)
	if got.LeaseUntil == nil || got.LeaseUntil.Before(time.Now().UTC()) {
		t.Fatalf("lease not refreshed: %+v", got)
	}
	// Past deadline: dead-letter + escalated conv.
	rn2, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE agent_runs SET status = 'running',
		lease_until = $1, deadline = $1 WHERE id = $2`, past, rn2.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	got2, _ := d.Store.GetAgentRun(ctx, tn, rn2.ID)
	if got2.Status != store.RunDeadLetter {
		t.Fatalf("dead run: %+v", got2)
	}
	conv, _ := d.Store.GetConversation(ctx, tn, cv)
	if conv.State != store.ConvNeedsOwner {
		t.Fatalf("conv not escalated: %+v", conv)
	}
}

func TestReconcileRouting(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, rec := testDeps(t, p)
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
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetEffectOutcome(ctx, tn, ef.ID, store.EffectUnknown, "u1"); err != nil {
		t.Fatal(err)
	}
	rec.Effect = ReconcileResolution{Status: store.EffectDone, OutcomeRef: "bk_9"}
	if err := w.Work(ctx, mkJob(jobs.SubjectEffect, ef.ID)); err != nil {
		t.Fatal(err)
	}
	got, _ := d.Store.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectDone || got.OutcomeRef != "bk_9" {
		t.Fatalf("resolved: %+v", got)
	}
	// Resolved subjects converge silently.
	if err := w.Work(ctx, mkJob(jobs.SubjectEffect, ef.ID)); err != nil {
		t.Fatalf("converged: %v", err)
	}
	isCancel(t, w.Work(ctx, mkJob("bogus", "x")))
	isCancel(t, w.Work(ctx, mkJob(jobs.SubjectEffect, "ef_nobody")))
	// Notification resolutions map to domain-native statuses.
	rec.Notification = ReconcileResolution{Status: "delivered", OutcomeRef: "p9"}
	nf, err := d.Store.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetNotificationOutcome(ctx, tn, nf.ID, "unknown", "u0"); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, mkJob(jobs.SubjectNotification, nf.ID)); err != nil {
		t.Fatal(err)
	}
	gotn, err := d.Store.GetNotification(ctx, tn, nf.ID)
	if err != nil || gotn.Status != "delivered" {
		t.Fatalf("notification apply: %+v %v", gotn, err)
	}
}

func TestRunnerEndToEnd(t *testing.T) {
	p := testPool(t)
	d, wake, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	rn, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.PollInterval = 50 * time.Millisecond
	runner, err := BuildRunner(p, d.Auth, d, RunnerConfig{AgentConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(context.Background())
	defer stop()
	runErr := make(chan error, 1)
	go func() { runErr <- runner.Start(runCtx) }()
	defer func() {
		stop()
		select {
		case <-runErr:
		case <-time.After(20 * time.Second):
			t.Error("runner did not stop")
		}
	}()
	args := &jobs.DispatchArgs{TenantArgs: &t1river.TenantArgs{},
		RunID: rn.ID, ConversationID: cv}
	if _, err := t1river.Enqueue(ctx, runner.Client(), d.Auth, tn, args, nil); err != nil {
		t.Fatal(err)
	}
	// NOTE: packages share one test database, so the runner may also
	// pick up leftover jobs from earlier tests (all converge safely:
	// terminal runs noop). Assertions below are scoped to THIS run.
	deadline := time.Now().Add(30 * time.Second)
	for {
		got, err := d.Store.GetAgentRun(ctx, tn, rn.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == store.RunRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run never dispatched through the runner: %+v", got)
		}
		time.Sleep(50 * time.Millisecond)
	}
	found := false
	for _, entry := range wake.JournalSnapshot() {
		if entry[0] == tn && entry[1] == rn.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("wake never fired for this run through the runner")
	}
	// The chained poll lands just after the wake; poll for it.
	pollDeadline := time.Now().Add(30 * time.Second)
	for {
		if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.poll'
			AND args->>'run_id' = $1`, rn.ID); n == 1 {
			break
		} else if time.Now().After(pollDeadline) {
			t.Fatalf("chained polls: %d", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestReplayDeadRun(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	rn, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayDeadRun(ctx, d, d.Auth, tn, rn.ID); err == nil {
		t.Fatal("live run replayed")
	}
	if err := d.Store.UpdateAgentRun(ctx, tn, rn.ID, store.RunDeadLetter, nil, "test"); err != nil {
		t.Fatal(err)
	}
	next, err := ReplayDeadRun(ctx, d, d.Auth, tn, rn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if next == rn.ID {
		t.Fatal("replay rewrote the dead row")
	}
	got, err := d.Store.GetAgentRun(ctx, tn, next)
	if err != nil || got.Status != store.RunPending || got.ConversationID != cv {
		t.Fatalf("successor: %+v %v", got, err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.dispatch'
		AND args->>'run_id' = $1`, next); n != 1 {
		t.Fatalf("replay dispatch: %d", n)
	}
	old, err := d.Store.GetAgentRun(ctx, tn, rn.ID)
	if err != nil || old.Status != store.RunDeadLetter {
		t.Fatalf("dead row moved: %+v %v", old, err)
	}
}

func TestMigrationVersionsPinned(t *testing.T) {
	p := testPool(t)
	vers, err := t1river.MigrationVersions(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(vers) == 0 {
		t.Fatal("no river migrations listed")
	}
	t.Logf("river migrations: %d versions", len(vers))
	for _, v := range vers {
		t.Logf("river migration version %d", v.Version)
	}
}

func TestFencingMiddlewareWithCoreAuth(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, d.Store)
	mw, err := t1river.NewFencingMiddleware(t1river.FencingConfig{
		Auth: d.Auth, Claims: d.Claims, LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	mkRow := func(tenant string) *rivertype.JobRow {
		return &rivertype.JobRow{ID: 1, Kind: "agent.dispatch",
			EncodedArgs: []byte(`{"tenant_id":` + strconv.Quote(tenant) + `}`)}
	}
	ran := false
	if err := mw.Work(ctx, mkRow(tn), func(context.Context) error { ran = true; return nil }); err != nil {
		t.Fatalf("known tenant: %v", err)
	}
	if !ran {
		t.Fatal("inner did not run")
	}
	isCancel(t, mw.Work(ctx, mkRow("tn_nobody"), func(context.Context) error {
		t.Fatal("inner ran for unknown tenant")
		return nil
	}))
}
