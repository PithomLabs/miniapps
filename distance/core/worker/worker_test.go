package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
	idSeq    atomic.Int64
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := db.Migrate(ctx, dsn); err != nil {
			poolErr = err
			return
		}
		pool, poolErr = pgxpool.New(ctx, dsn)
	})
	if poolErr != nil {
		t.Fatalf("pool: %v", poolErr)
	}
	return pool
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

func mk(t *testing.T, prefix string) string {
	t.Helper()
	n := idSeq.Add(1)
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, t.Name())
	return fmt.Sprintf("%s_%s_%d", prefix, name, n)
}

// fakeGate denies when Deny is set.
type fakeGate struct{ Deny error }

func (g *fakeGate) AuthorizeDispatch(context.Context, string, string) error { return g.Deny }

// fakeAuthorizer scripts decisions. Calls is atomic: the e2e runner
// executes jobs on River goroutines while tests assert.
type fakeAuthorizer struct {
	Decide func() (AuthDecision, error)
	Calls  atomic.Int64
}

func (f *fakeAuthorizer) Authorize(context.Context, string, string, string) (AuthDecision, error) {
	f.Calls.Add(1)
	return f.Decide()
}

// fakeExecutor scripts outcomes. Calls is atomic (see fakeAuthorizer).
type fakeExecutor struct {
	Outcome ExecOutcome
	Err     error
	Calls   atomic.Int64
}

func (f *fakeExecutor) Execute(context.Context, string, *store.Effect) (ExecOutcome, error) {
	f.Calls.Add(1)
	return f.Outcome, f.Err
}

// fakeSender scripts deliveries. Calls is atomic (see fakeAuthorizer).
type fakeSender struct {
	Outcome SendOutcome
	Err     error
	Calls   atomic.Int64
}

func (f *fakeSender) Send(context.Context, string, *store.Notification) (SendOutcome, error) {
	f.Calls.Add(1)
	return f.Outcome, f.Err
}

// fakeReconciler scripts resolutions.
type fakeReconciler struct {
	Effect       ReconcileResolution
	Notification ReconcileResolution
	Err          error
}

func (f *fakeReconciler) ReconcileEffect(context.Context, string, string) (ReconcileResolution, error) {
	return f.Effect, f.Err
}

func (f *fakeReconciler) ReconcileNotification(context.Context, string, string) (ReconcileResolution, error) {
	return f.Notification, f.Err
}

// testDeps wires Deps with Memory claims + fakes. Returns deps and the
// fakes for assertions.
func testDeps(t *testing.T, p *pgxpool.Pool) (*Deps, *FakeWaker, *fakeAuthorizer, *fakeExecutor, *fakeSender, *fakeReconciler) {
	t.Helper()
	s := store.New(p)
	client, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	wake := &FakeWaker{}
	authz := &fakeAuthorizer{Decide: func() (AuthDecision, error) { return AuthDecision{Allow: true}, nil }}
	exec := &fakeExecutor{}
	send := &fakeSender{}
	rec := &fakeReconciler{}
	d := &Deps{
		Pool: p, Store: s, Mach: machine.New(p),
		Claims: idempotency.NewMemory(), Client: client,
		Auth: auth.CoreTenantAuth{Store: s},
		Wake: wake, Authorizer: authz, Executor: exec, Sender: send, Reconciler: rec,
		PollInterval: time.Hour, WakeTimeout: 5 * time.Second, LeaseTTL: 10 * time.Minute,
	}
	return d, wake, authz, exec, send, rec
}

func fixtureTenant(t *testing.T, s *store.Store) (tenant, project, contact string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tenant = mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tenant, "t"); err != nil {
		t.Fatal(err)
	}
	project = mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, project, "p"); err != nil {
		t.Fatal(err)
	}
	contact = mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, contact, "c"); err != nil {
		t.Fatal(err)
	}
	return tenant, project, contact
}

func fixtureConv(t *testing.T, s *store.Store, tenant, project, contact string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	cv := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, cv, project, contact); err != nil {
		t.Fatal(err)
	}
	return cv
}

func count(t *testing.T, p *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	var n int
	if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func isCancel(t *testing.T, err error) {
	t.Helper()
	var ce *riverqueue.JobCancelError
	if !errors.As(err, &ce) {
		t.Fatalf("want JobCancel, got %v", err)
	}
}

func dispatchJob(tenant, run, conv string) *riverqueue.Job[jobs.DispatchArgs] {
	return &riverqueue.Job[jobs.DispatchArgs]{Args: jobs.DispatchArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tenant}, RunID: run, ConversationID: conv,
	}}
}

func TestDispatchHappyPath(t *testing.T) {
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
	w := &DispatchWorker{Deps: d}
	if err := w.Work(ctx, dispatchJob(tn, rn.ID, cv)); err != nil {
		t.Fatal(err)
	}
	got, err := d.Store.GetAgentRun(ctx, tn, rn.ID)
	if err != nil || got.Status != store.RunRunning || got.LeaseUntil == nil {
		t.Fatalf("run: %+v %v", got, err)
	}
	if wake.Calls() != 1 {
		t.Fatalf("wake calls: %d", wake.Calls())
	}
	// First call (empty tenant) must have failed closed, not dispatched.
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.poll' AND args->>'run_id' = $1`, rn.ID); n != 1 {
		t.Fatalf("poll jobs: %d", n)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM run_attempts WHERE run_id = $1`, rn.ID); n != 1 {
		t.Fatalf("attempts: %d", n)
	}
}

func TestDispatchTerminalAndUnknown(t *testing.T) {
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
	w := &DispatchWorker{Deps: d}
	mkJob := func(run string) *riverqueue.Job[jobs.DispatchArgs] {
		return dispatchJob(tn, run, cv)
	}
	if err := d.Store.UpdateAgentRun(ctx, tn, rn.ID, store.RunSucceeded, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := w.Work(ctx, mkJob(rn.ID)); err != nil {
		t.Fatalf("terminal run: %v", err)
	}
	if wake.Calls() != 0 {
		t.Fatal("woke for terminal run")
	}
	isCancel(t, w.Work(ctx, mkJob("rn_nobody")))
}

func TestDispatchWakeFailureRetries(t *testing.T) {
	p := testPool(t)
	d, wake, _, _, _, _ := testDeps(t, p)
	wake.Fail = ErrWakeDown
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	rn, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := &DispatchWorker{Deps: d}
	if err := w.Work(ctx, dispatchJob(tn, rn.ID, cv)); !errors.Is(err, ErrWakeDown) {
		t.Fatalf("wake failure: %v", err)
	}
	var outcome string
	err = p.QueryRow(ctx, `SELECT outcome FROM run_attempts WHERE run_id = $1`, rn.ID).Scan(&outcome)
	if err != nil || outcome != "wake-failed" {
		t.Fatalf("attempt outcome: %q %v", outcome, err)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.poll' AND args->>'run_id' = $1`, rn.ID); n != 0 {
		t.Fatalf("poll scheduled despite failed wake: %d", n)
	}
}

func TestDispatchExhaustionDeadLetters(t *testing.T) {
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
	for i := 0; i < DispatchMaxAttempts; i++ {
		if _, err := d.Store.CreateNextAttempt(ctx, tn, mk(t, "at"), rn.ID); err != nil {
			t.Fatal(err)
		}
	}
	w := &DispatchWorker{Deps: d}
	if err := w.Work(ctx, dispatchJob(tn, rn.ID, cv)); err != nil {
		t.Fatalf("exhaustion: %v", err)
	}
	got, err := d.Store.GetAgentRun(ctx, tn, rn.ID)
	if err != nil || got.Status != store.RunDeadLetter {
		t.Fatalf("run: %+v %v", got, err)
	}
	if wake.Calls() != 0 {
		t.Fatal("woke past exhaustion")
	}
	if n := count(t, p, `SELECT COUNT(*) FROM interaction_events WHERE conversation_id = $1 AND kind = $2`, cv, DeadLetterEventKind); n != 1 {
		t.Fatalf("dead-letter events: %d", n)
	}
}

func TestDispatchGateDenial(t *testing.T) {
	p := testPool(t)
	d, wake, _, _, _, _ := testDeps(t, p)
	d.Gate = &fakeGate{Deny: errors.New("budget exhausted")}
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	rn, err := d.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := &DispatchWorker{Deps: d}
	if err := w.Work(ctx, dispatchJob(tn, rn.ID, cv)); err == nil {
		t.Fatal("denied dispatch succeeded")
	}
	if wake.Calls() != 0 {
		t.Fatal("woke past gate denial")
	}
	got, err := d.Store.GetAgentRun(ctx, tn, rn.ID)
	if err != nil || got.Status != store.RunPending {
		t.Fatalf("run moved past denial: %+v %v", got, err)
	}
}
