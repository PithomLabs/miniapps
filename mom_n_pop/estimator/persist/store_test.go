package persist

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	contactspkg "github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	leadpkg "github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	pricing "github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

// testDSN requires an explicit Miniapp-owned database. Without
// ESTIMATOR_TEST_DATABASE_URL the DB suite SKIPs honestly.
func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ESTIMATOR_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ESTIMATOR_TEST_DATABASE_URL unset: Miniapp DB proof pending")
	}
	return dsn
}

func testStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, testDSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return st, ctx
}

func testCard(t *testing.T) pricing.RateCard {
	t.Helper()
	card, err := LoadRateCard("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatalf("sample card: %v", err)
	}
	return card
}

func testRequest() pricing.PriceRequest {
	return pricing.PriceRequest{Address: "123 Main St", Type: pricing.TypeRescomm, Sqft: 2500,
		AddOns: []string{pricing.AddonPetTrauma}}
}

func testTenant() string {
	return fmt.Sprintf("t-%d", time.Now().UnixNano())
}

func TestSubmitRoundTrip(t *testing.T) {
	st, ctx := testStore(t)
	tn := testTenant()
	raw, _ := json.Marshal(testRequest())
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	out, err := st.Submit(ctx, Submission{Tenant: tn, IdempotencyKey: "k1", Request: testRequest(), Raw: raw},
		testCard(t), "tester", now)
	if err != nil {
		t.Fatal(err)
	}
	if out.EstimateID == "" || out.Duplicate {
		t.Fatalf("outcome = %+v", out)
	}
	if out.Number != "EST-2026-0001" {
		t.Fatalf("number = %q", out.Number)
	}
	if out.Total != 312500+87500 || !out.Draft || out.ValidDays != 30 {
		t.Fatalf("outcome = %+v", out)
	}
	got, err := st.GetByKey(ctx, tn, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != out.Number || got.Total != out.Total {
		t.Fatalf("reread = %+v", got)
	}
	est, ev, err := st.CountRows(ctx, tn)
	if err != nil {
		t.Fatal(err)
	}
	if est != 1 || ev != 1 {
		t.Fatalf("rows = %d/%d", est, ev)
	}
}
func TestSubmitDuplicate(t *testing.T) {
	st, ctx := testStore(t)
	tn := testTenant()
	raw, _ := json.Marshal(testRequest())
	now := time.Now().UTC()
	sub := Submission{Tenant: tn, IdempotencyKey: "dup", Request: testRequest(), Raw: raw}
	first, err := st.Submit(ctx, sub, testCard(t), "tester", now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.Submit(ctx, sub, testCard(t), "tester", now)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Duplicate || second.Number != first.Number {
		t.Fatalf("second = %+v, first = %+v", second, first)
	}
	// Duplicate consumed no number: next fresh key continues the sequence.
	raw2, _ := json.Marshal(testRequest())
	third, err := st.Submit(ctx, Submission{Tenant: tn, IdempotencyKey: "dup-2", Request: testRequest(), Raw: raw2},
		testCard(t), "tester", now)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("EST-%d-0002", now.Year())
	if third.Number != want {
		t.Fatalf("third number = %q, want %q (gap from duplicate)", third.Number, want)
	}
}

func TestSubmitConcurrentDuplicate(t *testing.T) {
	st, ctx := testStore(t)
	tn := testTenant()
	raw, _ := json.Marshal(testRequest())
	now := time.Now().UTC()
	var wg sync.WaitGroup
	errs := make([]error, 8)
	ids := make([]string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out, err := st.Submit(ctx, Submission{Tenant: tn, IdempotencyKey: "race", Request: testRequest(), Raw: raw},
				testCard(t), "tester", now)
			errs[i] = err
			if err == nil {
				ids[i] = out.EstimateID
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("racer %d: %v", i, err)
		}
		if ids[i] != ids[0] {
			t.Fatalf("racer %d got %s, want %s", i, ids[i], ids[0])
		}
	}
	est, _, err := st.CountRows(ctx, tn)
	if err != nil {
		t.Fatal(err)
	}
	if est != 1 {
		t.Fatalf("race left %d estimates", est)
	}
}

func TestSubmitInvalidLeavesNothing(t *testing.T) {
	st, ctx := testStore(t)
	tn := testTenant()
	bad := testRequest()
	bad.Sqft = 0
	raw, _ := json.Marshal(bad)
	if _, err := st.Submit(ctx, Submission{Tenant: tn, IdempotencyKey: "bad", Request: bad, Raw: raw},
		testCard(t), "tester", time.Now().UTC()); err == nil {
		t.Fatal("invalid submit accepted")
	}
	est, ev, err := st.CountRows(ctx, tn)
	if err != nil {
		t.Fatal(err)
	}
	if est+ev != 0 {
		t.Fatalf("failed submit left %d/%d rows", est, ev)
	}
}

// TestKillRestartRecovery kills the CLI mid-transaction and proves:
// no partial rows (incl. no consumed number), re-run completes once.
func TestKillRestartRecovery(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	st, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tn := testTenant()
	dir := t.TempDir()
	req := dir + "/req.json"
	raw, _ := json.Marshal(testRequest())
	if err := os.WriteFile(req, raw, 0644); err != nil {
		t.Fatal(err)
	}
	bin := dir + "/estimator-pro"
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	env := append(os.Environ(),
		"ESTIMATOR_DATABASE_URL="+dsn,
		"ESTIMATOR_RATECARD=config/ratecard.sample.json",
		"ESTIMATOR_TENANT="+tn,
		"ESTIMATOR_FAULT_SLEEP_MS=8000",
	)
	victim := exec.Command(bin, "price", "--request", req, "--key", "killme")
	victim.Env = env
	victim.Dir = ".."
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if err := victim.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = victim.Wait()
	est, ev, err := st.CountRows(ctx, tn)
	if err != nil {
		t.Fatal(err)
	}
	if est+ev != 0 {
		t.Fatalf("killed tx left %d/%d rows", est, ev)
	}
	retry := exec.Command(bin, "price", "--request", req, "--key", "killme")
	retry.Env = append(os.Environ(),
		"ESTIMATOR_DATABASE_URL="+dsn,
		"ESTIMATOR_RATECARD=config/ratecard.sample.json",
		"ESTIMATOR_TENANT="+tn,
	)
	retry.Dir = ".."
	out, err := retry.CombinedOutput()
	if err != nil {
		t.Fatalf("retry: %v\n%s", err, out)
	}
	var decoded Outcome
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if !strings.HasPrefix(decoded.Number, "EST-") || strings.HasSuffix(decoded.Number, "0001") == false {
		t.Fatalf("retried number = %q, want EST-*-0001 (no gap from kill)", decoded.Number)
	}
}

// TestSecretHygiene proves config values (DSN canary) never appear on
// CLI output, even on error paths.
func TestSecretHygiene(t *testing.T) {
	canary := "hunter2-canary-dsn-value"
	dir := t.TempDir()
	bin := dir + "/estimator-pro"
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := func(args ...string) string {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "ESTIMATOR_DATABASE_URL="+canary)
		cmd.Dir = ".."
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	for _, out := range []string{
		run("--help"),
		run("bogus"),
		run("price"),
		run("show"),
		run("show", "--key", "x"),
	} {
		if strings.Contains(out, canary) {
			t.Fatalf("DSN leaked in output: %q", out)
		}
	}
}

func TestListEstimates(t *testing.T) {
	st, ctx := testStore(t)
	tn := testTenant()
	raw, _ := json.Marshal(testRequest())
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for _, k := range []string{"lk1", "lk2"} {
		if _, err := st.Submit(ctx, Submission{Tenant: tn, IdempotencyKey: k, Request: testRequest(), Raw: raw},
			testCard(t), "tester", now); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.List(ctx, tn, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("list = %d rows, want 2", len(rows))
	}
	// Newest first; keys present for detail links.
	if rows[0].Key != "lk2" || rows[1].Key != "lk1" {
		t.Fatalf("order/keys = %+v", rows)
	}
	if rows[0].Number == "" || rows[0].Total <= 0 {
		t.Fatalf("row = %+v", rows[0])
	}
	one, err := st.List(ctx, tn, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 1 || one[0].Key != "lk2" {
		t.Fatalf("limited = %+v", one)
	}
	// Foreign tenant sees nothing.
	foreign, err := st.List(ctx, tn+"-other", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign) != 0 {
		t.Fatalf("foreign list = %+v", foreign)
	}
	if _, err := st.List(ctx, tn, 0); err == nil {
		t.Fatal("expected error for non-positive limit")
	}
}

func TestInboxRecordList(t *testing.T) {
	st, ctx := testStore(t)
	tn := testTenant()
	// Approval IDs are globally unique (production: generated); the
	// test qualifies them so reruns against a persistent DB converge.
	a1, a2 := tn+"/appr-1", tn+"/appr-2"
	if err := st.RecordApproval(ctx, tn, "est-1", a1); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordApproval(ctx, tn, "est-2", a2); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListApprovals(ctx, tn, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ApprovalID != a2 || rows[1].ApprovalID != a1 {
		t.Fatalf("inbox = %+v, want newest-first", rows)
	}
	if rows[0].EstimateKey != "est-2" {
		t.Fatalf("row = %+v", rows[0])
	}
	// Duplicate record fails loudly (surfaces double-Start bugs).
	if err := st.RecordApproval(ctx, tn, "est-2", a2); err == nil {
		t.Fatal("expected error on duplicate approval_id")
	}
	// Foreign tenant sees nothing.
	foreign, err := st.ListApprovals(ctx, tn+"-other", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign) != 0 {
		t.Fatalf("foreign inbox = %+v", foreign)
	}
	if err := st.RecordApproval(ctx, "", "est-3", "appr-3"); err == nil {
		t.Fatal("expected error on empty tenant")
	}
	if _, err := st.ListApprovals(ctx, tn, 0); err == nil {
		t.Fatal("expected error on non-positive limit")
	}
}

func TestPGLeadStoreConformance(t *testing.T) {
	st, _ := testStore(t)
	leadpkg.Conformance(t, testTenant(), func() leadpkg.Store { return st.Leads() })
}

func TestPGContactSinkConformance(t *testing.T) {
	st, _ := testStore(t)
	contactspkg.SinkConformance(t, testTenant(), func() contactspkg.Sink { return st.ContactSink() })
}

func TestMigrateConcurrentBoot(t *testing.T) {
	st, ctx := testStore(t)
	// N concurrent boots (replica stampede) all converge: the
	// advisory lock single-flights first boot, version gating
	// makes reruns no-ops.
	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() { errs <- st.Migrate(ctx) }()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent migrate: %v", err)
		}
	}
}
