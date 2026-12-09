package worker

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
	"github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type allowAll struct{}

func (allowAll) Allows(context.Context, authz.Permission) (bool, error) { return true, nil }

type stubSender struct{ calls int }

func (s *stubSender) Issue(_ context.Context, _, _, _, _ string) (string, error) {
	s.calls++
	return "msg-1", nil
}

func (s *stubSender) Query(_ context.Context, _ string) (approval.DeliveryState, string, error) {
	return approval.DeliveryUnknown, "", nil
}

func testOps(t *testing.T) (*usecase.Ops, *stubSender) {
	t.Helper()
	raw, err := os.ReadFile("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var card pricing.RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	runs := minirun.MemoryStores()
	runs.Authz = allowAll{}
	mail := &stubSender{}
	ev := evidence.NewMemory()
	flow, err := approval.NewFlow(approval.Config{
		Store:     durable.NewMemoryStore(),
		Approvals: approvals.NewMemory(evalkit.SystemClock{}),
		Runs:      runs,
		Sender:    mail,
		Evidence:  ev,
		Card:      card,
	})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := usecase.New(usecase.Deps{
		Leads:     lead.NewMemoryStore(),
		Estimates: usecase.NewMemoryEstimates(),
		Inbox:     usecase.NewMemoryInbox(),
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
	return ops, mail
}

func TestFollowupWorkerRequiresFence(t *testing.T) {
	ops, _ := testOps(t)
	w := &FollowupWorker{Ops: ops}
	job := &riverqueue.Job[FollowupArgs]{Args: FollowupArgs{LeadID: "l1", To: "555-1"}}
	err := w.Work(context.Background(), job)
	if err == nil {
		t.Fatal("expected cancel outside fenced execution")
	}
	var cancel *riverqueue.JobCancelError
	if !errors.As(err, &cancel) {
		t.Fatalf("err = %v, want JobCancel", err)
	}
}

func TestFollowupWorkerRejectsBadJob(t *testing.T) {
	ops, _ := testOps(t)
	w := &FollowupWorker{Ops: ops}
	// Missing lead/destination cancels even before fencing matters.
	job := &riverqueue.Job[FollowupArgs]{}
	if err := w.Work(context.Background(), job); err == nil {
		t.Fatal("expected cancel for empty job")
	}
	if err := (&FollowupWorker{}).Work(context.Background(), job); err == nil {
		t.Fatal("expected cancel without ops")
	}
}

func TestFollowupChainDeliversOnce(t *testing.T) {
	ops, mail := testOps(t)
	w := &FollowupWorker{Ops: ops}
	mw, err := river.NewFencingMiddleware(river.FencingConfig{
		Auth:     NewTenantAuth([]string{"acme"}),
		Claims:   idempotency.NewMemory(),
		LeaseTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(map[string]string{"tenant_id": "acme"})
	row := &rivertype.JobRow{ID: 7, Kind: "followup-send", EncodedArgs: encoded}
	job := &riverqueue.Job[FollowupArgs]{Args: FollowupArgs{
		LeadID: "l1", LeadName: "Ana", Channel: "sms", To: "555-1",
	}}
	run := func() error {
		return mw.Work(context.Background(), row, func(fenced context.Context) error {
			return w.Work(fenced, job)
		})
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if mail.calls != 1 {
		t.Fatalf("sender called %d times, want 1", mail.calls)
	}
	// Redelivery after completion is a no-op (middleware decides).
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if mail.calls != 1 {
		t.Fatalf("redelivery re-fired: %d calls", mail.calls)
	}
}

func TestTenantAuth(t *testing.T) {
	a := NewTenantAuth([]string{"acme"})
	ctx := context.Background()
	if err := a.VerifyTenant(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if err := a.VerifyTenant(ctx, "evil"); !errors.Is(err, river.ErrTenantUnknown) {
		t.Fatalf("err = %v, want ErrTenantUnknown", err)
	}
	if err := a.VerifyTenant(ctx, ""); !errors.Is(err, river.ErrTenantUnknown) {
		t.Fatalf("err = %v, want ErrTenantUnknown", err)
	}
}
