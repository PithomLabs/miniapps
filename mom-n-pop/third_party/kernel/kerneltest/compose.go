package kerneltest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/kernel/retry"
)

// fireDirect charges the mock provider outside any attempt context
// (crashed-after-send staging: the charge predates the adopter, and
// the adopter's re-fire under the same key must suppress).
func fireDirect(t *testing.T, url, key string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Idempotency-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
}

// baseTickPol is the generous bound non-timeout tick tests share
// (deadlines that never fire — timeout behavior has its own suite).
func baseTickPol() minirun.TickPolicy {
	return minirun.TickPolicy{Await: 5 * time.Second, Lease: time.Minute, MaxDuration: time.Minute}
}

// baseBatchPol is the generous bound non-timeout batch tests share.
func baseBatchPol() minirun.BatchPolicy {
	return minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute,
		MaxDuration: time.Minute, ItemTimeout: time.Minute,
		MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
}

// CheckTickEffectComposition pins Row 9 (tick ↔ effect composition):
// a business effect executed through DoEffect inside a Tick handler
// is never duplicated — sequential replays never re-invoke the
// attempt, and crash-adopt runs adopt-and-decide under the same
// provider key (a key-honoring provider charges exactly once).
func CheckTickEffectComposition(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "cmp-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}

	t.Run("replay-never-refires", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		prov := newMockProvider(true)
		defer prov.Close()
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "pay-1"}
		var attempts atomic.Int32
		handler := func(h minirun.HandlerCtx) ([]byte, error) {
			return []byte("done"), h.DoEffect(minirun.EffectSpec{
				Op: op, Perm: perm, Actor: "op", Lease: time.Minute,
			}, func(a minirun.AttemptCtx) (string, string, error) {
				attempts.Add(1)
				if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err != nil {
					return "", "", err
				}
				return journal.StateConfirmed, "charged", nil
			})
		}
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "comp-1", "op", baseTickPol(), handler)
		if err != nil || dup || string(out) != "done" {
			t.Fatalf("%s: first = %q dup=%v err=%v", name, out, dup, err)
		}
		for i := 0; i < 2; i++ {
			out, dup, err := minirun.Tick(ctx, s, "t", ns, "comp-1", "op", baseTickPol(), handler)
			if err != nil || !dup || string(out) != "done" {
				t.Fatalf("%s: replay %d = %q dup=%v err=%v", name, i, out, dup, err)
			}
		}
		if n := attempts.Load(); n != 1 {
			t.Fatalf("%s: attempt invocations = %d, want 1", name, n)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: charges = %d, want 1", name, n)
		}
		if n := prov.totalCalls(); n != 1 {
			t.Fatalf("%s: provider calls = %d, want 1", name, n)
		}
	})

	t.Run("crash-adopt-single-charge", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		prov := newMockProvider(true)
		defer prov.Close()
		opNS, opKey := ns+"-fx", "pay-2"
		// Crashed winner: tick claimed but orphaned; K5 attempt
		// open but undecided; provider already charged once under
		// the attempt's stable key (crashed after send).
		tk := idempotency.Key{Tenant: "t", Namespace: ns, Key: "comp-2"}
		if _, _, err := s.Idempotency.Claim(ctx, tk, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		jk := journal.Key{Tenant: "t", Namespace: opNS, Key: opKey}
		if _, err := s.Journal.Open(ctx, jk); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, jk); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, tk)
		fireDirect(t, prov.srv.URL+"/charge", idempotency.ProviderKey("t", opNS, opKey))
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: setup charges = %d", name, n)
		}
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "comp-2", "op", baseTickPol(),
			func(h minirun.HandlerCtx) ([]byte, error) {
				return []byte("recovered"), h.DoEffect(minirun.EffectSpec{
					Op:   minirun.Key{Tenant: "t", Namespace: opNS, Key: opKey},
					Perm: perm, Actor: "op", Lease: time.Minute,
				}, func(a minirun.AttemptCtx) (string, string, error) {
					if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err != nil {
						return "", "", err
					}
					return journal.StateConfirmed, "charged", nil
				})
			})
		if err != nil || dup || string(out) != "recovered" {
			t.Fatalf("%s: adopted = %q dup=%v err=%v", name, out, dup, err)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: total charges = %d, want 1 (single charge)", name, n)
		}
		if n := prov.totalCalls(); n != 2 {
			t.Fatalf("%s: total calls = %d, want 2 (crash + adopt)", name, n)
		}
	})
}

// CheckTickTenant pins Row 10: same tickID under different tenants
// runs independently (both complete with their own results);
// cross-tenant outcome reads hit ErrNoClaim (key-scoped refusal);
// K3 objects bind the tenant (a grant for tenant A's tick denies
// tenant B's same-ID tick).
func CheckTickTenant(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "tnt-" + name

	t.Run("independent-ticks", func(t *testing.T) {
		s := newStores()
		outA, dupA, err := minirun.Tick(ctx, s, "tenant-a", ns, "shared", "op", baseTickPol(),
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("A"), nil })
		if err != nil || dupA || string(outA) != "A" {
			t.Fatalf("%s: A = %q dup=%v err=%v", name, outA, dupA, err)
		}
		outB, dupB, err := minirun.Tick(ctx, s, "tenant-b", ns, "shared", "op", baseTickPol(),
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("B"), nil })
		if err != nil || dupB || string(outB) != "B" {
			t.Fatalf("%s: B = %q dup=%v err=%v", name, outB, dupB, err)
		}
		b := minirun.OpenStores(s)
		if got, err := b.TickResult(ctx, "tenant-a", ns, "shared"); err != nil || string(got) != "A" {
			t.Fatalf("%s: result A = %q %v", name, got, err)
		}
		if got, err := b.TickResult(ctx, "tenant-b", ns, "shared"); err != nil || string(got) != "B" {
			t.Fatalf("%s: result B = %q %v", name, got, err)
		}
		// Cross-tenant read of a tenant-A-only tick: no such claim.
		if _, _, err := minirun.Tick(ctx, s, "tenant-a", ns, "a-only", "op", baseTickPol(),
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("A"), nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := b.TickResult(ctx, "tenant-b", ns, "a-only"); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: cross-tenant read = %v, want ErrNoClaim", name, err)
		}
	})

	t.Run("k3-binds-tenant", func(t *testing.T) {
		s := newStores()
		s.Authz = authz.NewStaticPolicy([]authz.Grant{
			{Subject: "op", Object: minirun.TickObject("tenant-a", ns, "kt-1"), Operation: minirun.OpTickExecute},
		})
		never := func(minirun.HandlerCtx) ([]byte, error) {
			t.Error("cross-tenant tick ran")
			return []byte("x"), nil
		}
		if _, _, err := minirun.Tick(ctx, s, "tenant-b", ns, "kt-1", "op", baseTickPol(), never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: cross-tenant execution allowed: %v", name, err)
		}
	})
}

// CheckBatchTenant pins Row 22: same batchKey under different tenants
// completes independently (even with different item lists); tenant B
// cannot resume tenant A's batch (its call starts B's own cursor and
// leaves A's untouched); report reads for absent tenant keys hit
// ErrNoCursor.
func CheckBatchTenant(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "btn-" + name
	pol := baseBatchPol()

	t.Run("independent-batches", func(t *testing.T) {
		s := newStores()
		repA, _, err := minirun.RunBatch(ctx, s, "tenant-a", ns, "shared",
			[]minirun.Item{{ID: "a-0"}, {ID: "a-1"}}, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { return nil })
		if err != nil || repA.Completed != 2 {
			t.Fatalf("%s: A = %+v %v", name, repA, err)
		}
		repB, _, err := minirun.RunBatch(ctx, s, "tenant-b", ns, "shared",
			[]minirun.Item{{ID: "b-0"}}, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { return nil })
		if err != nil || repB.Completed != 1 || repB.Total != 1 {
			t.Fatalf("%s: B = %+v %v", name, repB, err)
		}
	})

	t.Run("no-cross-resume", func(t *testing.T) {
		s := newStores()
		aItems := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		if _, _, err := minirun.RunBatch(ctx, s, "tenant-a", ns, "iso-1", aItems, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { return nil }); err != nil {
			t.Fatal(err)
		}
		before, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "tenant-a", Namespace: ns, Batch: "iso-1"})
		if err != nil {
			t.Fatal(err)
		}
		// Tenant B presents A's key AND A's list: a fresh B cursor
		// (B's items run under B), A's cursor byte-identical.
		runs := 0
		repB, dupB, err := minirun.RunBatch(ctx, s, "tenant-b", ns, "iso-1", aItems, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { runs++; return nil })
		if err != nil || dupB || repB.Completed != 2 || runs != 2 {
			t.Fatalf("%s: B = %+v dup=%v err=%v runs=%d", name, repB, dupB, err, runs)
		}
		after, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "tenant-a", Namespace: ns, Batch: "iso-1"})
		if err != nil {
			t.Fatal(err)
		}
		if before.Offset != after.Offset || before.Status != after.Status ||
			before.Version != after.Version || before.ItemsDigest != after.ItemsDigest ||
			string(before.Report) != string(after.Report) {
			t.Fatalf("%s: A cursor moved: %+v -> %+v", name, before, after)
		}
		// Absent tenant key reads refuse.
		b := minirun.OpenStores(s)
		if _, err := b.BatchReport(ctx, "tenant-b", ns, "a-only-key"); !errors.Is(err, minirun.ErrNoCursor) {
			t.Fatalf("%s: cross-tenant report = %v, want ErrNoCursor", name, err)
		}
	})
}

// failOnceCursorStore fails one numbered Save (crash-choreography:
// the K6 write before it stands, the cursor write never lands).
type failOnceCursorStore struct {
	minirun.CursorStore
	mu     sync.Mutex
	calls  int
	failOn int
}

func (w *failOnceCursorStore) Save(ctx context.Context, k minirun.CursorKey, c minirun.Cursor) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	if w.failOn > 0 && w.calls == w.failOn {
		return errors.New("cursor save down (drill)")
	}
	return w.CursorStore.Save(ctx, k, c)
}

func (w *failOnceCursorStore) heal() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failOn = -1
}

// CheckCrashMidChunk pins Row 14: a crash between an item's K6
// Complete and its cursor Save resumes through the decided-item skip
// path (no re-execution, no skip, no cursor beyond durable
// outcomes).
func CheckCrashMidChunk(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "cmc-" + name
	s := newStores()
	wrapped := &failOnceCursorStore{CursorStore: s.Cursors, failOn: 1}
	s.Cursors = wrapped
	items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
	runs := map[string]int{}
	h := func(_ minirun.HandlerCtx, it minirun.Item) error {
		runs[it.ID]++
		return nil
	}
	// Save #1 (after item0's K6 Complete) dies: the run errors with
	// the store failure, and NO cursor exists yet.
	if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "chunk-1", items, baseBatchPol(), "op", h); err == nil ||
		!strings.Contains(err.Error(), "drill") {
		t.Fatalf("%s: err=%v, want the injected save failure", name, err)
	}
	if runs["i-0"] != 1 || runs["i-1"] != 0 {
		t.Fatalf("%s: runs=%v (want exactly i-0 once)", name, runs)
	}
	if _, err := wrapped.CursorStore.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "chunk-1"}); !errors.Is(err, minirun.ErrNoCursor) {
		t.Fatalf("%s: cursor exists despite failed save: %v", name, err)
	}
	// Healing resumes: item0's decided K6 record skips WITHOUT
	// re-running (the errItemDecided path), item1 runs, completion.
	wrapped.heal()
	rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "chunk-1", items, baseBatchPol(), "op", h)
	if err != nil || dup || rep.Completed != 2 || rep.Total != 2 {
		t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep, dup, err)
	}
	if runs["i-0"] != 1 || runs["i-1"] != 1 {
		t.Fatalf("%s: runs=%v after resume (want 1/1 — no dup, no skip)", name, runs)
	}
	if len(rep.Done) != 2 {
		t.Fatalf("%s: done=%v (want both ids)", name, rep.Done)
	}
}

// CheckSelectiveRetry pins Row 15: resuming an interrupted Continue
// batch runs ONLY undecided items (failed-recorded items keep their
// failure — never silently retried); partial and aborted reports
// persist readably through the BatchReport accessor.
func CheckSelectiveRetry(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "sel-" + name

	t.Run("continue-resume-skips-decided", func(t *testing.T) {
		s := newStores()
		wrapped := &failOnceCursorStore{CursorStore: s.Cursors, failOn: 2}
		s.Cursors = wrapped
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorContinue
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}, {ID: "i-2"}}
		runs := map[string]int{}
		h := func(_ minirun.HandlerCtx, it minirun.Item) error {
			runs[it.ID]++
			if it.ID == "i-1" {
				return errors.New("bad row")
			}
			return nil
		}
		// Save #2 (after i-1's Fail record) dies: cursor holds only
		// i-0; i-1's K6 record is terminally Failed.
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "sel-1", items, pol, "op", h); err == nil ||
			!strings.Contains(err.Error(), "drill") {
			t.Fatalf("%s: err=%v, want the injected save failure", name, err)
		}
		wrapped.heal()
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "sel-1", items, pol, "op", h)
		if err != nil || dup || rep.Completed != 2 || rep.Failed != 1 || rep.Errors["i-1"] != "bad row" {
			t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep, dup, err)
		}
		if runs["i-0"] != 1 || runs["i-1"] != 1 || runs["i-2"] != 1 {
			t.Fatalf("%s: runs=%v (want 1/1/1 — failed i-1 never retried)", name, runs)
		}
	})

	t.Run("reports-persist", func(t *testing.T) {
		s := newStores()
		b := minirun.OpenStores(s)
		// Aborted report: done prefix durable, no per-item error
		// recorded (the item is undecided, parked for redrive).
		abortPol := baseBatchPol()
		abortPol.OnError = minirun.OnErrorAbort
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "rep-abort", items, abortPol, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				if it.ID == "i-1" {
					return errors.New("boom")
				}
				return nil
			}); err == nil {
			t.Fatalf("%s: abort batch succeeded", name)
		}
		got, err := b.BatchReport(ctx, "t", ns, "rep-abort")
		if err != nil || got.Completed != 1 || got.Total != 2 || len(got.Done) != 1 || len(got.Errors) != 0 {
			t.Fatalf("%s: aborted report=%+v err=%v", name, got, err)
		}
		// Continue-partial report: per-item errors durable.
		contPol := baseBatchPol()
		contPol.OnError = minirun.OnErrorContinue
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "rep-cont", items, contPol, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				if it.ID == "i-1" {
					return errors.New("bad row")
				}
				return nil
			}); err != nil {
			t.Fatal(err)
		}
		got, err = b.BatchReport(ctx, "t", ns, "rep-cont")
		if err != nil || got.Completed != 1 || got.Failed != 1 || got.Errors["i-1"] != "bad row" {
			t.Fatalf("%s: partial report=%+v err=%v", name, got, err)
		}
	})
}

// CheckItemSingleCharge pins Row 16 at item granularity: a fenced
// item winner stands down without deciding; the adopted redrive
// re-fires under the same provider key; a key-honoring provider
// charges exactly once across both executions.
func CheckItemSingleCharge(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	items := []minirun.Item{{ID: "i-0"}}

	// fire-then-fence: the winner charges, THEN the fault arms (via
	// the provider's charge barrier — fault strictly after charge,
	// regardless of RTT). Pins effect-before-fence single charge.
	t.Run("fire-then-fence", func(t *testing.T) {
		ns := "chg-ordered-" + name
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		wrapped := &renewFailStore{Store: s.Idempotency}
		// Fault disarmed: renewals succeed until the first charge
		// lands (the barrier below arms it — deterministic order).
		s.Idempotency = wrapped
		prov := newMockProvider(true)
		defer prov.Close()
		prov.SetOnCharge(func() { wrapped.SetFail(true) })
		opNS, opKey := ns+"-fx", "chg-1"
		pol := baseBatchPol()
		pol.Lease = 150 * time.Millisecond
		pol.OnError = minirun.OnErrorAbort
		fire := func(a minirun.AttemptCtx) (string, string, error) {
			if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err != nil {
				return "", "", err
			}
			return journal.StateConfirmed, "charged", nil
		}
		newSpec := func() minirun.EffectSpec {
			return minirun.EffectSpec{
				Op:   minirun.Key{Tenant: "t", Namespace: opNS, Key: opKey},
				Perm: perm, Actor: "op", Lease: 150 * time.Millisecond,
			}
		}
		// First run: fire, then wait for the fence-loss cancel (the
		// winner stands down instead of deciding).
		handler := func(h minirun.HandlerCtx, _ minirun.Item) error {
			return h.DoEffect(newSpec(), func(a minirun.AttemptCtx) (string, string, error) {
				if _, _, err := fire(a); err != nil {
					return "", "", err
				}
				select {
				case <-a.Done():
					return "", "", a.Err() // fenced: outcome discarded
				case <-time.After(30 * time.Second):
					return "", "", errors.New("test stall")
				}
			})
		}
		// Resume: fire and decide (no fence loss on the healed path).
		resumeHandler := func(h minirun.HandlerCtx, _ minirun.Item) error {
			return h.DoEffect(newSpec(), fire)
		}
		_, _, err := minirun.RunBatch(ctx, s, "t", ns, "chg-1", items, pol, "op", handler)
		var dc *minirun.DriverConflictError
		if !errors.As(err, &dc) {
			t.Fatalf("%s: fenced item err=%v (%T), want DriverConflict", name, err, err)
		}
		ik := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("chg-1", "i-0")}
		if got, err := s.Idempotency.Lookup(ctx, ik); err != nil || got.Completed || got.Failed {
			t.Fatalf("%s: fenced item recorded: %+v %v", name, got, err)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: winner charges = %d", name, n)
		}
		kk := idempotency.Key{Tenant: "t", Namespace: opNS, Key: opKey}
		waitLeaseExpired(t, s.Idempotency, ik)
		waitLeaseExpired(t, s.Idempotency, kk)
		wrapped.SetFail(false)
		runs := 0
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "chg-1", items, pol, "op",
			func(h minirun.HandlerCtx, it minirun.Item) error {
				runs++
				return resumeHandler(h, it)
			})
		if err != nil || dup || rep.Completed != 1 {
			t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep, dup, err)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: total charges = %d, want 1 (single charge)", name, n)
		}
		if n := prov.totalCalls(); n != 2 {
			t.Fatalf("%s: total calls = %d, want 2 (both executions attempted)", name, n)
		}
		if runs != 1 {
			t.Fatalf("%s: resume handler runs = %d, want 1", name, runs)
		}
		eff, err := s.Journal.Lookup(ctx, journal.Key{Tenant: "t", Namespace: opNS, Key: opKey})
		if err != nil || eff.State != journal.StateConfirmed {
			t.Fatalf("%s: op = %+v %v", name, eff, err)
		}
	})

	// fence-before-start: the attempt arms the renewal fault at
	// ENTRY (post-Begin by construction — Begin precedes the call),
	// then waits for observed fence-loss BEFORE touching the
	// provider. Pins fail-closed (provider never contacted) plus
	// single-charge conservation across never-started + resume.
	// Fault-at-entry (not fault-at-t=0): arming before Begin risks
	// a PENDING journal row with an expired K6, which no adopt path
	// reaps (BUG-C, filed separately) — wedging the resume through
	// no fault of the pinned interleaving. The pinned order (fence
	// strictly before provider start) is exact either way.
	t.Run("fence-before-start", func(t *testing.T) {
		ns := "chg-prefenced-" + name
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		wrapped := &renewFailStore{Store: s.Idempotency}
		s.Idempotency = wrapped
		prov := newMockProvider(true)
		defer prov.Close()
		opNS, opKey := ns+"-fx", "chg-1"
		pol := baseBatchPol()
		pol.Lease = 150 * time.Millisecond
		pol.OnError = minirun.OnErrorAbort
		newSpec := func() minirun.EffectSpec {
			return minirun.EffectSpec{
				Op:   minirun.Key{Tenant: "t", Namespace: opNS, Key: opKey},
				Perm: perm, Actor: "op", Lease: 150 * time.Millisecond,
			}
		}
		// Arm at attempt entry, attempt only after fence-loss is
		// OBSERVED (Done channel — no timing assumption): the
		// provider call must be refused.
		handler := func(h minirun.HandlerCtx, _ minirun.Item) error {
			return h.DoEffect(newSpec(), func(a minirun.AttemptCtx) (string, string, error) {
				wrapped.SetFail(true)
				select {
				case <-a.Done():
					// Fence provably lost — the call below must
					// be refused (fail-closed, never sent).
				case <-time.After(30 * time.Second):
					return "", "", errors.New("test stall: fence never lost")
				}
				if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err == nil {
					return "", "", errors.New("provider contacted after fence loss")
				}
				return "", "", a.Err()
			})
		}
		_, _, err := minirun.RunBatch(ctx, s, "t", ns, "chg-1", items, pol, "op", handler)
		var dc *minirun.DriverConflictError
		if !errors.As(err, &dc) {
			t.Fatalf("%s: prefenced item err=%v (%T), want DriverConflict", name, err, err)
		}
		ik := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("chg-1", "i-0")}
		if got, err := s.Idempotency.Lookup(ctx, ik); err != nil || got.Completed || got.Failed {
			t.Fatalf("%s: prefenced item recorded: %+v %v", name, got, err)
		}
		if n := prov.totalCharges(); n != 0 {
			t.Fatalf("%s: prefenced charges = %d, want 0 (fail-closed)", name, n)
		}
		if n := prov.totalCalls(); n != 0 {
			t.Fatalf("%s: prefenced calls = %d, want 0 (provider never contacted)", name, n)
		}
		// Heal and resume: the never-started op redrives and charges
		// exactly once (single charge conserved).
		kk := idempotency.Key{Tenant: "t", Namespace: opNS, Key: opKey}
		waitLeaseExpired(t, s.Idempotency, ik)
		waitLeaseExpired(t, s.Idempotency, kk)
		wrapped.SetFail(false)
		runs := 0
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "chg-1", items, pol, "op",
			func(h minirun.HandlerCtx, it minirun.Item) error {
				runs++
				return h.DoEffect(newSpec(), func(a minirun.AttemptCtx) (string, string, error) {
					if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err != nil {
						return "", "", err
					}
					return journal.StateConfirmed, "charged", nil
				})
			})
		if err != nil || dup || rep.Completed != 1 {
			t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep, dup, err)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: total charges = %d, want 1 (single charge)", name, n)
		}
		if n := prov.totalCalls(); n != 1 {
			t.Fatalf("%s: total calls = %d, want 1 (resume only)", name, n)
		}
		if runs != 1 {
			t.Fatalf("%s: resume handler runs = %d, want 1", name, runs)
		}
		eff, err := s.Journal.Lookup(ctx, journal.Key{Tenant: "t", Namespace: opNS, Key: opKey})
		if err != nil || eff.State != journal.StateConfirmed {
			t.Fatalf("%s: op = %+v %v", name, eff, err)
		}
	})
}

// CheckDuplicateItemDelivery pins duplicate convergence at item
// granularity: a staggered second driver conflicts on the live item
// (never double-executes), then redrives into the winner's replay.
func CheckDuplicateItemDelivery(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "dup-" + name
	s := newStores()
	items := []minirun.Item{{ID: "i-0"}}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var runs atomic.Int32
	firstDone := make(chan struct{})
	var firstErr error
	go func() {
		defer close(firstDone)
		_, _, firstErr = minirun.RunBatch(ctx, s, "t", ns, "dup-1", items, baseBatchPol(), "op",
			func(_ minirun.HandlerCtx, _ minirun.Item) error {
				runs.Add(1)
				once.Do(func() { close(entered) })
				<-release
				return nil
			})
	}()
	<-entered
	// Driver 1 holds the item (claimed, in handler): driver 2 must
	// conflict, not execute.
	_, _, err := minirun.RunBatch(ctx, s, "t", ns, "dup-1", items, baseBatchPol(), "op",
		func(minirun.HandlerCtx, minirun.Item) error {
			runs.Add(1)
			return nil
		})
	var dc *minirun.DriverConflictError
	if !errors.As(err, &dc) {
		t.Fatalf("%s: staggered driver err=%v (%T), want DriverConflict", name, err, err)
	}
	close(release)
	<-firstDone
	if firstErr != nil {
		t.Fatalf("%s: first driver: %v", name, firstErr)
	}
	// Redrive converges into the completed replay.
	rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "dup-1", items, baseBatchPol(), "op",
		func(minirun.HandlerCtx, minirun.Item) error {
			runs.Add(1)
			return nil
		})
	if err != nil || !dup || rep.Completed != 1 {
		t.Fatalf("%s: redrive=%+v dup=%v err=%v", name, rep, dup, err)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("%s: item runs = %d, want exactly 1", name, n)
	}
}

// CheckItemRenewalStanddown pins the Row 17 batch analogue of the
// tick stand-down: an item winner whose renewal dies makes zero
// provider calls and records nothing (no cursor either); a healed
// resume adopts and completes with exactly one provider call overall.
func CheckItemRenewalStanddown(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "isd-" + name
	s := newStores()
	wrapped := &renewFailStore{Store: s.Idempotency}
	wrapped.SetFail(true)
	s.Idempotency = wrapped
	pol := baseBatchPol()
	pol.Lease = 150 * time.Millisecond
	pol.OnError = minirun.OnErrorAbort
	var calls atomic.Int32
	standby := func(h minirun.HandlerCtx) error {
		select {
		case <-h.Done():
			return h.Err() // canceled: no provider call
		case <-time.After(30 * time.Second):
			calls.Add(1)
			return nil
		}
	}
	_, _, err := minirun.RunBatch(ctx, s, "t", ns, "stand-1", []minirun.Item{{ID: "i-0"}}, pol, "op",
		func(h minirun.HandlerCtx, _ minirun.Item) error { return standby(h) })
	var dc *minirun.DriverConflictError
	if !errors.As(err, &dc) {
		t.Fatalf("%s: fenced item err=%v (%T), want DriverConflict", name, err, err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("%s: fenced item made %d provider calls", name, n)
	}
	ik := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("stand-1", "i-0")}
	if got, err := s.Idempotency.Lookup(ctx, ik); err != nil || got.Completed || got.Failed {
		t.Fatalf("%s: fenced item recorded: %+v %v", name, got, err)
	}
	if _, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "stand-1"}); !errors.Is(err, minirun.ErrNoCursor) {
		t.Fatalf("%s: fenced run left a cursor: %v", name, err)
	}
	wrapped.SetFail(false)
	waitLeaseExpired(t, s.Idempotency, ik)
	rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "stand-1", []minirun.Item{{ID: "i-0"}}, pol, "op",
		func(_ minirun.HandlerCtx, _ minirun.Item) error {
			calls.Add(1)
			return nil
		})
	if err != nil || dup || rep.Completed != 1 {
		t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep, dup, err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("%s: total provider calls = %d, want 1", name, n)
	}
}

// CheckConflictRedriveConverge closes the Row 17 loop: a racing wave
// elects at most one full winner (zero is possible — leaders can
// mutually conflict while every other driver is already out; see
// concurrent-drivers), and every loser's redrive converges into the
// identical completed report (completions precede replays, each item
// runs exactly once overall — no second winner, no wedge).
func CheckConflictRedriveConverge(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "cvg-" + name
	s := newStores()
	items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}, {ID: "i-2"}, {ID: "i-3"}}
	var mu sync.Mutex
	runs := map[string]int{}
	h := func(_ minirun.HandlerCtx, it minirun.Item) error {
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		runs[it.ID]++
		mu.Unlock()
		return nil
	}
	const racers = 8
	var wg sync.WaitGroup
	errs := make([]error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, errs[i] = minirun.RunBatch(ctx, s, "t", ns, "converge", items, baseBatchPol(), "op", h)
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
			continue
		}
		var dc *minirun.DriverConflictError
		if !errors.As(err, &dc) {
			t.Fatalf("%s: non-conflict loser err = %v", name, err)
		}
	}
	if wins > 1 {
		t.Fatalf("%s: %d full winners, want at most 1 (cursor fork)", name, wins)
	}
	// Every loser redrives: completions (4/4, first) precede replays,
	// and at least one replay proves terminal stability.
	seenReplay := false
	for i, err := range errs {
		if err == nil {
			continue
		}
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "converge", items, baseBatchPol(), "op", h)
		if err != nil || rep.Completed != 4 || rep.Total != 4 {
			t.Fatalf("%s: loser %d redrive=%+v dup=%v err=%v", name, i, rep, dup, err)
		}
		if dup {
			seenReplay = true
		} else if seenReplay {
			t.Fatalf("%s: loser %d completed after a replay (terminal instability)", name, i)
		}
	}
	if !seenReplay {
		t.Fatalf("%s: no completed replay after redrive", name)
	}
	mu.Lock()
	defer mu.Unlock()
	for id, n := range runs {
		if n != 1 {
			t.Fatalf("%s: item %s ran %d times", name, id, n)
		}
	}
}

// CheckConflictingLists pins Row 21's narrow gap: two drivers racing
// one batch key with DIFFERENT item lists elect exactly one cursor
// winner (no fork); the loser conflicts or refuses on digest, and
// its list stays refused afterwards while the winner replays.
func CheckConflictingLists(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "cfl-" + name
	s := newStores()
	listA := []minirun.Item{{ID: "a-0"}, {ID: "a-1"}}
	listB := []minirun.Item{{ID: "b-0"}, {ID: "b-1"}}
	var mu sync.Mutex
	runs := map[string]int{}
	h := func(_ minirun.HandlerCtx, it minirun.Item) error {
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		runs[it.ID]++
		mu.Unlock()
		return nil
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var errA, errB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _, errA = minirun.RunBatch(ctx, s, "t", ns, "clash", listA, baseBatchPol(), "op", h)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, _, errB = minirun.RunBatch(ctx, s, "t", ns, "clash", listB, baseBatchPol(), "op", h)
	}()
	close(start)
	wg.Wait()
	if errA == nil && errB == nil {
		t.Fatalf("%s: both lists won (cursor fork)", name)
	}
	if errA != nil && errB != nil {
		// One side must have won outright: a double failure means
		// neither completed (wedge or double conflict).
		t.Fatalf("%s: no winner (A=%v B=%v)", name, errA, errB)
	}
	loserErr := errB
	winList, loseList := listA, listB
	if errA != nil {
		loserErr = errA
		winList, loseList = listB, listA
	}
	var dc *minirun.DriverConflictError
	if !errors.As(loserErr, &dc) && !strings.Contains(loserErr.Error(), "different item list") {
		t.Fatalf("%s: loser err=%v (want conflict or digest refusal)", name, loserErr)
	}
	// The cursor holds exactly one list: the winner replays, the
	// loser stays refused, the terminal report is coherent.
	rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "clash", winList, baseBatchPol(), "op", h)
	if err != nil || !dup || rep.Completed != 2 || rep.Total != 2 {
		t.Fatalf("%s: winner replay=%+v dup=%v err=%v", name, rep, dup, err)
	}
	if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "clash", loseList, baseBatchPol(), "op", h); err == nil ||
		!strings.Contains(err.Error(), "different item list") {
		t.Fatalf("%s: loser retry err=%v, want digest refusal", name, err)
	}
	cur, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "clash"})
	if err != nil || cur.Status != minirun.CursorCompleted || cur.Offset != 2 {
		t.Fatalf("%s: cursor=%+v err=%v (single completed chain)", name, cur, err)
	}
	winIDs := []string{"a-0", "a-1"}
	if errA != nil {
		winIDs = []string{"b-0", "b-1"}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, id := range winIDs {
		if runs[id] != 1 {
			t.Fatalf("%s: winner item %s ran %d times", name, id, runs[id])
		}
	}
}

// CheckOrderingEnforced pins Row 18's runner rule: a handler that
// swallows a DoEffect error and reports success fails loudly — the
// tick fails (never completes past the unconfirmed effect) and the
// item fails through OnError (never advances silently). The effect
// rows themselves keep their recorded outcomes.
func CheckOrderingEnforced(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "ord-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}

	t.Run("tick-swallow-fails", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ord-t"}
		_, _, err := minirun.Tick(ctx, s, "t", ns, "ord-1", "op", baseTickPol(),
			func(h minirun.HandlerCtx) ([]byte, error) {
				_ = h.DoEffect(minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute},
					func(minirun.AttemptCtx) (string, string, error) {
						return "", "", errors.New("card declined")
					})
				return []byte("ok"), nil // swallowed: success despite the failed effect
			})
		var unconf *minirun.UnconfirmedEffectError
		if !errors.As(err, &unconf) {
			t.Fatalf("%s: err=%v (%T), want UnconfirmedEffectError", name, err, err)
		}
		got, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "ord-1"})
		if err != nil || !got.Failed || got.Completed {
			t.Fatalf("%s: tick recorded completion past unconfirmed effect: %+v %v", name, got, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(op))
		if err != nil || eff.State != journal.StateFailed {
			t.Fatalf("%s: effect=%+v err=%v (recorded FAILED stands)", name, eff, err)
		}
	})

	t.Run("batch-swallow-aborts", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ord-b"}
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorAbort
		_, _, err := minirun.RunBatch(ctx, s, "t", ns, "ord-2", []minirun.Item{{ID: "i-0"}}, pol, "op",
			func(h minirun.HandlerCtx, _ minirun.Item) error {
				_ = h.DoEffect(minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute},
					func(minirun.AttemptCtx) (string, string, error) {
						return journal.StateUnknown, "timeout-after-send", nil
					})
				return nil // swallowed: success despite UNKNOWN
			})
		if err == nil || !strings.Contains(err.Error(), "unconfirmed effect") {
			t.Fatalf("%s: err=%v, want abort carrying UnconfirmedEffectError", name, err)
		}
		cur, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "ord-2"})
		if err != nil || cur.Offset != 0 || cur.Status != minirun.CursorAborted {
			t.Fatalf("%s: cursor=%+v err=%v (must not advance past UNKNOWN)", name, cur, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(op))
		if err != nil || eff.State != journal.StateUnknown {
			t.Fatalf("%s: effect=%+v err=%v (UNKNOWN preserved for reconciliation)", name, eff, err)
		}
	})

	t.Run("batch-swallow-continue-records", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ord-c"}
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorContinue
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "ord-3", []minirun.Item{{ID: "i-0"}}, pol, "op",
			func(h minirun.HandlerCtx, _ minirun.Item) error {
				_ = h.DoEffect(minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute},
					func(minirun.AttemptCtx) (string, string, error) {
						return "", "", errors.New("card declined")
					})
				return nil
			})
		if err != nil {
			t.Fatalf("%s: continue batch errored: %v", name, err)
		}
		if rep.Failed != 1 || !strings.Contains(rep.Errors["i-0"], "unconfirmed effect") {
			t.Fatalf("%s: report=%+v (want recorded unconfirmed failure)", name, rep)
		}
	})

	t.Run("confirmed-advances", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ord-ok"}
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "ord-4", []minirun.Item{{ID: "i-0"}}, baseBatchPol(), "op",
			func(h minirun.HandlerCtx, _ minirun.Item) error {
				return h.DoEffect(minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute},
					func(minirun.AttemptCtx) (string, string, error) {
						return journal.StateConfirmed, "ok", nil
					})
			})
		if err != nil || rep.Completed != 1 {
			t.Fatalf("%s: honest batch=%+v err=%v", name, rep, err)
		}
	})
}

// CheckRetryExhaustionReport pins the Row 23 exhaustion leg: an item
// whose handler exhausts K7 retries records the exhaustion as its
// per-item failure (explicit in the report, never silent).
func CheckRetryExhaustionReport(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "exh-" + name
	s := newStores()
	pol := baseBatchPol()
	pol.OnError = minirun.OnErrorContinue
	rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "exh-1",
		[]minirun.Item{{ID: "i-0"}, {ID: "i-1"}}, pol, "op",
		func(_ minirun.HandlerCtx, it minirun.Item) error {
			if it.ID != "i-0" {
				return nil
			}
			rp := retry.Policy{MaxAttempts: 3, InitialBackoff: time.Millisecond, Multiplier: 1}
			_, err := retry.Runner(ctx, rp, time.Now, retry.Sleep,
				func(int) (retry.Class, time.Duration, error) {
					return retry.Retryable, 0, errors.New("provider down")
				})
			return err
		})
	if err != nil {
		t.Fatalf("%s: continue batch errored: %v", name, err)
	}
	if rep.Completed != 1 || rep.Failed != 1 || !strings.Contains(rep.Errors["i-0"], "attempts exhausted") {
		t.Fatalf("%s: report=%+v (want explicit exhaustion failure)", name, rep)
	}
}
