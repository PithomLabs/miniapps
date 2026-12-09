package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// gateExecutor blocks Execute until released, counting calls. The
// entered channel fires on entry (deterministic barrier: no sleeps,
// no scheduling assumptions).
type gateExecutor struct {
	entered  chan struct{}
	release  chan struct{}
	outcome  ExecOutcome
	enteredF atomic.Bool
	calls    atomic.Int64
}

func (g *gateExecutor) Execute(ctx context.Context, tenant string, ef *store.Effect) (ExecOutcome, error) {
	g.calls.Add(1)
	if g.enteredF.CompareAndSwap(false, true) {
		close(g.entered)
	}
	select {
	case <-ctx.Done():
		return ExecOutcome{}, ctx.Err()
	case <-g.release:
		return g.outcome, nil
	}
}

// TestForcedTakeoverRace is the A-13 fencing proof: delay the provider
// call, take over mid-flight, and assert the late completion records
// typed stale_generation while the provider runs at most once.
func TestForcedTakeoverRace(t *testing.T) {
	p := testPool(t)
	d, _, _, _, _, _ := testDeps(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, d.Store)
	cv := fixtureConv(t, d.Store, tn, pr, ct)
	m := machine.New(p)
	if _, err := m.Transition(ctx, tn, cv, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	ef, err := d.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	gate := &gateExecutor{
		entered: make(chan struct{}), release: make(chan struct{}),
		outcome: ExecOutcome{Status: store.EffectDone, OutcomeRef: "bk_late"},
	}
	d.Executor = gate
	d.Authorizer = &fakeAuthorizer{Decide: func() (AuthDecision, error) {
		return AuthDecision{Allow: true}, nil
	}}
	w := &ExecuteWorker{Deps: d}
	job := &riverqueue.Job[jobs.ExecuteArgs]{Args: jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{TenantID: tn}, EffectID: ef.ID,
	}}
	done := make(chan error, 1)
	go func() { done <- w.Work(ctx, job) }()
	// Wait for the executor to block mid-flight (barrier, not sleep).
	select {
	case <-gate.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("executor never entered")
	}
	// Take over mid-flight: gen 0 -> 1. The in-flight execution is now
	// stale; its late completion must say so.
	if _, err := m.Transition(ctx, tn, cv, machine.Takeover, "forced race"); err != nil {
		t.Fatal(err)
	}
	close(gate.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("work: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("worker never returned")
	}
	if gate.calls.Load() != 1 {
		t.Fatalf("provider calls: %d (at most once)", gate.calls.Load())
	}
	got, err := d.Store.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.EffectRefused {
		t.Fatalf("late completion recorded %s, want refused", got.Status)
	}
	want := "stale_generation:0->1"
	if got.OutcomeRef != want {
		t.Fatalf("outcome ref %q, want %q", got.OutcomeRef, want)
	}
	// A racing re-execution converges on the refusal (no second call).
	if err := w.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	if gate.calls.Load() != 1 {
		t.Fatalf("provider calls after replay: %d", gate.calls.Load())
	}
}
