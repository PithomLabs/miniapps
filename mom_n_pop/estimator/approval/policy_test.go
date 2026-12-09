package approval

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
)

// The five mandated decision paths through the default policy.
func TestPolicyPaths(t *testing.T) {
	pol := DefaultPolicy()
	cases := []struct {
		name  string
		facts DecisionFacts
		allow bool
		rule  string
	}{
		{"valid-approve", DecisionFacts{Tenant: "t", ApprovalTenant: "t", Asker: "ana", Decider: "mom", Approved: true}, true, "eligible-decider"},
		{"valid-deny", DecisionFacts{Tenant: "t", ApprovalTenant: "t", Asker: "ana", Decider: "mom"}, true, "eligible-decider"},
		{"self-approval-refused", DecisionFacts{Tenant: "t", ApprovalTenant: "t", Asker: "ana", Decider: "ana", Approved: true}, false, "separation-of-duties"},
		{"unknown-decider-refused", DecisionFacts{Tenant: "t", ApprovalTenant: "t", Asker: "ana"}, false, "known-decider"},
		{"cross-tenant-refused", DecisionFacts{Tenant: "x", ApprovalTenant: "t", Asker: "ana", Decider: "mom", Approved: true}, false, "tenant-match"},
	}
	for _, tc := range cases {
		v := pol.Evaluate(tc.facts)
		if v.Allowed != tc.allow || v.Rule != tc.rule {
			t.Fatalf("%s: allowed=%v rule=%q, want %v/%q", tc.name, v.Allowed, v.Rule, tc.allow, tc.rule)
		}
	}
}

func TestPolicyDenyWinsOrdering(t *testing.T) {
	pol := DefaultPolicy()
	// Self-approval from another tenant: tenant rule (first deny)
	// wins over separation-of-duties (deny-wins, first reported).
	v := pol.Evaluate(DecisionFacts{Tenant: "x", ApprovalTenant: "t", Asker: "ana", Decider: "ana"})
	if v.Allowed || v.Rule != "tenant-match" {
		t.Fatalf("allowed=%v rule=%q", v.Allowed, v.Rule)
	}
}

func TestPolicyEnforcedAtFlow(t *testing.T) {
	r := newRig(t, loadCard(t))
	ctx := context.Background()
	wfID, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	// Self-approval refused with no state change.
	err = r.flow.Decide(ctx, tenant, approvalID, "ana", true, "self")
	if err == nil || !strings.Contains(err.Error(), "separation-of-duties") {
		t.Fatalf("self-decide = %v, want separation refusal", err)
	}
	req, err := r.flow.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StatePending {
		t.Fatalf("refused decide mutated state: %+v", req)
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusWaiting {
		t.Fatalf("workflow = %q, want still parked", w.Status)
	}
	// A distinct decider proceeds.
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatalf("eligible decide: %v", err)
	}
}

func TestExpiryConvertsToCanceledWorkflow(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	clock := func() time.Time { return now }
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	runs.Idempotency = idempotency.NewMemoryWithClock(clock)
	manual := evalkit.NewManualClock(now)
	appr := approvals.NewMemory(manual)
	mail := &stubSender{}
	f, err := NewFlow(Config{
		Store:     durable.NewMemoryStore(),
		Approvals: appr,
		Runs:      runs,
		Sender:    mail,
		Evidence:  evidence.NewMemory(),
		Card:      loadCard(t),
		Clock:     clock,
		ClaimTTL:  time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	wfID, approvalID, err := f.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	// TTL assigned from the estimate validity window (30d sample).
	req, err := appr.Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.ExpiresAt.IsZero() {
		t.Fatal("approval has no expiry")
	}
	if want := now.Add(30 * 24 * time.Hour); req.ExpiresAt.Before(want.Add(-time.Minute)) || req.ExpiresAt.After(want.Add(time.Minute)) {
		t.Fatalf("expiry = %v, want ~%v", req.ExpiresAt, want)
	}
	// Past the window: Decide reports expiry, cancels the parked
	// workflow, records the verdict, and never issues.
	manual.Advance(31 * 24 * time.Hour)
	err = f.Decide(ctx, tenant, approvalID, "mom", true, "too late")
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("decide = %v, want expiry refusal", err)
	}
	w, err := f.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCanceled {
		t.Fatalf("workflow = %q, want canceled", w.Status)
	}
	if mail.calls != 0 {
		t.Fatalf("expired estimate issued %d times", mail.calls)
	}
	recs, err := f.Evidence().Query(ctx, evidence.Filter{Tenant: tenant, Key: "wf:" + wfID})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range recs {
		if r.Decision == "expired" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no expired verdict recorded: %+v", recs)
	}
	// Repeat decides stay refused (idempotent terminal state).
	if err := f.Decide(ctx, tenant, approvalID, "mom", true, "again"); err == nil {
		t.Fatal("repeat decide after expiry accepted")
	}
}
