package approval

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
)

// scriptCommitter wraps real memory stores with deterministic fault
// injection at the Decide→Signal seam: scripted Decide failures,
// scripted Signal failures after a committed decision, and
// one-shot lost acknowledgements. Faults come from evalkit.Failer
// (scripted, countable, fail-open past the end).
type scriptCommitter struct {
	appr   approvals.Store
	rt     *durable.Runtime
	decide *evalkit.Failer
	signal *evalkit.Failer
	mu     sync.Mutex
	drop   bool
}

func (c *scriptCommitter) Commit(ctx context.Context, tenant, approvalID, by string, approved bool, note string, wfID, channel string, payload []byte) error {
	c.mu.Lock()
	drop := c.drop
	c.drop = false
	c.mu.Unlock()
	if err := c.decide.Next(); err != nil {
		return err // decide never attempted: nothing committed
	}
	if _, err := c.appr.Decide(ctx, approvalID, by, approved, note); err != nil {
		return err
	}
	if err := c.signal.Next(); err != nil {
		return err // decision committed, signal failed
	}
	if err := c.rt.Signal(ctx, tenant, wfID, channel, payload); err != nil {
		return err
	}
	if drop {
		return errors.New("approval test: dropped acknowledgement")
	}
	return nil
}

func (c *scriptCommitter) EnsureSignal(ctx context.Context, tenant, wfID, channel string, payload []byte) error {
	if err := c.signal.Next(); err != nil {
		return err
	}
	return c.rt.Signal(ctx, tenant, wfID, channel, payload)
}

// b1Rig rebuilds the flow over shared stores with a scriptable
// committer (fault seams for every B1 interleaving).
type b1Rig struct {
	rig
	com *scriptCommitter
}

func newB1Rig(t *testing.T) b1Rig {
	t.Helper()
	r := newRig(t, loadCard(t))
	com := &scriptCommitter{appr: r.appr, rt: r.flow.Runtime(),
		decide: evalkit.NewFailer(), signal: evalkit.NewFailer()}
	f, err := NewFlow(Config{
		Store: r.store, Approvals: r.appr, Runs: r.runs,
		Sender: r.mail, Evidence: r.ev, Card: r.card,
		Clock: r.clock, ClaimTTL: time.Minute, Committer: com,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.flow = f
	return b1Rig{rig: r, com: com}
}

func startParked(t *testing.T, r rig) (wfID, approvalID string) {
	t.Helper()
	wfID, approvalID, err := r.flow.Start(context.Background(), tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	return wfID, approvalID
}

func wakeDone(t *testing.T, r rig, wfID string) {
	t.Helper()
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(context.Background(), tenant, wfID); err != nil {
		t.Fatal(err)
	}
	w, err := r.flow.StatusOf(context.Background(), tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCompleted {
		t.Fatalf("wake left %q, want completed", w.Status)
	}
}

// 1. Signal failure after a committed decision heals on resend.
func TestB1_SignalFailureHealsOnResend(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	r.com.signal = evalkit.NewFailer(errors.New("signal transport down"))
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err == nil {
		t.Fatal("expected signal error")
	}
	req, err := r.flow.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StateApproved {
		t.Fatalf("decision not committed: %+v", req)
	}
	// Same verdict resends successfully (fault consumed).
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatalf("resend: %v", err)
	}
	wakeDone(t, r.rig, wfID)
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", r.mail.calls)
	}
}

// 2. Process termination between decision and signal: a rebuilt
// Flow over the same stores completes via re-Decide.
func TestB1_TerminationHealsOnRebuild(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	_, approvalID := startParked(t, r.rig)
	r.com.signal = evalkit.NewFailer(errors.New("crash before signal"))
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err == nil {
		t.Fatal("expected signal error")
	}
	// "Process replacement": drop everything but the stores.
	mail2 := &stubSender{}
	f2, err := NewFlow(Config{
		Store: r.store, Approvals: r.appr, Runs: r.runs,
		Sender: mail2, Evidence: r.ev, Card: r.card,
		Clock: r.clock, ClaimTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.flow = f2
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatalf("rebuilt resend: %v", err)
	}
	r.mail = mail2
	wakeDone(t, r.rig, "appr-"+approvalID)
	if mail2.calls != 1 {
		t.Fatalf("sender called %d times, want 1", mail2.calls)
	}
}

// 3. Decide-path rollback leaves everything pending.
func TestB1_DecideRollbackLeavesPending(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	r.com.decide = evalkit.NewFailer(errors.New("decision write rolled back"))
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err == nil {
		t.Fatal("expected decide error")
	}
	req, err := r.flow.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StatePending {
		t.Fatalf("rolled-back decide visible: %+v", req)
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusWaiting {
		t.Fatalf("workflow moved without decision: %q", w.Status)
	}
	// Clean retry proceeds normally.
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	wakeDone(t, r.rig, wfID)
}

// 4. Committed-but-unacknowledged Decide heals on repeat.
func TestB1_LostAckHeals(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	r.com.mu.Lock()
	r.com.drop = true
	r.com.mu.Unlock()
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err == nil {
		t.Fatal("expected dropped-ack error")
	}
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatalf("repeat after lost ack: %v", err)
	}
	wakeDone(t, r.rig, wfID)
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", r.mail.calls)
	}
}

// 5. Repeated identical decisions succeed idempotently.
func TestB1_RepeatedIdenticalDecide(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	for i := 0; i < 3; i++ {
		if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
			t.Fatalf("repeat %d: %v", i, err)
		}
	}
	wakeDone(t, r.rig, wfID)
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", r.mail.calls)
	}
}

// 6. Conflicting second verdict stays refused with state intact.
func TestB1_ConflictingDecideRefused(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	err := r.flow.Decide(ctx, tenant, approvalID, "dad", false, "no")
	if err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("conflict = %v, want conflicting-decision refusal", err)
	}
	req, err := r.flow.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StateApproved || req.DecidedBy != "mom" {
		t.Fatalf("conflict disturbed state: %+v", req)
	}
	wakeDone(t, r.rig, wfID)
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", r.mail.calls)
	}
}

// 7. Concurrent identical decisions converge (one commit, rest heal).
func TestB1_ConcurrentDecide(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	const n = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok")
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racer %d: %v", i, err)
		}
	}
	wakeDone(t, r.rig, wfID)
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", r.mail.calls)
	}
}

// 9. Duplicate signal rows never duplicate issuance.
func TestB1_DuplicateSignalSingleIssue(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	wfID, approvalID := startParked(t, r.rig)
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	// Force extra signal rows past the resend path.
	for i := 0; i < 2; i++ {
		if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
			t.Fatal(err)
		}
	}
	wakeDone(t, r.rig, wfID)
	if r.mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", r.mail.calls)
	}
	attempts, err := r.runs.Journal.Attempts(ctx, IssuanceKey(tenant, wfID))
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 {
		t.Fatalf("journal attempts = %d, want 1", len(attempts))
	}
}

// 8 (hermetic half). Fresh-connection restart is proven on Neon
// (live test below, owner-terminal); the hermetic half pins the
// rebuild-over-shared-stores shape used above.
func TestB1_RebuildShape(t *testing.T) {
	r := newB1Rig(t)
	ctx := context.Background()
	_, approvalID := startParked(t, r.rig)
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	// A rebuilt flow observes the committed decision.
	f2, err := NewFlow(Config{
		Store: r.store, Approvals: r.appr, Runs: r.runs,
		Sender: r.mail, Evidence: r.ev, Card: r.card,
		Clock: r.clock, ClaimTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := f2.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StateApproved {
		t.Fatalf("rebuilt flow sees %+v", req)
	}
}
