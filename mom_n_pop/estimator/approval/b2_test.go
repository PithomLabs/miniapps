package approval

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
)

func ambErr() error {
	return &providerkit.Error{Ambiguous: true, Code: "transport"}
}

func startDecided(t *testing.T, r rig) (wfID string) {
	t.Helper()
	ctx := context.Background()
	wfID, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	return wfID
}

func journalState(t *testing.T, r rig, wfID string) minirun.Effect {
	t.Helper()
	eff, err := r.runs.Journal.Lookup(context.Background(), IssuanceKey(tenant, wfID))
	if err != nil {
		t.Fatal(err)
	}
	return eff
}

// Acceptance lost in transit journals UNKNOWN and parks (never FAILED).
func TestB2_AmbiguousParksUnknown(t *testing.T) {
	r := newRig(t, loadCard(t))
	r.mail.ambiguous = ambErr()
	ctx := context.Background()
	wfID := startDecided(t, r)
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	if st := journalState(t, r, wfID).State; st != journal.StateUnknown {
		t.Fatalf("journal = %q, want UNKNOWN", st)
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusWaiting {
		t.Fatalf("workflow = %q, want parked waiting", w.Status)
	}
}

// Crash after provider acceptance, before local confirmation:
// reconcile finds the recorded send, completes with one send.
func TestB2_CrashAfterAcceptanceReconciles(t *testing.T) {
	r := newRig(t, loadCard(t))
	r.mail.ambiguous = ambErr()
	ctx := context.Background()
	wfID := startDecided(t, r)
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	// "Restart": rebuilt flow, same stores.
	mail2 := &stubSender{}
	f2, err := NewFlow(Config{
		Store: r.store, Approvals: r.appr, Runs: r.runs,
		Sender: mail2, Evidence: r.ev, Card: r.card,
		Clock: r.clock, ClaimTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The provider recorded the acceptance; reconcile confirms it.
	mail2.refs = r.mail.refs
	out, err := f2.ReconcileIssuance(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if out != "confirmed" {
		t.Fatalf("reconcile = %q, want confirmed", out)
	}
	preCrashSends := r.mail.calls
	r.flow = f2
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCompleted {
		t.Fatalf("status = %q", w.Status)
	}
	if preCrashSends != 1 || mail2.calls != 0 {
		t.Fatalf("sends pre/post = %d/%d, want 1/0", preCrashSends, mail2.calls)
	}
}

// Reconcile confirming failure terminates honestly with no resend.
func TestB2_ReconcileConfirmsFailure(t *testing.T) {
	r := newRig(t, loadCard(t))
	r.mail.ambiguous = ambErr()
	ctx := context.Background()
	wfID := startDecided(t, r)
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	r.mail.query = map[string]DeliveryState{issuanceProviderKey(tenant, wfID): DeliveryFailed}
	out, err := r.flow.ReconcileIssuance(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if out != "failed" {
		t.Fatalf("reconcile = %q, want failed", out)
	}
	for i := 0; i < 6; i++ {
		r.advance(2 * time.Minute)
		_ = r.flow.Resume(ctx, tenant, wfID)
		w, err := r.flow.StatusOf(ctx, tenant, wfID)
		if err != nil {
			t.Fatal(err)
		}
		if w.Status == durable.StatusFailed {
			break
		}
		if w.Status == durable.StatusCompleted {
			t.Fatal("reconciled-failed issuance must not complete")
		}
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusFailed {
		t.Fatalf("status = %q, want failed", w.Status)
	}
	if r.mail.calls != 1 {
		t.Fatalf("provider calls = %d, want exactly 1 (no resend)", r.mail.calls)
	}
}

// Indeterminate reconcile holds with zero state change, repeatably.
func TestB2_ReconcileIndeterminateHolds(t *testing.T) {
	r := newRig(t, loadCard(t))
	r.mail.ambiguous = ambErr()
	ctx := context.Background()
	wfID := startDecided(t, r)
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	// Provider has no record under a DIFFERENT key world: force
	// indeterminate by clearing the recorded send.
	r.mail.refs = map[string]string{}
	for i := 0; i < 2; i++ {
		out, err := r.flow.ReconcileIssuance(ctx, tenant, wfID)
		if err != nil {
			t.Fatal(err)
		}
		if out != "held" {
			t.Fatalf("reconcile %d = %q, want held", i, out)
		}
	}
	if st := journalState(t, r, wfID).State; st != journal.StateUnknown {
		t.Fatalf("journal = %q, want UNKNOWN (untouched)", st)
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusWaiting {
		t.Fatalf("workflow = %q, want still parked", w.Status)
	}
}

// Duplicate UNKNOWN resumption resolves once, sends once.
func TestB2_DuplicateResumptionSingleResolve(t *testing.T) {
	r := newRig(t, loadCard(t))
	r.mail.ambiguous = ambErr()
	ctx := context.Background()
	wfID := startDecided(t, r)
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		out, err := r.flow.ReconcileIssuance(ctx, tenant, wfID)
		if err != nil {
			t.Fatal(err)
		}
		if out != "confirmed" {
			t.Fatalf("reconcile %d = %q", i, out)
		}
	}
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	if r.mail.calls != 1 {
		t.Fatalf("sends = %d, want 1", r.mail.calls)
	}
	attempts, err := r.runs.Journal.Attempts(ctx, IssuanceKey(tenant, wfID))
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 {
		t.Fatalf("journal attempts = %d, want 1", len(attempts))
	}
}

// Real providerkit timeout/reset errors classify ambiguous through
// the real client (integration: classifier output feeds runIssue).
func TestB2_RealTransportErrorsAreAmbiguous(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
	}))
	defer slow.Close()
	c := providerkit.NewClient(providerkit.ClientConfig{Timeout: 100 * time.Millisecond, MaxBodyBytes: 1 << 20})
	var out map[string]any
	err := c.PostJSON(context.Background(), slow.URL, nil, map[string]int{"a": 1}, &out)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !providerkit.Ambiguous(err) {
		t.Fatalf("real timeout not ambiguous: %v", err)
	}
	var perr *providerkit.Error
	if !errors.As(err, &perr) || perr.Retryable {
		t.Fatalf("ambiguous must imply !Retryable: %+v", perr)
	}
}

// Opaque (untyped) failures fail SAFE to UNKNOWN, never FAILED.
func TestB2_OpaqueErrorParksUnknown(t *testing.T) {
	r := newRig(t, loadCard(t))
	r.mail.ambiguous = errors.New("weird opaque failure")
	ctx := context.Background()
	wfID := startDecided(t, r)
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	if st := journalState(t, r, wfID).State; st != journal.StateUnknown {
		t.Fatalf("journal = %q, want UNKNOWN (fail-safe)", st)
	}
}

// Idempotency keys are stable per workflow and unique per workflow.
func TestB2_IssuanceKeyStable(t *testing.T) {
	a := issuanceProviderKey("t", "wf-1")
	if a != issuanceProviderKey("t", "wf-1") || a == "" {
		t.Fatalf("key unstable: %q", a)
	}
	if a == issuanceProviderKey("t", "wf-2") || a == issuanceProviderKey("x", "wf-1") {
		t.Fatal("key collision across workflows/tenants")
	}
}
