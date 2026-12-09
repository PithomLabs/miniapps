package approval

// Live B2 proofs: UNKNOWN durability across genuine restarts with
// the full PG stack (approvals + durable + kernel journal), mirroring
// production wiring. Gates on ESTIMATOR_TEST_DATABASE_URL (skips
// honestly). NEVER label PASS without Neon execution.

import (
	"context"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	kpgstore "github.com/PithomLabs/miniapp-studio/kernel/pgstore"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func liveFullRig(t *testing.T, dsn string, mail *stubSender) (f *Flow, pool, kpool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var err error
	pool, err = pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	kpool, err = pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(kpool.Close)
	if _, err := approvals.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := durable.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	kpg, err := kpgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(kpg.Close)
	if err := kpg.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	appr, err := approvals.NewPGStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	dstore, err := durable.NewPGStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	com, err := NewPGCommitter(pool)
	if err != nil {
		t.Fatal(err)
	}
	runs := &minirun.Stores{
		Idempotency: kpg.Idempotency(), Journal: kpg.Journal(),
		Receipts: kpg.Receipts(), Audit: kpg.Sink(),
		Cursors: kpg.Cursors(), TickControls: kpg.TickControls(),
		Authz: allowAll{}, Atomic: kpg, Lifecycle: kpg,
	}
	f, err = NewFlow(Config{
		Store: dstore, Approvals: appr, Runs: runs,
		Sender: mail, Evidence: evidence.NewMemory(),
		Card: liveCard(t), ClaimTTL: time.Second,
		Committer: com,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, pool, kpool
}

// Ambiguous send, full restart (all pools closed), then reconcile
// on fresh connections: UNKNOWN survives in the PG journal,
// reconcile confirms without resending, workflow completes.
func TestLiveB2_UnknownSurvivesRestart(t *testing.T) {
	dsn := liveDSN(t)
	ctx := context.Background()
	tenant := "b2live-" + time.Now().UTC().Format("150405.000000000")
	mail := &stubSender{ambiguous: &providerkit.Error{Ambiguous: true, Code: "transport"}}
	f1, pool1, kpool1 := liveFullRig(t, dsn, mail)
	wfID, approvalID, err := f1.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if err := f1.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	wakeWithAdopt(t, f1, tenant, wfID) // issue attempt → UNKNOWN, parked
	pool1.Close()
	kpool1.Close() // process replacement: everything dropped

	mail2 := &stubSender{}
	mail2.refs = mail.refs // provider kept its acceptance log
	f2, _, _ := liveFullRig(t, dsn, mail2)
	out, err := f2.ReconcileIssuance(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if out != "confirmed" {
		t.Fatalf("reconcile = %q, want confirmed", out)
	}
	wakeWithAdopt(t, f2, tenant, wfID)
	w, err := f2.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusCompleted {
		t.Fatalf("status = %q", w.Status)
	}
	if mail.calls != 1 || mail2.calls != 0 {
		t.Fatalf("sends pre/post = %d/%d, want 1/0", mail.calls, mail2.calls)
	}
}

// Definite provider rejection on the PG stack terminates FAILED
// with a single attempt and no reconcile opening.
func TestLiveB2_DefiniteFailsTerminal(t *testing.T) {
	dsn := liveDSN(t)
	ctx := context.Background()
	tenant := "b2fail-" + time.Now().UTC().Format("150405.000000000")
	mail := &stubSender{fail: &providerkit.Error{Code: "refused"}}
	f, _, _ := liveFullRig(t, dsn, mail)
	wfID, approvalID, err := f.Start(ctx, tenant, "ana", validEstimate())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Decide(ctx, tenant, approvalID, "mom", true, "ok"); err != nil {
		t.Fatal(err)
	}
	// Exhaust retries: each wake refuses fast from the journal
	// (step errors expected; BusyError waits out the lease).
	deadline := time.Now().Add(60 * time.Second)
	for {
		// Resume errors expected (step failures refuse fast from
		// the journal; BusyError waits out the live lease); the
		// workflow status — never the error — decides the loop.
		_ = f.Resume(ctx, tenant, wfID)
		w, err := f.StatusOf(ctx, tenant, wfID)
		if err != nil {
			t.Fatal(err)
		}
		if w.Status == durable.StatusFailed {
			break
		}
		if w.Status == durable.StatusCompleted {
			t.Fatal("rejected issuance completed")
		}
		time.Sleep(200 * time.Millisecond)
		if time.Now().After(deadline) {
			t.Fatalf("never reached failed (last status %q)", w.Status)
		}
	}
	w, err := f.StatusOf(ctx, tenant, wfID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Status != durable.StatusFailed {
		t.Fatalf("status = %q, want failed", w.Status)
	}
	if mail.calls != 1 {
		t.Fatalf("sends = %d, want 1", mail.calls)
	}
}
