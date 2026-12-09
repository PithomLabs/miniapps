package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/followup"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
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

// memoryRig builds a fully in-memory ops set (no Postgres).
func memoryRig(t *testing.T) (*usecase.Ops, *minirun.Stores) {
	t.Helper()
	return memoryRigSender(t, &stubSender{})
}

func memoryRigSender(t *testing.T, mail providerkit.Sender) (*usecase.Ops, *minirun.Stores) {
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
	return ops, runs
}

// withMemorySeam routes CLI wiring to one shared memory rig.
func withMemorySeam(t *testing.T, ops *usecase.Ops) {
	t.Helper()
	prev := openOpsFunc
	openOpsFunc = func(context.Context, AppConfig) (*usecase.Ops, *opHandles, error) {
		return ops, &opHandles{}, nil
	}
	t.Cleanup(func() { openOpsFunc = prev })
	t.Setenv("ESTIMATOR_TENANT", "acme")
	t.Setenv("ESTIMATOR_ACTOR", "cli-op")
	t.Setenv("ESTIMATOR_DATABASE_URL", "dummy-wiring-overridden")
}

func writeReq(t *testing.T, payload string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "req.json")
	if err := os.WriteFile(p, []byte(payload), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCLIMemory(t *testing.T) {
	ops, _ := memoryRig(t)
	withMemorySeam(t, ops)
	req := writeReq(t, `{"address":"1 Main","type":"residential_commercial","sqft":1000}`)
	if code := run([]string{"price", "--request", req, "--key", "ck1"}); code != exitOK {
		t.Fatalf("price code = %d", code)
	}
	if code := run([]string{"show", "--key", "ck1"}); code != exitOK {
		t.Fatalf("show code = %d", code)
	}
	if code := run([]string{"show", "--key", "missing"}); code != exitUsage {
		t.Fatalf("show-missing code = %d", code)
	}
	bad := writeReq(t, `{"address":"","type":"nope"}`)
	if code := run([]string{"price", "--request", bad, "--key", "ck2"}); code != exitUsage {
		t.Fatalf("price-invalid code = %d", code)
	}
	if code := run([]string{"bogus"}); code != exitUsage {
		t.Fatalf("bogus code = %d", code)
	}
}

func TestServeRequiresTokens(t *testing.T) {
	t.Setenv("ESTIMATOR_OPERATOR_TOKEN", "")
	t.Setenv("ESTIMATOR_WEBHOOK_TOKEN", "")
	if code := run([]string{"serve"}); code != exitUsage {
		t.Fatalf("serve code = %d, want usage", code)
	}
}

func TestProviderSwap(t *testing.T) {
	// Unknown providers fail closed at wiring time.
	if _, err := openSender("twilio-live"); err == nil {
		t.Fatal("expected error for unknown sender")
	}
	// Two rigs differing ONLY in sender: identical outcomes through
	// the same canonical op, provider-specific refs. (Independence:
	// swappable adapter, simulated default.)
	var log1, log2 bytes.Buffer
	ops1, runs1 := memoryRigSender(t, &simSender{w: &log1})
	ops2, runs2 := memoryRigSender(t, &stubSender{})
	ctx := identity.WithIdentity(context.Background(),
		identity.Identity{Tenant: "acme", Principal: "op-1"})
	args := followup.Args{LeadID: "l1", LeadName: "Ana", Channel: "sms", To: "555-1"}
	if err := ops1.SendFollowup(ctx, args); err != nil {
		t.Fatal(err)
	}
	if err := ops2.SendFollowup(ctx, args); err != nil {
		t.Fatal(err)
	}
	key := minirun.Key{Tenant: "acme", Namespace: "followup", Key: "l1/sms"}
	e1, err := runs1.Journal.Lookup(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := runs2.Journal.Lookup(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if e1.State != minirun.StateConfirmed || e2.State != minirun.StateConfirmed {
		t.Fatalf("states = %q,%q", e1.State, e2.State)
	}
	a1, _ := runs1.Journal.Attempts(ctx, key)
	a2, _ := runs2.Journal.Attempts(ctx, key)
	if len(a1) != 1 || len(a2) != 1 {
		t.Fatalf("attempts = %d,%d", len(a1), len(a2))
	}
	// Same effect shape, provider-specific evidence.
	if !strings.HasPrefix(a1[0].CloseEvidence, "sim-") {
		t.Fatalf("sim evidence = %q", a1[0].CloseEvidence)
	}
	if a2[0].CloseEvidence != "msg-1" {
		t.Fatalf("stub evidence = %q", a2[0].CloseEvidence)
	}
	if log1.Len() == 0 || log2.Len() != 0 {
		t.Fatal("sim sender must log; stub must not")
	}
}

// TestOpenOpsMigratesDurable proves fresh-bootstrap wiring: openOps
// creates the durable tables the approval Flow needs (H5). Needs a
// Miniapp-owned database; skips honestly without one.
func TestOpenOpsMigratesAll(t *testing.T) {
	dsn := os.Getenv("ESTIMATOR_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ESTIMATOR_TEST_DATABASE_URL unset: Miniapp DB proof pending")
	}
	t.Setenv("ESTIMATOR_DATABASE_URL", dsn)
	t.Setenv("ESTIMATOR_RATECARD", "testdata/ratecard.sample.json")
	cfg, err := loadBaseConfig()
	if err != nil {
		t.Fatal(err)
	}
	ops, h, err := openOps(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for _, table := range []string{"durable_schema_migrations", "approvals_schema_migrations", "evidence_schema_migrations"} {
		var n int
		if err := h.st.Pool().QueryRow(context.Background(),
			`SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("%s missing after openOps: %v", table, err)
		}
		if n == 0 {
			t.Fatalf("%s empty after openOps", table)
		}
	}
	_ = ops
}
