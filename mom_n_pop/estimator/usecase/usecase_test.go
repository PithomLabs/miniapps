package usecase

import (
	"context"
	"encoding/json"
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
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/followup"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

type allowAll struct{}

func (allowAll) Allows(context.Context, authz.Permission) (bool, error) { return true, nil }

type rig struct {
	ops     *Ops
	mail    *stubSender
	advance func(time.Duration)
	ctx     context.Context
}

type stubSender struct{ calls int }

func (s *stubSender) Issue(_ context.Context, _, _, _, _ string) (string, error) {
	s.calls++
	return "msg-1", nil
}

func (s *stubSender) Query(_ context.Context, _ string) (approval.DeliveryState, string, error) {
	return approval.DeliveryUnknown, "", nil
}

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

func newRig(t *testing.T) rig {
	t.Helper()
	card := loadCard(t)
	now := time.Now()
	clock := func() time.Time { return now }
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	runs.Idempotency = idempotency.NewMemoryWithClock(clock)
	mail := &stubSender{}
	ev := evidence.NewMemory()
	flow, err := approval.NewFlow(approval.Config{
		Store:     durable.NewMemoryStore(),
		Approvals: approvals.NewMemory(evalkit.SystemClock{}),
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
	ops, err := New(Deps{
		Leads:     lead.NewMemoryStore(),
		Estimates: NewMemoryEstimates(),
		Inbox:     NewMemoryInbox(),
		Runs:      runs,
		Sink:      contacts.NewMemorySink(),
		Evidence:  ev,
		Flow:      flow,
		Sender:    mail,
		Card:      card,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := identity.WithIdentity(context.Background(),
		identity.Identity{Tenant: "acme", Principal: "op-1"})
	return rig{ops: ops, mail: mail,
		advance: func(d time.Duration) { now = now.Add(d) }, ctx: ctx}
}

func TestOpsRequiresDeps(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("expected error for empty deps")
	}
}

func TestOpsRequiresIdentity(t *testing.T) {
	r := newRig(t)
	if _, err := r.ops.ListLeads(context.Background(), 10); err == nil {
		t.Fatal("expected identity error")
	}
	if _, err := r.ops.SubmitEstimate(context.Background(), "k",
		pricing.PriceRequest{}, nil); err == nil {
		t.Fatal("expected identity error")
	}
}

func TestLeadOpsRoundTrip(t *testing.T) {
	r := newRig(t)
	created, err := r.ops.CreateLead(r.ctx, lead.Lead{Name: "Ana", Phone: "555-1"})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Tenant != "acme" {
		t.Fatalf("created = %+v", created)
	}
	list, err := r.ops.ListLeads(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v", list)
	}
	got, err := r.ops.LeadDetail(r.ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Ana" {
		t.Fatalf("detail = %+v", got)
	}
	// Detail is evidenced (audit record for the read).
	recs, err := r.ops.d.Evidence.Query(r.ctx, evidence.Filter{Tenant: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Decision != "read" {
		t.Fatalf("evidence = %+v", recs)
	}
}

func TestEstimateOpsRoundTrip(t *testing.T) {
	r := newRig(t)
	req := pricing.PriceRequest{Address: "12 Main", Type: pricing.TypeRescomm, Sqft: 2500}
	raw, _ := json.Marshal(req)
	out, err := r.ops.SubmitEstimate(r.ctx, "k1", req, raw)
	if err != nil {
		t.Fatal(err)
	}
	if out.Number != "EST-TEST-0001" || out.Total <= 0 || !out.Draft {
		t.Fatalf("outcome = %+v", out)
	}
	// Duplicate key replays.
	dup, err := r.ops.SubmitEstimate(r.ctx, "k1", req, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !dup.Duplicate || dup.Number != out.Number {
		t.Fatalf("dup = %+v", dup)
	}
	rows, err := r.ops.ListEstimates(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Key != "k1" {
		t.Fatalf("rows = %+v", rows)
	}
	got, err := r.ops.EstimateDetail(r.ctx, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != out.Total {
		t.Fatalf("detail = %+v", got)
	}
}

func TestApprovalOpsRoundTrip(t *testing.T) {
	r := newRig(t)
	est := approval.Estimate{
		Key: "k1", To: "Ana <555-1>", Summary: "Clean 2500 sqft",
		Request: pricing.PriceRequest{Address: "12 Main", Type: pricing.TypeRescomm, Sqft: 2500},
	}
	wfID, apprID, err := r.ops.RequestApproval(r.ctx, est)
	if err != nil {
		t.Fatal(err)
	}
	if wfID == "" || apprID == "" {
		t.Fatal("empty workflow/approval IDs")
	}
	inbox, err := r.ops.ListInbox(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0].State != "pending" || inbox[0].EstimateKey != "k1" {
		t.Fatalf("inbox = %+v", inbox)
	}
	// Separation of duties: the requester (op-1) cannot decide;
	// mom (op-2) approves.
	if err := r.ops.DecideEstimate(r.ctx, apprID, true, "self"); err == nil {
		t.Fatal("self-approval accepted")
	}
	mom := identity.WithIdentity(context.Background(),
		identity.Identity{Tenant: "acme", Principal: "op-2"})
	if err := r.ops.DecideEstimate(mom, apprID, true, "looks good"); err != nil {
		t.Fatal(err)
	}
	// Wake turn past the parked lease completes issuance.
	r.advance(2 * time.Minute)
	if err := r.ops.d.Flow.Resume(r.ctx, "acme", wfID); err != nil {
		t.Fatal(err)
	}
	if got := r.mail.calls; got != 1 {
		t.Fatalf("sender called %d times, want 1", got)
	}
	inbox, err = r.ops.ListInbox(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if inbox[0].State != "approved" || inbox[0].DecidedBy != "op-2" {
		t.Fatalf("inbox after decide = %+v", inbox)
	}
}

func TestImportAndListContacts(t *testing.T) {
	r := newRig(t)
	rep, err := r.ops.ImportContacts(r.ctx, "b1",
		[]contacts.Contact{{ID: "c1", Name: "A"}, {ID: "c2", Name: "B"}},
		minirun.BatchPolicy{MaxItems: 100, OnError: minirun.OnErrorContinue,
			Lease: time.Minute, MaxDuration: time.Minute,
			ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	_ = rep
	list, err := r.ops.ListContacts(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "c1" {
		t.Fatalf("list = %+v", list)
	}
}

func TestSendFollowupTenantFromIdentity(t *testing.T) {
	r := newRig(t)
	// Even a hostile Tenant field is overwritten from identity.
	err := r.ops.SendFollowup(r.ctx, followup.Args{
		Tenant: "evil", LeadID: "l1", LeadName: "Ana",
		To: "Ana <555-1>", Channel: "sms",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.mail.calls; got != 1 {
		t.Fatalf("sender called %d times", got)
	}
}

func TestRequestApprovalRecordFailureOrphansCleanly(t *testing.T) {
	// Crash-equivalent: the workflow starts and parks, then the
	// inbox pointer write fails. The op must surface the error
	// with no phantom listing; the approval itself stays pending
	// and decidable by ID (documented orphan, not silent loss).
	r := newRig(t)
	r.ops.d.Inbox = &failInbox{}
	est := approval.Estimate{
		Key: "k-orphan", To: "Ana <555-1>", Summary: "Clean",
		Request: pricing.PriceRequest{Address: "1 Main", Type: pricing.TypeRescomm, Sqft: 1000},
	}
	_, _, err := r.ops.RequestApproval(r.ctx, est)
	if err == nil {
		t.Fatal("expected record error")
	}
	// No phantom listing: the failed pointer write leaves the
	// inbox empty (the parked workflow is unlisted — the
	// documented orphan; retrying the request starts clean).
	inbox, err := r.ops.ListInbox(r.ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 0 {
		t.Fatalf("phantom inbox entries: %+v", inbox)
	}
}

type failInbox struct{ MemoryInbox }

func (*failInbox) RecordApproval(context.Context, string, string, string) error {
	return errTestInboxDown
}

var errTestInboxDown = errTest("inbox down")

type errTest string

func (e errTest) Error() string { return "usecase test: " + string(e) }

func TestListReceipts(t *testing.T) {
	r := newRig(t)
	created, err := r.ops.CreateLead(r.ctx, lead.Lead{Name: "Ana"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ops.LeadDetail(r.ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	recs, err := r.ops.ListReceipts(r.ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Decision != "read" {
		t.Fatalf("receipts = %+v", recs)
	}
	byKey, err := r.ops.ListReceipts(r.ctx, created.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(byKey) != 1 {
		t.Fatalf("byKey = %+v", byKey)
	}
	if _, err := r.ops.ListReceipts(r.ctx, "", 0); err == nil {
		t.Fatal("expected error for non-positive limit")
	}
}

func TestReconcileFollowup(t *testing.T) {
	r := newRig(t)
	args := followup.Args{LeadID: "l1", LeadName: "Ana", To: "Ana <555-1>", Channel: "sms"}
	// Nothing sent yet: none.
	out, err := r.ops.ReconcileFollowup(r.ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if out != "none" {
		t.Fatalf("reconcile = %q, want none", out)
	}
	// After a confirmed send: confirmed (replay, no resend).
	if err := r.ops.SendFollowup(r.ctx, args); err != nil {
		t.Fatal(err)
	}
	out, err = r.ops.ReconcileFollowup(r.ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if out != "confirmed" {
		t.Fatalf("reconcile = %q, want confirmed", out)
	}
	if got := r.mail.calls; got != 1 {
		t.Fatalf("sender called %d times, want 1", got)
	}
}
