package kerneltest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// CheckTick pins Class B over any Stores: first claim runs once,
// concurrent redeliveries collapse onto the winner's outcome, and
// terminal failures replay instead of re-executing.
func CheckTick(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	s := newStores()
	ns := "tick-" + name

	runs := 0
	out, dup, err := minirun.Tick(ctx, s, "t", ns, "fire-1", "op",
		minirun.TickPolicy{Await: 5 * time.Second, Lease: time.Minute, MaxDuration: time.Minute}, func(minirun.HandlerCtx) ([]byte, error) {
			runs++
			return []byte("done"), nil
		})
	if err != nil || dup || string(out) != "done" || runs != 1 {
		t.Fatalf("%s: first = %q dup=%v err=%v runs=%d", name, out, dup, err, runs)
	}
	out2, dup2, err := minirun.Tick(ctx, s, "t", ns, "fire-1", "op",
		minirun.TickPolicy{Await: 5 * time.Second, Lease: time.Minute, MaxDuration: time.Minute}, func(minirun.HandlerCtx) ([]byte, error) {
			runs++
			return []byte("again"), nil
		})
	if err != nil || !dup2 || string(out2) != "done" || runs != 1 {
		t.Fatalf("%s: replay = %q dup=%v err=%v runs=%d", name, out2, dup2, err, runs)
	}
	// Concurrent redelivery: N racers, one execution, all read it.
	var wg sync.WaitGroup
	type res struct {
		out []byte
		dup bool
		err error
	}
	got := make([]res, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			o, d, e := minirun.Tick(ctx, s, "t", ns, "fire-race", "op",
				minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute}, func(minirun.HandlerCtx) ([]byte, error) {
					time.Sleep(200 * time.Millisecond)
					return []byte("winner"), nil
				})
			got[i] = res{o, d, e}
		}(i)
	}
	wg.Wait()
	for i, r := range got {
		if r.err != nil || string(r.out) != "winner" {
			t.Fatalf("%s: racer %d = %q, %v", name, i, r.out, r.err)
		}
	}
	// Terminal failure replays (no silent re-execution).
	_, _, err = minirun.Tick(ctx, s, "t", ns, "fire-fail", "op",
		minirun.TickPolicy{Lease: time.Minute, MaxDuration: time.Minute}, func(minirun.HandlerCtx) ([]byte, error) {
			return nil, fmt.Errorf("provider down")
		})
	if err == nil {
		t.Fatalf("%s: failing tick succeeded", name)
	}
	_, _, err = minirun.Tick(ctx, s, "t", ns, "fire-fail", "op",
		minirun.TickPolicy{Lease: time.Minute, MaxDuration: time.Minute}, func(minirun.HandlerCtx) ([]byte, error) {
			return []byte("x"), nil
		})
	if err == nil {
		t.Fatalf("%s: failed tick re-executed on replay", name)
	}
	// No hidden retry loop: a failing tick runs its handler exactly
	// once per logical attempt — concurrent failing racers all read
	// the one failure, never re-execute (K7 retries compose in
	// userland through typed DoRetry; Tick itself never loops).
	var failRuns atomic.Int32
	var failWg sync.WaitGroup
	failErrs := make([]error, 8)
	for i := 0; i < 8; i++ {
		failWg.Add(1)
		go func(i int) {
			defer failWg.Done()
			_, _, failErrs[i] = minirun.Tick(ctx, s, "t", ns, "fire-failrace", "op",
				minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute}, func(minirun.HandlerCtx) ([]byte, error) {
					failRuns.Add(1)
					return nil, fmt.Errorf("provider down")
				})
		}(i)
	}
	failWg.Wait()
	for i, err := range failErrs {
		if err == nil {
			t.Fatalf("%s: failing racer %d succeeded", name, i)
		}
	}
	if n := failRuns.Load(); n != 1 {
		t.Fatalf("%s: failing tick ran %d times, want exactly 1 (no hidden retry)", name, n)
	}
	// Fenced handler stands down without recording (F1): a handler
	// reporting lost ownership must redrive, never certify a
	// terminal business failure. Redrive past expiry adopts and
	// completes (recoverability, not just non-record).
	t.Run("fenced-handler-stands-down", func(t *testing.T) {
		s := newStores()
		fns := ns + "-fx"
		key := idempotency.Key{Tenant: "t", Namespace: fns, Key: "fenced-1"}
		ctl := minirun.TickControlKey{Tenant: "t", Namespace: fns, Tick: "fenced-1"}
		runs := 0
		_, dup, err := minirun.Tick(ctx, s, "t", fns, "fenced-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: 300 * time.Millisecond, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				runs++
				return nil, idempotency.ErrFenced
			})
		if !errors.Is(err, idempotency.ErrFenced) || dup {
			t.Fatalf("%s: err=%v dup=%v, want ErrFenced stand-down", name, err, dup)
		}
		out, err := s.Idempotency.Lookup(ctx, key)
		if err != nil || out.Completed || out.Failed {
			t.Fatalf("%s: K6 recorded despite stand-down: %+v %v", name, out, err)
		}
		cc, err := s.TickControls.Load(ctx, ctl)
		if err != nil || cc.State != minirun.TickControlRunning {
			t.Fatalf("%s: control=%+v err=%v, want running", name, cc, err)
		}
		waitLeaseExpired(t, s.Idempotency, key)
		out2, dup2, err := minirun.Tick(ctx, s, "t", fns, "fenced-1", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				runs++
				return []byte("v"), nil
			})
		if err != nil || dup2 || string(out2) != "v" || runs != 2 {
			t.Fatalf("%s: redrive=%q dup=%v err=%v runs=%d", name, out2, dup2, err, runs)
		}
	})
}

// CheckBatch pins Class C over any Stores: bounded refusal,
// exactly-once per item, cursor resume after abort, partial-failure
// reports under Continue, replay without re-execution, and
// resume-with-different-items rejected.
func CheckBatch(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	s := newStores()
	ns := "batch-" + name
	items := func(n int) []minirun.Item {
		var out []minirun.Item
		for i := 0; i < n; i++ {
			out = append(out, minirun.Item{ID: fmt.Sprintf("i-%d", i)})
		}
		return out
	}
	okHandler := func(minirun.HandlerCtx, minirun.Item) error { return nil }

	// Bound enforced before anything runs.
	if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "big", items(5),
		minirun.BatchPolicy{MaxItems: 2, Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op", okHandler); err == nil {
		t.Fatalf("%s: oversized batch accepted", name)
	}
	// Happy path with per-item execution counting.
	runs := map[string]int{}
	rep, replayed, err := minirun.RunBatch(ctx, s, "t", ns, "b1", items(4),
		minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op", func(_ minirun.HandlerCtx, it minirun.Item) error {
			runs[it.ID]++
			return nil
		})
	if err != nil || replayed || rep.Completed != 4 || rep.Failed != 0 || rep.Total != 4 {
		t.Fatalf("%s: happy = %+v replayed=%v err=%v", name, rep, replayed, err)
	}
	// Replay: no re-execution, same report.
	rep2, replayed2, err := minirun.RunBatch(ctx, s, "t", ns, "b1", items(4),
		minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op", func(_ minirun.HandlerCtx, it minirun.Item) error {
			runs[it.ID]++
			return nil
		})
	if err != nil || !replayed2 || rep2.Completed != 4 {
		t.Fatalf("%s: replay = %+v replayed=%v err=%v", name, rep2, replayed2, err)
	}
	for id, n := range runs {
		if n != 1 {
			t.Fatalf("%s: item %s ran %d times", name, id, n)
		}
	}
	// Abort: stops at first failure; resume redrives and completes.
	// Redrive adopts past expiry (short lease + polled lapse keep
	// the test fast and deterministic).
	flaky := map[string]int{}
	abortPol := minirun.BatchPolicy{MaxItems: 10, Lease: 150 * time.Millisecond, OnError: minirun.OnErrorAbort, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
	_, _, err = minirun.RunBatch(ctx, s, "t", ns, "b2", items(3), abortPol, "op",
		func(_ minirun.HandlerCtx, it minirun.Item) error {
			flaky[it.ID]++
			if it.ID == "i-1" && flaky[it.ID] == 1 {
				return fmt.Errorf("boom")
			}
			return nil
		})
	if err == nil {
		t.Fatalf("%s: abort batch succeeded", name)
	}
	waitLeaseExpired(t, s.Idempotency, idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("b2", "i-1")})
	rep3, replayed3, err := minirun.RunBatch(ctx, s, "t", ns, "b2", items(3), abortPol, "op",
		func(_ minirun.HandlerCtx, it minirun.Item) error {
			flaky[it.ID]++
			if it.ID == "i-1" && flaky[it.ID] == 1 {
				return fmt.Errorf("boom")
			}
			return nil
		})
	if err != nil || replayed3 || rep3.Completed != 3 || rep3.Failed != 0 {
		t.Fatalf("%s: resumed = %+v replayed=%v err=%v", name, rep3, replayed3, err)
	}
	if flaky["i-0"] != 1 || flaky["i-1"] != 2 || flaky["i-2"] != 1 {
		t.Fatalf("%s: run counts = %v (want 1/2/1)", name, flaky)
	}
	// Continue: partial failure completes with per-item errors.
	rep4, _, err := minirun.RunBatch(ctx, s, "t", ns, "b3", items(3),
		minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, OnError: minirun.OnErrorContinue, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op",
		func(_ minirun.HandlerCtx, it minirun.Item) error {
			if it.ID == "i-1" {
				return fmt.Errorf("bad row")
			}
			return nil
		})
	if err != nil {
		t.Fatalf("%s: continue batch errored: %v", name, err)
	}
	if rep4.Completed != 2 || rep4.Failed != 1 || rep4.Errors["i-1"] != "bad row" {
		t.Fatalf("%s: partial = %+v", name, rep4)
	}
	// Resume with a different item list is refused.
	if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "b1", items(5),
		minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op", okHandler); err == nil {
		t.Fatalf("%s: shape-changed resume accepted", name)
	}
	// Fenced handler conflicts without recording (F1): under
	// Continue, a handler reporting lost ownership must redrive
	// (conflict, cursor untouched, K6 undecided) — never certify
	// Failed:1. Redrive past expiry completes exactly once.
	t.Run("fenced-handler-conflicts", func(t *testing.T) {
		s := newStores()
		bns := ns + "-fx"
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorContinue
		pol.Lease = 300 * time.Millisecond
		items := []minirun.Item{{ID: "i-0"}}
		runs := 0
		rep, dup, err := minirun.RunBatch(ctx, s, "t", bns, "fx-1", items, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error {
				runs++
				return idempotency.ErrFenced
			})
		var dc *minirun.DriverConflictError
		if !errors.As(err, &dc) || dup {
			t.Fatalf("%s: err=%v dup=%v, want DriverConflict", name, err, dup)
		}
		if rep.Completed != 0 || rep.Failed != 0 {
			t.Fatalf("%s: rep=%+v, want zero counts (nothing recorded)", name, rep)
		}
		ik := idempotency.Key{Tenant: "t", Namespace: bns, Key: idempotency.Join("fx-1", "i-0")}
		out, err := s.Idempotency.Lookup(ctx, ik)
		if err != nil || out.Completed || out.Failed {
			t.Fatalf("%s: K6 recorded despite conflict: %+v %v", name, out, err)
		}
		waitLeaseExpired(t, s.Idempotency, ik)
		rep2, dup2, err := minirun.RunBatch(ctx, s, "t", bns, "fx-1", items, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error {
				runs++
				return nil
			})
		if err != nil || dup2 || rep2.Completed != 1 || runs != 2 {
			t.Fatalf("%s: redrive=%+v dup=%v err=%v runs=%d", name, rep2, dup2, err, runs)
		}
	})
	// Op-in-progress elsewhere conflicts without recording (F1, same
	// invariant as fenced: a redriveable ownership outcome, never a
	// terminal business failure).
	t.Run("in-progress-handler-conflicts", func(t *testing.T) {
		s := newStores()
		bns := ns + "-ip"
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorContinue
		items := []minirun.Item{{ID: "i-0"}}
		rep, dup, err := minirun.RunBatch(ctx, s, "t", bns, "ip-1", items, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error {
				return &minirun.EffectInProgressError{Op: minirun.Key{Tenant: "t", Namespace: bns, Key: "op-1"}}
			})
		var dc *minirun.DriverConflictError
		if !errors.As(err, &dc) || dup {
			t.Fatalf("%s: err=%v dup=%v, want DriverConflict", name, err, dup)
		}
		if rep.Completed != 0 || rep.Failed != 0 {
			t.Fatalf("%s: rep=%+v, want zero counts (nothing recorded)", name, rep)
		}
	})
	// Outer cancel + plain handler outcome records identically both
	// legs (F1 repro 3): caller withdrawal is not ownership loss —
	// the healthy owner's outcome records on the detached record
	// ctx (tick parity), never conflicts-or-records by backend.
	t.Run("outer-cancel-records-plain-outcome", func(t *testing.T) {
		s := newStores()
		bns := ns + "-oc1"
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorContinue
		items := []minirun.Item{{ID: "i-0"}}
		cctx, cancel := context.WithCancel(ctx)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		var rep minirun.BatchReport
		go func() {
			var err error
			rep, _, err = minirun.RunBatch(cctx, s, "t", bns, "oc-1", items, pol, "op",
				func(minirun.HandlerCtx, minirun.Item) error {
					once.Do(func() { close(entered) })
					<-release
					return errors.New("boom")
				})
			done <- err
		}()
		<-entered
		cancel()
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("%s: err=%v, want recorded-then-completed (nil)", name, err)
		}
		if rep.Completed != 0 || rep.Failed != 1 || rep.Errors["i-0"] != "boom" {
			t.Fatalf("%s: rep=%+v, want Failed:1(boom) both legs", name, rep)
		}
		ik := idempotency.Key{Tenant: "t", Namespace: bns, Key: idempotency.Join("oc-1", "i-0")}
		out, err := s.Idempotency.Lookup(ctx, ik)
		if err != nil || !out.Failed || out.ErrText != "boom" {
			t.Fatalf("%s: K6=%+v %v, want Failed(boom)", name, out, err)
		}
	})
	// Outer cancel + fenced handler conflicts identically both legs
	// (F1): same mapping arm on Memory and PG (not Renew-accident
	// on one and mapping on the other).
	t.Run("outer-cancel-fenced-handler-conflicts", func(t *testing.T) {
		s := newStores()
		bns := ns + "-oc2"
		pol := baseBatchPol()
		pol.OnError = minirun.OnErrorContinue
		items := []minirun.Item{{ID: "i-0"}}
		cctx, cancel := context.WithCancel(ctx)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		var rep minirun.BatchReport
		go func() {
			var err error
			rep, _, err = minirun.RunBatch(cctx, s, "t", bns, "oc-2", items, pol, "op",
				func(minirun.HandlerCtx, minirun.Item) error {
					once.Do(func() { close(entered) })
					<-release
					return idempotency.ErrFenced
				})
			done <- err
		}()
		<-entered
		cancel()
		close(release)
		var dc *minirun.DriverConflictError
		if err := <-done; !errors.As(err, &dc) {
			t.Fatalf("%s: err=%v, want DriverConflict both legs", name, err)
		}
		if rep.Completed != 0 || rep.Failed != 0 {
			t.Fatalf("%s: rep=%+v, want zero counts", name, rep)
		}
	})
	// Outer cancel stops before the next item (F1 gate): item 1
	// records on the detached ctx, then the run returns the
	// caller's cancellation with item 2 never started — identical
	// both legs.
	t.Run("outer-cancel-stops-before-next-item", func(t *testing.T) {
		s := newStores()
		bns := ns + "-oc3"
		pol := baseBatchPol()
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		cctx, cancel := context.WithCancel(ctx)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		var runs atomic.Int32
		done := make(chan error, 1)
		var rep minirun.BatchReport
		go func() {
			var err error
			rep, _, err = minirun.RunBatch(cctx, s, "t", bns, "oc-3", items, pol, "op",
				func(_ minirun.HandlerCtx, it minirun.Item) error {
					runs.Add(1)
					if it.ID == "i-0" {
						once.Do(func() { close(entered) })
						<-release
					}
					return nil
				})
			done <- err
		}()
		<-entered
		cancel()
		close(release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: err=%v, want context.Canceled", name, err)
		}
		if n := runs.Load(); n != 1 {
			t.Fatalf("%s: runs=%d, want exactly 1 (item 2 never starts)", name, n)
		}
		if rep.Completed != 1 || rep.Failed != 0 {
			t.Fatalf("%s: rep=%+v, want item 1 recorded", name, rep)
		}
	})
}

// CheckDoEffect pins the effectful-operation composition: denied
// permissions journal nothing; CONFIRMED/FAILED/UNKNOWN outcomes
// flow through journal + receipt + audit; terminal replays never
// re-execute; error returns are typed.
func CheckDoEffect(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	s := newStores()
	ns := "fx-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	spec := func(key string) minirun.EffectSpec {
		return minirun.EffectSpec{
			Op:   journal.Key{Tenant: "t", Namespace: ns, Key: key},
			Perm: perm, Actor: "op", Lease: time.Minute,
		}
	}
	confirm := func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateConfirmed, "provider:ok", nil
	}
	// Happy path: allowed + confirmed.
	if err := minirun.DoEffect(ctx, s, spec("e1"), confirm); err != nil {
		t.Fatalf("%s: confirm: %v", name, err)
	}
	// Replay: no re-execution (the attempt func would fail the test).
	called := false
	if err := minirun.DoEffect(ctx, s, spec("e1"), func(minirun.AttemptCtx) (string, string, error) {
		called = true
		return journal.StateConfirmed, "x", nil
	}); err != nil || called {
		t.Fatalf("%s: replay err=%v called=%v", name, err, called)
	}
	// FAILED terminal with typed error; replay preserves it.
	fail := func(minirun.AttemptCtx) (string, string, error) {
		return "", "", fmt.Errorf("card declined")
	}
	var ferr *minirun.EffectFailedError
	if err := minirun.DoEffect(ctx, s, spec("e2"), fail); !errors.As(err, &ferr) {
		t.Fatalf("%s: failed outcome = %v", name, err)
	} else if !strings.Contains(ferr.Evidence, "card declined") {
		t.Fatalf("%s: evidence = %q", name, ferr.Evidence)
	}
	if err := minirun.DoEffect(ctx, s, spec("e2"), confirm); !errors.As(err, &ferr) {
		t.Fatalf("%s: failed replay = %v", name, err)
	}
	// UNKNOWN quarantines with typed error; replay preserves it.
	ambig := func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateUnknown, "timeout-after-send", nil
	}
	var uerr *minirun.EffectUnknownError
	if err := minirun.DoEffect(ctx, s, spec("e3"), ambig); !errors.As(err, &uerr) {
		t.Fatalf("%s: unknown outcome = %v", name, err)
	}
	if err := minirun.DoEffect(ctx, s, spec("e3"), confirm); !errors.As(err, &uerr) {
		t.Fatalf("%s: unknown replay re-executed: %v", name, err)
	}
	// Denied permission: error, and NO journal row exists.
	badPerm := authz.Permission{Subject: "stranger", Object: "campaign:7", Operation: "send"}
	badSpec := minirun.EffectSpec{Op: journal.Key{Tenant: "t", Namespace: ns, Key: "e4"}, Perm: badPerm, Actor: "op", Lease: time.Minute}
	ran := false
	if err := minirun.DoEffect(ctx, s, badSpec, func(minirun.AttemptCtx) (string, string, error) {
		ran = true
		return journal.StateConfirmed, "x", nil
	}); err == nil || ran {
		t.Fatalf("%s: denied effect ran=%v err=%v", name, ran, err)
	}
	if _, err := s.Journal.Lookup(ctx, badSpec.Op); !errors.Is(err, journal.ErrNoEffect) {
		t.Fatalf("%s: denied effect journaled: %v", name, err)
	}
	// M5 receipt/audit typing: the decided receipt carries actor +
	// canonical digest; same inputs digest identically across runs
	// (framing-injective: separator-bearing identities that naive
	// concatenation would alias digest distinctly).
	digOf := func(key string) string {
		recs, err := s.Receipts.List(ctx, "t", ns, key)
		if err != nil || len(recs) != 1 {
			t.Fatalf("%s: receipts for %s = %+v %v", name, key, recs, err)
		}
		return recs[0].Digest
	}
	d1 := digOf("e1")
	if len(d1) != 64 {
		t.Fatalf("%s: digest shape = %q", name, d1)
	}
	for _, c := range d1 {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			t.Fatalf("%s: digest not lowercase hex: %q", name, d1)
		}
	}
	recs1, _ := s.Receipts.List(ctx, "t", ns, "e1")
	if recs1[0].Actor != "op" {
		t.Fatalf("%s: receipt actor = %q", name, recs1[0].Actor)
	}
	// Same outcome, different evidence → different digest.
	evA := func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateConfirmed, "evidence-A", nil
	}
	if err := minirun.DoEffect(ctx, s, spec("e6"), evA); err != nil {
		t.Fatal(err)
	}
	if d := digOf("e6"); d == d1 {
		t.Fatalf("%s: evidence change invisible in digest", name)
	}
	// Framing ambiguity: (ns=n,key=a/b) vs (ns=n/a,key=b) digest
	// distinctly (naive concatenation aliases them).
	ambA := minirun.EffectSpec{Op: journal.Key{Tenant: "t", Namespace: "n", Key: "a/b"}, Perm: perm, Actor: "op", Lease: time.Minute}
	ambB := minirun.EffectSpec{Op: journal.Key{Tenant: "t", Namespace: "n/a", Key: "b"}, Perm: perm, Actor: "op", Lease: time.Minute}
	same := func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateConfirmed, "same", nil
	}
	if err := minirun.DoEffect(ctx, s, ambA, same); err != nil {
		t.Fatal(err)
	}
	if err := minirun.DoEffect(ctx, s, ambB, same); err != nil {
		t.Fatal(err)
	}
	ra, _ := s.Receipts.List(ctx, "t", "n", "a/b")
	rb, _ := s.Receipts.List(ctx, "t", "n/a", "b")
	if len(ra) != 1 || len(rb) != 1 || ra[0].Digest == rb[0].Digest {
		t.Fatalf("%s: framing alias: %+v vs %+v", name, ra, rb)
	}
	// Audit cross-link (memory leg reads its sink; PG rows flow
	// through the same emit path the K4 suite covers).
	if mem, ok := s.Audit.(*audit.Memory); ok {
		found := false
		for _, e := range mem.Events() {
			if e.Action != "effect.decided" || e.Details["op"] != "e1" {
				continue
			}
			found = true
			if e.Object != idempotency.ProviderKey("t", ns, "e1") {
				t.Fatalf("%s: audit object = %q", name, e.Object)
			}
			if e.CorrelationID != idempotency.Join("t", ns, "e1", "attempt-1") {
				t.Fatalf("%s: audit correlation = %q", name, e.CorrelationID)
			}
			if e.Provenance != "kernel/minirun" {
				t.Fatalf("%s: audit provenance = %q", name, e.Provenance)
			}
			if e.Digest != d1 {
				t.Fatalf("%s: audit digest %q != receipt digest %q", name, e.Digest, d1)
			}
		}
		if !found {
			t.Fatalf("%s: no effect.decided audit for e1", name)
		}
	}

	// M10 abandonment quarantine: a non-terminal attempt outcome
	// decides UNKNOWN with evidence naming the caller bug (never
	// wedges in ATTEMPTING), closes the attempt, and records the
	// receipt; the caller still gets the bug error, loudly.
	bogus := func(minirun.AttemptCtx) (string, string, error) {
		return "BOGUS", "nonsense", nil
	}
	if err := minirun.DoEffect(ctx, s, spec("e5"), bogus); err == nil ||
		!strings.Contains(err.Error(), "non-terminal") {
		t.Fatalf("%s: invalid outcome err = %v", name, err)
	}
	quar, err := s.Journal.Lookup(ctx, journal.Key{Tenant: "t", Namespace: ns, Key: "e5"})
	if err != nil || quar.State != journal.StateUnknown {
		t.Fatalf("%s: quarantined = %+v %v", name, quar, err)
	}
	atts, err := s.Journal.Attempts(ctx, journal.Key{Tenant: "t", Namespace: ns, Key: "e5"})
	if err != nil || len(atts) != 1 || atts[0].State != journal.StateUnknown {
		t.Fatalf("%s: quarantined attempts = %+v %v", name, atts, err)
	}
	if !strings.Contains(atts[0].CloseEvidence, "BOGUS") {
		t.Fatalf("%s: quarantine evidence = %q", name, atts[0].CloseEvidence)
	}
	recs, err := s.Receipts.List(ctx, "t", ns, "e5")
	if err != nil || len(recs) != 1 || recs[0].Outcome != journal.StateUnknown {
		t.Fatalf("%s: quarantine receipts = %+v %v", name, recs, err)
	}
	// Typed-nil Authz denies without panicking (L2: DoEffect's
	// `s.Authz == nil` cannot see a typed nil; authz.Check's
	// reflect guard denies it before Allows is called).
	var typedNil *authz.StaticPolicy
	s.Authz = typedNil
	if err := minirun.DoEffect(ctx, s, spec("e6"), confirm); err == nil ||
		!strings.Contains(err.Error(), "denied") {
		t.Fatalf("%s: typed-nil err = %v", name, err)
	}
}
