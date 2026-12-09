// Package approval proves Class D (durable workflow) for the Golden
// Path: a priced estimate parks at human approval, then either
// issues (approved) or records a denial (rejected).
//
// Bridge wiring, all T1-native:
//   - durable Runtime drives the six-step workflow;
//   - approvals holds the human decision the workflow parks on;
//   - minirun DoEffect issues through the K5 journal (fenced,
//     idempotent, single-charge);
//   - evidence records proposal + verdict receipts.
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

const tenant = "acme-plumbing"

func loadCard(t *testing.T) pricing.RateCard {
	t.Helper()
	raw, err := os.ReadFile("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var card pricing.RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	return card
}

func validEstimate() Estimate {
	return Estimate{
		Key:     "est-approve-1",
		To:      "Dana <555-0100>",
		Summary: "Clean 2500 sqft commercial space",
		Request: pricing.PriceRequest{
			Address: "12 Main St",
			Type:    pricing.TypeRescomm,
			Sqft:    2500,
		},
	}
}

// rig builds a Flow whose sender records calls. The fake clock drives
// both the K6 claims store and the runtime: a parked turn's lease
// stays live until expiry, so the rig advances past ClaimTTL before
// each wake turn (the runtime's own hermetic pattern).
type rig struct {
	flow    *Flow
	mail    *stubSender
	runs    *minirun.Stores
	store   durable.Store
	appr    approvals.Store
	ev      evidence.Store
	card    pricing.RateCard
	clock   func() time.Time
	advance func(time.Duration)
}

func newRig(t *testing.T, card pricing.RateCard) rig {
	t.Helper()
	now := time.Now()
	clock := func() time.Time { return now }
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	runs.Idempotency = idempotency.NewMemoryWithClock(clock)
	mail := &stubSender{}
	store := durable.NewMemoryStore()
	appr := approvals.NewMemory(evalkit.SystemClock{})
	ev := evidence.NewMemory()
	f, err := NewFlow(Config{
		Store:     store,
		Approvals: appr,
		Runs:      runs,
		Sender:    mail,
		Evidence:  ev,
		Card:      card,
		Clock:     clock,
		ClaimTTL:  time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rig{flow: f, mail: mail, runs: runs, store: store,
		appr: appr, ev: ev, card: card, clock: clock,
		advance: func(d time.Duration) { now = now.Add(d) }}
}

// wake advances past the parked turn's lease, then resumes: the wake
// turn adopts the expired claim and runs to the next wait/terminal.
func (r rig) wake(t *testing.T, wfID string) {
	t.Helper()
	r.advance(2 * time.Minute)
	if err := r.flow.Resume(context.Background(), tenant, wfID); err != nil {
		t.Fatal(err)
	}
}

func decidedApproval(t *testing.T, r rig, approvalID, by string, approved bool) {
	t.Helper()
	ctx := context.Background()
	if err := r.flow.Decide(ctx, tenant, approvalID, by, approved, "test decision"); err != nil {
		t.Fatal(err)
	}
	r.wake(t, "appr-"+approvalID)
	w, err := r.flow.StatusOf(ctx, tenant, "appr-"+approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Status.Terminal() {
		t.Fatalf("wake turn left %q, want terminal", w.Status)
	}
}

func TestStartRejectsInvalidRequest(t *testing.T) {
	f := newRig(t, loadCard(t)).flow
	ctx := context.Background()
	est := validEstimate()
	est.Request.Address = "" // invalid: address required
	_, _, err := f.Start(ctx, tenant, "ana", est)
	if err == nil {
		t.Fatal("expected validation error")
	}
	recs, err := f.Evidence().Query(ctx, evidence.Filter{Tenant: tenant})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("nothing may be recorded for invalid input, have %d", len(recs))
	}
}

func TestApproveIssuesExactlyOnce(t *testing.T) {
	r := newRig(t, loadCard(t))
	ctx := context.Background()
	wfID, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	// Start parks the workflow at the approval step.
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusWaiting {
		t.Fatalf("expected parked workflow, got %q", w.Status)
	}

	decidedApproval(t, r, approvalID, "mom", true)

	w, err = r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCompleted {
		t.Fatalf("expected completed, got %q ", w.Status)
	}
	if got := r.mail.calls; got != 1 {
		t.Fatalf("sender called %d times, want exactly 1", got)
	}
	// Idempotent resume after completion must not re-issue.
	if err := r.flow.Resume(ctx, tenant, wfID); err != nil {
		t.Fatal(err)
	}
	if got := r.mail.calls; got != 1 {
		t.Fatalf("resume re-issued: sender called %d times", got)
	}
	// Verdict receipt recorded.
	recs, err := r.flow.Evidence().Query(ctx, evidence.Filter{Tenant: tenant, Key: "wf:" + wfID})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) == 0 {
		t.Fatal("expected verdict receipt")
	}
	last := recs[len(recs)-1]
	if last.Decision != "issued" {
		t.Fatalf("expected issued verdict, got %q", last.Decision)
	}
}

func TestDenyRecordsDenialWithoutIssuance(t *testing.T) {
	r := newRig(t, loadCard(t))
	ctx := context.Background()
	wfID, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	decidedApproval(t, r, approvalID, "mom", false)

	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCompleted {
		t.Fatalf("expected completed (denial recorded), got %q", w.Status)
	}
	if got := r.mail.calls; got != 0 {
		t.Fatalf("denied estimate must not issue, sender called %d", got)
	}
	recs, err := r.flow.Evidence().Query(ctx, evidence.Filter{Tenant: tenant, Key: "wf:" + wfID})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) == 0 {
		t.Fatal("expected denial receipt")
	}
	last := recs[len(recs)-1]
	if last.Decision != "denied" {
		t.Fatalf("expected denied verdict, got %q", last.Decision)
	}
}

func TestCrossTenantIsolation(t *testing.T) {
	f := newRig(t, loadCard(t)).flow
	ctx := context.Background()
	wfID, _, err := f.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.StatusOf(ctx, "other-tenant", wfID); !errors.Is(err, durable.ErrNotFound) {
		t.Fatalf("expected ErrNotFound across tenants, got %v", err)
	}
	if err := f.Resume(ctx, "other-tenant", wfID); !errors.Is(err, durable.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on cross-tenant resume, got %v", err)
	}
}

func TestIssuanceFailureIsTerminalAndBounded(t *testing.T) {
	// Definite provider rejection (refused pre-dispatch) journals
	// FAILED-terminal and exhausts retries without resending. A
	// bare opaque error would classify AMBIGUOUS (fail-safe) and
	// park instead — see the B2 suite.
	card := loadCard(t)
	now := time.Now()
	clock := func() time.Time { return now }
	advance := func(d time.Duration) { now = now.Add(d) }
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	runs.Idempotency = idempotency.NewMemoryWithClock(clock)
	mail := &stubSender{fail: &providerkit.Error{Code: "refused"}}
	f, err := NewFlow(Config{
		Store:     durable.NewMemoryStore(),
		Approvals: approvals.NewMemory(evalkit.SystemClock{}),
		Runs:      runs,
		Sender:    mail,
		Evidence:  evidence.NewMemory(),
		Card:      card,
		Clock:     clock,
		ClaimTTL:  time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wfID, approvalID, err := f.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	// Wake turns past each attempt's lease: the failing issue step
	// must exhaust retries and land terminal failed, not spin forever.
	for i := 0; i < 6; i++ {
		advance(2 * time.Minute)
		_ = f.Resume(ctx, tenant, wfID) // step error expected
		w, err := f.StatusOf(ctx, tenant, wfID)
		if err != nil {
			t.Fatal(err)
		}
		if w.Status == durable.StatusFailed {
			break
		}
		if w.Status == durable.StatusCompleted {
			t.Fatal("failing issuance must not complete")
		}
	}
	w, err := f.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusFailed {
		t.Fatalf("expected terminal failed, got %q", w.Status)
	}
	// DoEffect records the first failure in the K5 journal; later
	// attempts refuse without re-calling the provider — so the
	// provider sees exactly one call however many turns run.
	if mail.calls != 1 {
		t.Fatalf("provider called %d times, want exactly 1", mail.calls)
	}
}

func TestDoubleDecideRefused(t *testing.T) {
	r := newRig(t, loadCard(t))
	ctx := context.Background()
	_, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	decidedApproval(t, r, approvalID, "mom", true)
	// The workflow is terminal; a second decision must be refused
	// (before touching the approval — no orphan flips).
	if err := r.flow.Decide(ctx, tenant, approvalID, "dad", false, "change of mind"); err == nil {
		t.Fatal("expected refusal of a decision on a terminal workflow")
	}
	req, err := r.flow.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StateApproved || req.DecidedBy != "mom" {
		t.Fatalf("original decision disturbed: %+v", req)
	}
	if got := r.mail.calls; got != 1 {
		t.Fatalf("sender called %d times, want 1", got)
	}
}

func TestIssuanceJournaledWithEvidence(t *testing.T) {
	r := newRig(t, loadCard(t))
	ctx := context.Background()
	wfID, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	decidedApproval(t, r, approvalID, "mom", true)
	// The reconcile evidence: K5 journal holds the issuance
	// outcome under the documented key — one attempt, provider ref
	// as close evidence.
	eff, err := r.runs.Journal.Lookup(ctx, IssuanceKey(tenant, wfID))
	if err != nil {
		t.Fatal(err)
	}
	if eff.State != minirun.StateConfirmed {
		t.Fatalf("journal state = %q, want CONFIRMED", eff.State)
	}
	attempts, err := r.runs.Journal.Attempts(ctx, IssuanceKey(tenant, wfID))
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 {
		t.Fatalf("journal attempts = %d, want exactly 1", len(attempts))
	}
	if attempts[0].CloseEvidence != "msg-stub-1" {
		t.Fatalf("close evidence = %q, want provider ref", attempts[0].CloseEvidence)
	}
}

func TestCancelStopsWorkflowAndRefusesLateDecide(t *testing.T) {
	r := newRig(t, loadCard(t))
	ctx := context.Background()
	wfID, approvalID, err := r.flow.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.flow.Cancel(ctx, tenant, wfID, "mom"); err != nil {
		t.Fatal(err)
	}
	w, err := r.flow.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCanceled {
		t.Fatalf("expected canceled, got %q", w.Status)
	}
	// Late decision refused; the approval stays pending for audit.
	if err := r.flow.Decide(ctx, tenant, approvalID, "mom", true, "too late"); err == nil {
		t.Fatal("expected refusal of a decision on a canceled workflow")
	}
	req, err := r.flow.Approvals().Get(ctx, approvalID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != approvals.StatePending {
		t.Fatalf("canceled approval must stay pending, got %q", req.State)
	}
	// Wake turns on a canceled workflow are no-ops, never sends.
	r.wake(t, wfID)
	if got := r.mail.calls; got != 0 {
		t.Fatalf("canceled workflow sent %d times", got)
	}
}

type allowAll struct{}

func (allowAll) Allows(context.Context, authz.Permission) (bool, error) { return true, nil }

type stubSender struct {
	calls     int
	refs      map[string]string
	fail      error // definite failure (rejected before any send)
	ambiguous error // acceptance-before-loss (send recorded, then error)
	query     map[string]DeliveryState
	queryErr  error
}

// Issue implements approval.Sender: definite fail mode errors
// without recording; ambiguous mode records the acceptance then
// loses the response; success records and returns the ref.
func (s *stubSender) Issue(_ context.Context, _, _, _ string, key string) (string, error) {
	s.calls++
	if s.refs == nil {
		s.refs = map[string]string{}
	}
	if s.fail != nil {
		return "", s.fail
	}
	if ref, ok := s.refs[key]; ok {
		return ref, nil // provider-side idempotent replay
	}
	s.refs[key] = "msg-stub-1"
	if s.ambiguous != nil {
		return "", s.ambiguous
	}
	return "msg-stub-1", nil
}

func (s *stubSender) Query(_ context.Context, key string) (DeliveryState, string, error) {
	if s.queryErr != nil {
		return DeliveryUnknown, "", s.queryErr
	}
	if st, ok := s.query[key]; ok {
		return st, "stub-" + string(st), nil
	}
	if ref, ok := s.refs[key]; ok {
		return DeliveryConfirmed, ref, nil
	}
	return DeliveryUnknown, "", nil
}
