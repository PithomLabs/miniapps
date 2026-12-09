package kerneltest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

// waitLeaseExpired polls until the claim's lease lapses (safe
// direction: expiry is monotonic until adoption, so slow CI only
// waits longer — never flakes).
func waitLeaseExpired(t *testing.T, st idempotency.Store, k idempotency.Key) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		out, err := st.Lookup(context.Background(), k)
		if err != nil {
			t.Fatalf("lookup: %v", err)
		}
		if !out.LeaseUntil.After(time.Now()) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("lease on %+v never expired", k)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// CheckFencedLeases pins K6 fenced leases over any Store:
// generations, expiry-gated single-winner adoption, renewal
// matching, decided refusal, fence checks, TTL validation, and
// unknown-key behavior.
func CheckFencedLeases(t *testing.T, name string, newStore func() idempotency.Store) {
	t.Helper()
	ctx := context.Background()
	st := newStore()
	key := func(s string) idempotency.Key {
		return idempotency.Key{Tenant: "t-" + name, Namespace: "fence", Key: s}
	}
	// Claim issues generation 1 with a live lease.
	held, out, err := st.Claim(ctx, key("op-1"), time.Minute)
	if err != nil || !held || out.Generation != 1 {
		t.Fatalf("%s: claim = %v %+v %v", name, held, out, err)
	}
	if !out.LeaseUntil.After(out.ClaimedAt) || out.ClaimedAt.IsZero() {
		t.Fatalf("%s: lease = %+v", name, out)
	}
	// Second claim loses and reads the lease back.
	held2, out2, err := st.Claim(ctx, key("op-1"), time.Minute)
	if err != nil || held2 || out2.Generation != 1 {
		t.Fatalf("%s: re-claim = %v %+v %v", name, held2, out2, err)
	}
	// TTL must be positive everywhere.
	for op, fn := range map[string]func() error{
		"claim": func() error { _, _, err := st.Claim(ctx, key("ttl"), 0); return err },
		"adopt": func() error { _, err := st.Adopt(ctx, key("ttl"), -time.Second); return err },
		"renew": func() error { return st.Renew(ctx, key("ttl"), 1, 0) },
	} {
		if err := fn(); err == nil {
			t.Fatalf("%s: %s with non-positive ttl accepted", name, op)
		}
	}
	// Live lease refuses adoption.
	if _, err := st.Adopt(ctx, key("op-1"), time.Minute); !errors.Is(err, idempotency.ErrLeaseHeld) {
		t.Fatalf("%s: live adopt = %v", name, err)
	}
	// Expired lease adopts (single generation bump, new lease,
	// original claimed-at preserved).
	heldE, _, err := st.Claim(ctx, key("exp"), 100*time.Millisecond)
	if err != nil || !heldE {
		t.Fatalf("%s: exp claim: %v", name, err)
	}
	waitLeaseExpired(t, st, key("exp"))
	adopted, err := st.Adopt(ctx, key("exp"), time.Minute)
	if err != nil || adopted.Generation != 2 {
		t.Fatalf("%s: adopt = %+v %v", name, adopted, err)
	}
	if !adopted.LeaseUntil.After(time.Now()) {
		t.Fatalf("%s: adopted lease not re-armed: %+v", name, adopted)
	}
	// Old fence stands down; new fence holds.
	oldFence := idempotency.NewFence(st, key("exp"), 1)
	if err := oldFence.Check(ctx); !errors.Is(err, idempotency.ErrFenced) {
		t.Fatalf("%s: stale check = %v", name, err)
	}
	newFence := idempotency.NewFence(st, key("exp"), 2)
	if err := newFence.Check(ctx); err != nil {
		t.Fatalf("%s: fresh check = %v", name, err)
	}
	if err := idempotency.NewFence(st, key("ghost"), 1).Check(ctx); !errors.Is(err, idempotency.ErrNoClaim) {
		t.Fatalf("%s: ghost fence = %v", name, err)
	}
	// Decided claims refuse adoption (outcome reads back).
	heldD, _, err := st.Claim(ctx, key("dec"), time.Minute)
	if err != nil || !heldD {
		t.Fatal(err)
	}
	if err := st.Complete(ctx, key("dec"), []byte("done")); err != nil {
		t.Fatal(err)
	}
	decOut, err := st.Adopt(ctx, key("dec"), time.Minute)
	if !errors.Is(err, idempotency.ErrAlreadyDecided) || !decOut.Completed || string(decOut.Result) != "done" {
		t.Fatalf("%s: decided adopt = %+v %v", name, decOut, err)
	}
	// Renewal extends on generation match, fences otherwise.
	heldR, rout, err := st.Claim(ctx, key("ren"), 200*time.Millisecond)
	if err != nil || !heldR {
		t.Fatal(err)
	}
	beforeRenew := rout.LeaseUntil
	time.Sleep(50 * time.Millisecond)
	if err := st.Renew(ctx, key("ren"), 1, time.Minute); err != nil {
		t.Fatalf("%s: renew: %v", name, err)
	}
	after, _ := st.Lookup(ctx, key("ren"))
	if !after.LeaseUntil.After(beforeRenew) {
		t.Fatalf("%s: lease not extended", name)
	}
	if err := st.Renew(ctx, key("ren"), 999, time.Minute); !errors.Is(err, idempotency.ErrFenced) {
		t.Fatalf("%s: wrong-gen renew = %v", name, err)
	}
	if err := st.Renew(ctx, key("dec"), 1, time.Minute); !errors.Is(err, idempotency.ErrAlreadyDecided) {
		t.Fatalf("%s: decided renew = %v", name, err)
	}
	if err := st.Renew(ctx, key("ghost"), 1, time.Minute); !errors.Is(err, idempotency.ErrNoClaim) {
		t.Fatalf("%s: ghost renew = %v", name, err)
	}
	if _, err := st.Adopt(ctx, key("ghost"), time.Minute); !errors.Is(err, idempotency.ErrNoClaim) {
		t.Fatalf("%s: ghost adopt = %v", name, err)
	}
	// Concurrent adopters past expiry: exactly one winner, losers
	// see the re-armed lease (deterministic: expiry precedes the
	// race, re-arm follows the winner).
	rk := key("race-adopt")
	if _, _, err := st.Claim(ctx, rk, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	waitLeaseExpired(t, st, rk)
	var wg sync.WaitGroup
	wins := make([]bool, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.Adopt(ctx, rk, time.Minute)
			wins[i] = err == nil
			if err != nil && !errors.Is(err, idempotency.ErrLeaseHeld) {
				t.Errorf("%s: loser err = %v", name, err)
			}
		}(i)
	}
	wg.Wait()
	n := 0
	for _, w := range wins {
		if w {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%s: %d adopt winners, want 1", name, n)
	}
	final, _ := st.Lookup(ctx, rk)
	if final.Generation != 2 {
		t.Fatalf("%s: final generation = %d", name, final.Generation)
	}
}

// renewFailStore fails Renew on demand (renewal-failure drills). The
// zero value fails always; SetFail toggles recovery.
type renewFailStore struct {
	idempotency.Store
	fail atomic.Bool
}

func (w *renewFailStore) SetFail(fail bool) { w.fail.Store(fail) }

func (w *renewFailStore) Renew(ctx context.Context, k idempotency.Key, gen int64, ttl time.Duration) error {
	if w.fail.Load() {
		return fmt.Errorf("renew down (drill)")
	}
	return w.Store.Renew(ctx, k, gen, ttl)
}

// renewCountStore counts successful Renew calls (keep-alive
// engagement proof: a passing slow-tick must show renewals ran).
type renewCountStore struct {
	idempotency.Store
	count atomic.Int64
}

func (w *renewCountStore) Renew(ctx context.Context, k idempotency.Key, gen int64, ttl time.Duration) error {
	if err := w.Store.Renew(ctx, k, gen, ttl); err != nil {
		return err
	}
	w.count.Add(1)
	return nil
}

// wedgeTickClaimLifecycle wedges ClaimTickGated until ctx ends (a
// store whose claim never answers). Bundle seam, like
// adoptGateLifecycle.
type wedgeTickClaimLifecycle struct {
	minirun.AtomicLifecycle
}

func (w *wedgeTickClaimLifecycle) ClaimTickGated(ctx context.Context, k idempotency.Key, ctl minirun.TickControlKey, ttl time.Duration) (bool, idempotency.Outcome, error) {
	<-ctx.Done()
	return false, idempotency.Outcome{}, ctx.Err()
}

// wedgeTickAdoptLifecycle wedges AdoptTickGated until ctx ends.
type wedgeTickAdoptLifecycle struct {
	minirun.AtomicLifecycle
}

func (w *wedgeTickAdoptLifecycle) AdoptTickGated(ctx context.Context, k idempotency.Key, ctl minirun.TickControlKey, ttl time.Duration) (idempotency.Outcome, error) {
	<-ctx.Done()
	return idempotency.Outcome{}, ctx.Err()
}

// adoptGateLifecycle gates AdoptTickGated behind a channel
// (deterministic pause-before-Check choreography). entered closes on
// first entry. Adoption flows through the lifecycle bundle (gated
// claim/adopt with lifecycle+K6 moved together), so the interception
// lives at the bundle seam: wrapping the raw K6 store would bypass
// the bundle's lifecycle gate (and, on Memory, its shared mutex).
// Backend-agnostic (delegates to whatever bundle the suite wired).
type adoptGateLifecycle struct {
	minirun.AtomicLifecycle
	gate    chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (w *adoptGateLifecycle) AdoptTickGated(ctx context.Context, k idempotency.Key, ctl minirun.TickControlKey, ttl time.Duration) (idempotency.Outcome, error) {
	w.once.Do(func() { close(w.entered) })
	select {
	case <-ctx.Done():
		return idempotency.Outcome{}, ctx.Err()
	case <-w.gate:
	}
	return w.AtomicLifecycle.AdoptTickGated(ctx, k, ctl, ttl)
}

// failSink is an audit sink that always fails (audit-failure drills).
type failSink struct{ err error }

func (s failSink) Append(_ context.Context, _ audit.Event) error { return s.err }

// CheckTickRedrive pins crash recovery over any Stores: expired ticks
// adopt and run once; decided ticks replay; renewal failure stands
// down without recording; audit failure fails loudly and recovers;
// empty actors never claim; gated adopters read instead of
// re-firing.
func CheckTickRedrive(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "redrive-" + name

	// Crash-adopt: a claim with no runner behind it (crashed before
	// fn) is adopted past expiry by a duplicate, which runs once.
	t.Run("crash-adopt", func(t *testing.T) {
		s := newStores()
		k := idempotency.Key{Tenant: "t", Namespace: ns, Key: "crash-1"}
		if _, _, err := s.Idempotency.Claim(ctx, k, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		runs := 0
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "crash-1", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				runs++
				return []byte("recovered"), nil
			})
		if err != nil || dup || string(out) != "recovered" || runs != 1 {
			t.Fatalf("%s: adopted = %q dup=%v err=%v runs=%d", name, out, dup, err, runs)
		}
		got, err := s.Idempotency.Lookup(ctx, k)
		if err != nil || got.Generation != 2 || !got.Completed {
			t.Fatalf("%s: adopted claim = %+v %v", name, got, err)
		}
		// The adoption is audited (memory leg reads its sink; the
		// PG leg's audit rows are covered by the K4 suite).
		if mem, ok := s.Audit.(*audit.Memory); ok {
			found := false
			for _, e := range mem.Events() {
				if e.Action == "tick.adopted" {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s: no tick.adopted audit event", name)
			}
		}
	})

	// Wedged-tick-claim bound: a claim that never answers fails the
	// tick bounded (30s claimCtx), never hangs it (tick-side twin
	// of the batch acquireItem wedge).
	t.Run("wedged-tick-claim-bounded", func(t *testing.T) {
		s := newStores()
		wedged := &wedgeTickClaimLifecycle{AtomicLifecycle: s.Lifecycle}
		sw := &minirun.Stores{
			Idempotency: s.Idempotency, Journal: s.Journal, Receipts: s.Receipts,
			Audit: s.Audit, Cursors: s.Cursors, Authz: s.Authz, Atomic: s.Atomic,
			TickControls: s.TickControls, Lifecycle: wedged,
		}
		type result struct {
			err     error
			elapsed time.Duration
		}
		done := make(chan result, 1)
		go func() {
			start := time.Now()
			_, _, err := minirun.Tick(ctx, sw, "t", ns, "wedge-claim-1", "op",
				minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
				func(minirun.HandlerCtx) ([]byte, error) { return []byte("v"), nil })
			done <- result{err, time.Since(start)}
		}()
		select {
		case r := <-done:
			if r.err == nil {
				t.Fatalf("%s: wedged claim returned success", name)
			}
			if !errors.Is(r.err, context.DeadlineExceeded) {
				t.Fatalf("%s: wedged claim err = %v, want DeadlineExceeded", name, r.err)
			}
			if r.elapsed < 5*time.Second {
				t.Fatalf("%s: instant fail %s (bound not engaged?)", name, r.elapsed)
			}
		case <-time.After(100 * time.Second):
			t.Fatalf("%s: tick hung past 100s on a wedged claim", name)
		}
	})

	// Wedged-tick-await bound: an adopt that never answers fails a
	// duplicate bounded (Await+30s), never hangs it.
	t.Run("wedged-tick-await-bounded", func(t *testing.T) {
		s := newStores()
		k := idempotency.Key{Tenant: "t", Namespace: ns, Key: "wedge-await-1"}
		ctl := minirun.TickControlKey{Tenant: "t", Namespace: ns, Tick: "wedge-await-1"}
		if _, _, err := s.Lifecycle.ClaimTickGated(ctx, k, ctl, time.Minute); err != nil {
			t.Fatal(err)
		}
		wedged := &wedgeTickAdoptLifecycle{AtomicLifecycle: s.Lifecycle}
		sw := &minirun.Stores{
			Idempotency: s.Idempotency, Journal: s.Journal, Receipts: s.Receipts,
			Audit: s.Audit, Cursors: s.Cursors, Authz: s.Authz, Atomic: s.Atomic,
			TickControls: s.TickControls, Lifecycle: wedged,
		}
		type result struct {
			err     error
			elapsed time.Duration
		}
		done := make(chan result, 1)
		go func() {
			start := time.Now()
			_, _, err := minirun.Tick(ctx, sw, "t", ns, "wedge-await-1", "op",
				minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
				func(minirun.HandlerCtx) ([]byte, error) { return []byte("v"), nil })
			done <- result{err, time.Since(start)}
		}()
		select {
		case r := <-done:
			if r.err == nil {
				t.Fatalf("%s: wedged await returned success", name)
			}
			if !errors.Is(r.err, context.DeadlineExceeded) {
				t.Fatalf("%s: wedged await err = %v, want DeadlineExceeded", name, r.err)
			}
			if r.elapsed < 5*time.Second {
				t.Fatalf("%s: instant fail %s (bound not engaged?)", name, r.elapsed)
			}
		case <-time.After(100 * time.Second):
			t.Fatalf("%s: tick hung past 100s on a wedged adopt", name)
		}
	})

	// Decided-replay: duplicates of a finished tick never re-run
	// (the Adopt inside meets ErrAlreadyDecided and reads).
	t.Run("decided-replay", func(t *testing.T) {
		s := newStores()
		runs := 0
		_, _, err := minirun.Tick(ctx, s, "t", ns, "done-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				runs++
				return []byte("v"), nil
			})
		if err != nil {
			t.Fatal(err)
		}
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "done-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				runs++
				return []byte("again"), nil
			})
		if err != nil || !dup || string(out) != "v" || runs != 1 {
			t.Fatalf("%s: replay = %q dup=%v err=%v runs=%d", name, out, dup, err, runs)
		}
	})

	// Renewal-keeps-alive: a slow fn under a lease shorter than the
	// handler still finishes gen-1 (renewal outruns expiry; nobody
	// steals). The lease must satisfy ttl/3 >> renewal RTT:
	// startRenewal caps each renewal RPC at ttl/3, so the old 150ms
	// lease (50ms RPC budget) self-fenced on any substrate slower
	// than ~50ms. 15s leases a 5s budget (10-50x healthy-Neon RTT);
	// production uses minute-scale leases (same rule).
	t.Run("renewal-keeps-alive", func(t *testing.T) {
		s := newStores()
		counted := &renewCountStore{Store: s.Idempotency}
		s.Idempotency = counted
		const keepLease = 15 * time.Second
		_, _, err := minirun.Tick(ctx, s, "t", ns, "slow-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: keepLease, MaxDuration: time.Minute},
			func(h minirun.HandlerCtx) ([]byte, error) {
				select {
				case <-h.Done():
					return nil, h.Err()
				case <-time.After(keepLease + 2*time.Second):
					return []byte("slow-v"), nil
				}
			})
		if err != nil {
			t.Fatalf("%s: slow tick: %v", name, err)
		}
		got, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "slow-1"})
		if err != nil || got.Generation != 1 || !got.Completed {
			t.Fatalf("%s: slow claim = %+v %v", name, got, err)
		}
		if n := counted.count.Load(); n < 1 {
			t.Fatalf("%s: renewals engaged = %d, want >= 1 (keep-alive unproven)", name, n)
		}
	})

	// Renewal-failure stand-down: a winner whose renewal dies makes
	// ZERO provider calls past the failure and records nothing; a
	// follow-up duplicate adopts and completes (exactly one
	// provider call overall).
	t.Run("renewal-stand-down", func(t *testing.T) {
		s := newStores()
		wrapped := &renewFailStore{Store: s.Idempotency}
		wrapped.SetFail(true)
		s.Idempotency = wrapped
		var calls atomic.Int32
		slowFn := func(h minirun.HandlerCtx) ([]byte, error) {
			select {
			case <-h.Done():
				return nil, h.Err() // canceled: no provider call
			case <-time.After(30 * time.Second):
				calls.Add(1)
				return []byte("v"), nil
			}
		}
		_, _, err := minirun.Tick(ctx, s, "t", ns, "stand-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: 300 * time.Millisecond, MaxDuration: time.Minute}, slowFn)
		if !errors.Is(err, idempotency.ErrFenced) {
			t.Fatalf("%s: fenced winner err = %v", name, err)
		}
		if calls.Load() != 0 {
			t.Fatalf("%s: fenced winner made %d provider calls", name, calls.Load())
		}
		k := idempotency.Key{Tenant: "t", Namespace: ns, Key: "stand-1"}
		got, err := s.Idempotency.Lookup(ctx, k)
		if err != nil || got.Completed || got.Failed {
			t.Fatalf("%s: fenced claim recorded: %+v %v", name, got, err)
		}
		wrapped.SetFail(false) // recovery: renewals work again
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "stand-1", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				calls.Add(1)
				return []byte("recovered"), nil
			})
		if err != nil || dup || string(out) != "recovered" {
			t.Fatalf("%s: recovery = %q dup=%v err=%v", name, out, dup, err)
		}
		if calls.Load() != 1 {
			t.Fatalf("%s: total provider calls = %d, want 1", name, calls.Load())
		}
	})

	// Audit-failure: a dead sink fails the tick loudly (nothing
	// runs); restoring the sink lets a duplicate adopt and finish.
	t.Run("audit-failure", func(t *testing.T) {
		s := newStores()
		realSink := s.Audit
		s.Audit = failSink{err: fmt.Errorf("sink down (drill)")}
		ran := false
		_, _, err := minirun.Tick(ctx, s, "t", ns, "audit-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: 100 * time.Millisecond, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				ran = true
				return []byte("v"), nil
			})
		if err == nil || ran {
			t.Fatalf("%s: dead-sink tick ran=%v err=%v", name, ran, err)
		}
		s.Audit = realSink
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "audit-1", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("recovered"), nil })
		if err != nil || dup || string(out) != "recovered" {
			t.Fatalf("%s: audit recovery = %q dup=%v err=%v", name, out, dup, err)
		}
	})

	// Empty actor never claims (pre-claim validation).
	t.Run("empty-actor", func(t *testing.T) {
		s := newStores()
		_, _, err := minirun.Tick(ctx, s, "t", ns, "actor-1", "",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("v"), nil })
		if err == nil {
			t.Fatalf("%s: empty actor claimed", name)
		}
		if _, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "actor-1"}); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: empty actor left a claim: %v", name, err)
		}
	})

	// Pause-before-Check: a duplicate gated ahead of its Adopt reads
	// the winner's outcome instead of re-firing (one effect).
	t.Run("pause-before-check", func(t *testing.T) {
		s := newStores()
		release := make(chan struct{})
		var once sync.Once
		winnerDone := make(chan struct{})
		go func() {
			_, _, _ = minirun.Tick(ctx, s, "t", ns, "gated-1", "op",
				minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
				func(minirun.HandlerCtx) ([]byte, error) {
					<-release
					return []byte("winner-v"), nil
				})
			close(winnerDone)
		}()
		// Wait for the winner's claim (poll: deterministic outcome,
		// timing-tolerant).
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "gated-1"}); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("winner never claimed")
			}
			time.Sleep(10 * time.Millisecond)
		}
		gated := &adoptGateLifecycle{AtomicLifecycle: s.Lifecycle, gate: make(chan struct{}), entered: make(chan struct{})}
		sg := &minirun.Stores{
			Idempotency: s.Idempotency, Journal: s.Journal, Receipts: s.Receipts,
			Audit: s.Audit, Cursors: s.Cursors, Authz: s.Authz, Atomic: s.Atomic,
			TickControls: s.TickControls, Lifecycle: gated,
		}
		dupDone := make(chan struct{})
		var dupOut []byte
		var dupDup bool
		var dupErr error
		dupRuns := 0
		go func() {
			defer close(dupDone)
			dupOut, dupDup, dupErr = minirun.Tick(ctx, sg, "t", ns, "gated-1", "op",
				minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
				func(minirun.HandlerCtx) ([]byte, error) {
					dupRuns++
					return []byte("dup-v"), nil
				})
		}()
		<-gated.entered                    // duplicate is parked pre-Adopt
		once.Do(func() { close(release) }) // winner runs to completion
		<-winnerDone
		close(gated.gate) // duplicate resumes: already decided, reads
		<-dupDone
		if dupErr != nil || !dupDup || string(dupOut) != "winner-v" || dupRuns != 0 {
			t.Fatalf("%s: gated dup = %q dup=%v err=%v runs=%d", name, dupOut, dupDup, dupErr, dupRuns)
		}
	})
}

// mockProvider is a scripted provider: key-honoring mode charges once
// per idempotency key (same-key replays dedupe); keyless mode charges
// every call. Attempts reach it ONLY through the instrumented client
// (the Idempotency-Key header is what the mock reads).
type mockProvider struct {
	mu        sync.Mutex
	charges   map[string]int
	calls     int
	honorKeys bool
	srv       *httptest.Server
	// onCharge fires (nil-safe) synchronously after each RECORDED
	// charge — never on duplicate-suppressed replays. Barrier hook
	// for deterministic fault injection (BUG-B): the test arms its
	// fault here, so fence-loss strictly follows the charge. Must
	// be non-blocking (runs on the HTTP handler path, post-unlock).
	// Set only via SetOnCharge (mutex-guarded — the server starts
	// before any test could assign the field directly).
	onCharge func()
}

// SetOnCharge installs the charge barrier hook (mutex-guarded: the
// HTTP server reads it under lock on the request path).
func (m *mockProvider) SetOnCharge(hook func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onCharge = hook
}

func newMockProvider(honorKeys bool) *mockProvider {
	m := &mockProvider{charges: map[string]int{}, honorKeys: honorKeys}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.calls++
		key := r.Header.Get("Idempotency-Key")
		if m.honorKeys && m.charges[key] > 0 {
			m.mu.Unlock()
			_, _ = w.Write([]byte("duplicate-suppressed"))
			return
		}
		m.charges[key]++
		hook := m.onCharge
		m.mu.Unlock()
		if hook != nil {
			hook()
		}
		_, _ = w.Write([]byte("charged"))
	}))
	return m
}

func (m *mockProvider) Close() { m.srv.Close() }

func (m *mockProvider) totalCharges() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, c := range m.charges {
		n += c
	}
	return n
}

func (m *mockProvider) totalCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// CheckDoEffectFences pins fenced effects over any Stores: joined
// provider keys with cross-tenant isolation, fence-loss stand-down
// without deciding, single-charge recovery at key-honoring
// providers, UNKNOWN quarantine with zero re-calls at keyless ones,
// and pre-claim validation that journals nothing.
func CheckDoEffectFences(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "fxfence-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	specFor := func(tenant, op string) minirun.EffectSpec {
		return minirun.EffectSpec{
			Op:   minirun.Key{Tenant: tenant, Namespace: ns, Key: op},
			Perm: perm, Actor: "op", Lease: 300 * time.Millisecond,
		}
	}

	// Joined keys: full identity, escaped, tenant-isolated.
	t.Run("joined-keys", func(t *testing.T) {
		s := newStores()
		var keyA, keyB string
		capA := func(a minirun.AttemptCtx) (string, string, error) {
			keyA = a.IdempotencyKey()
			return journal.StateConfirmed, "ok", nil
		}
		capB := func(a minirun.AttemptCtx) (string, string, error) {
			keyB = a.IdempotencyKey()
			return journal.StateConfirmed, "ok", nil
		}
		if err := minirun.DoEffect(ctx, s, specFor("tenant-a", "opx"), capA); err != nil {
			t.Fatal(err)
		}
		if err := minirun.DoEffect(ctx, s, specFor("tenant-b", "opx"), capB); err != nil {
			t.Fatal(err)
		}
		if keyA != idempotency.Join("tenant-a", ns, "opx") || keyB != idempotency.Join("tenant-b", ns, "opx") {
			t.Fatalf("%s: keys = %q %q", name, keyA, keyB)
		}
		if keyA == keyB {
			t.Fatalf("%s: cross-tenant key collision", name)
		}
	})

	// Key-honoring recovery: a fenced winner stands down without
	// deciding; the adopter re-fires under the same key; the
	// provider charges exactly once. Barrier-choreographed: the
	// fence engages only after the first charge is observed, so no
	// wall-clock race decides whether the winner fired. The 15s
	// lease keeps renewals (ttl/3 = 5s RPC budget) alive across
	// slow-substrate setup (the old 300ms lease expired during
	// Neon setup, fencing before the first fire).
	t.Run("key-honoring-single-charge", func(t *testing.T) {
		s := newStores()
		wrapped := &renewFailStore{Store: s.Idempotency}
		wrapped.SetFail(false) // healthy until the first charge lands (barrier below)
		s.Idempotency = wrapped
		prov := newMockProvider(true)
		defer prov.Close()
		spec := minirun.EffectSpec{
			Op:   minirun.Key{Tenant: "t", Namespace: ns, Key: "chg-1"},
			Perm: perm, Actor: "op", Lease: 15 * time.Second,
		}
		entered := make(chan struct{})
		var once sync.Once
		winnerDone := make(chan struct{})
		var winnerErr error
		go func() {
			defer close(winnerDone)
			winnerErr = minirun.DoEffect(ctx, s, spec, func(a minirun.AttemptCtx) (string, string, error) {
				once.Do(func() { close(entered) })
				if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err != nil {
					return "", "", err
				}
				select {
				case <-a.Done():
					return "", "", a.Err() // canceled: outcome discarded below
				case <-time.After(30 * time.Second):
					return "", "", fmt.Errorf("test stall")
				}
			})
		}()
		<-entered
		// Barrier: engage the fence only after the first charge is
		// observed — the winner provably fired before fence-loss.
		chargeDeadline := time.Now().Add(60 * time.Second)
		for prov.totalCharges() == 0 {
			if time.Now().After(chargeDeadline) {
				t.Fatalf("%s: first charge never landed", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
		wrapped.SetFail(true) // NOW the renewal dies → cancel → fenced, no Decide
		<-winnerDone
		if !errors.Is(winnerErr, idempotency.ErrFenced) {
			t.Fatalf("%s: winner err = %v", name, winnerErr)
		}
		eff, err := s.Journal.Lookup(ctx, spec.Op)
		if err != nil || eff.State != journal.StateAttempting {
			t.Fatalf("%s: winner left %+v %v", name, eff, err)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: winner charges = %d", name, n)
		}
		kkey := idempotency.Key{Tenant: "t", Namespace: ns, Key: "chg-1"}
		waitLeaseExpired(t, s.Idempotency, kkey)
		wrapped.SetFail(false) // recovery: renewals work again
		dupErr := minirun.DoEffect(ctx, s, spec, func(a minirun.AttemptCtx) (string, string, error) {
			if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/charge"}); err != nil {
				return "", "", err
			}
			return journal.StateConfirmed, "provider:ok", nil
		})
		if dupErr != nil {
			t.Fatalf("%s: adopter err = %v", name, dupErr)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: total charges = %d, want 1 (single charge)", name, n)
		}
		if n := prov.totalCalls(); n != 2 {
			t.Fatalf("%s: total calls = %d, want 2 (both executions attempted)", name, n)
		}
		eff2, err := s.Journal.Lookup(ctx, spec.Op)
		if err != nil || eff2.State != journal.StateConfirmed {
			t.Fatalf("%s: final = %+v %v", name, eff2, err)
		}
		kout, err := s.Idempotency.Lookup(ctx, kkey)
		if err != nil || kout.Generation != 2 {
			t.Fatalf("%s: final claim = %+v %v", name, kout, err)
		}
	})

	// Keyless quarantine: the adopter's keyless-aware adapter sees
	// the open prior attempt and returns UNKNOWN WITHOUT firing —
	// zero re-calls, quarantine preserved for the owner path.
	// Barrier-choreographed like key-honoring above (fence only
	// after the observed first charge; 15s lease for slow setup).
	t.Run("keyless-unknown-zero-refire", func(t *testing.T) {
		s := newStores()
		wrapped := &renewFailStore{Store: s.Idempotency}
		wrapped.SetFail(false) // healthy until the first charge lands (barrier below)
		s.Idempotency = wrapped
		prov := newMockProvider(false)
		defer prov.Close()
		spec := minirun.EffectSpec{
			Op:   minirun.Key{Tenant: "t", Namespace: ns, Key: "amb-1"},
			Perm: perm, Actor: "op", Lease: 15 * time.Second,
		}
		entered := make(chan struct{})
		var once sync.Once
		winnerDone := make(chan struct{})
		go func() {
			defer close(winnerDone)
			_ = minirun.DoEffect(ctx, s, spec, func(a minirun.AttemptCtx) (string, string, error) {
				once.Do(func() { close(entered) })
				if _, err := a.HTTP().Do(a, minirun.HTTPRequest{Method: minirun.MethodPost, URL: prov.srv.URL + "/send"}); err != nil {
					return "", "", err
				}
				<-a.Done()
				return "", "", a.Err()
			})
		}()
		<-entered
		// Barrier: engage the fence only after the first charge is
		// observed — the winner provably fired before fence-loss.
		chargeDeadline := time.Now().Add(60 * time.Second)
		for prov.totalCharges() == 0 {
			if time.Now().After(chargeDeadline) {
				t.Fatalf("%s: first charge never landed", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
		wrapped.SetFail(true) // NOW the renewal dies → cancel → fenced, no Decide
		<-winnerDone
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: winner charges = %d", name, n)
		}
		kkey := idempotency.Key{Tenant: "t", Namespace: ns, Key: "amb-1"}
		waitLeaseExpired(t, s.Idempotency, kkey)
		wrapped.SetFail(false)
		var uerr *minirun.EffectUnknownError
		dupErr := minirun.DoEffect(ctx, s, spec, func(a minirun.AttemptCtx) (string, string, error) {
			// Keyless-aware adapter: a prior open attempt exists,
			// the provider cannot dedupe — do NOT fire.
			atts, err := s.Journal.Attempts(ctx, spec.Op)
			if err != nil || len(atts) == 0 {
				return "", "", fmt.Errorf("keyless adapter: no prior attempt visible")
			}
			_ = a
			return journal.StateUnknown, "possible prior fire at keyless provider — reconciling", nil
		})
		if !errors.As(dupErr, &uerr) {
			t.Fatalf("%s: adopter err = %v, want EffectUnknownError", name, dupErr)
		}
		if n := prov.totalCharges(); n != 1 {
			t.Fatalf("%s: total charges = %d, want 1 (zero re-fire)", name, n)
		}
		eff, err := s.Journal.Lookup(ctx, spec.Op)
		if err != nil || eff.State != journal.StateUnknown {
			t.Fatalf("%s: final = %+v %v", name, eff, err)
		}
	})

	// Pre-claim validation journals nothing (K5 or K6).
	t.Run("pre-claim-validation", func(t *testing.T) {
		s := newStores()
		noop := func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateConfirmed, "x", nil
		}
		badActor := specFor("t", "pre-1")
		badActor.Actor = ""
		if err := minirun.DoEffect(ctx, s, badActor, noop); err == nil {
			t.Fatalf("%s: empty actor accepted", name)
		}
		badKey := specFor("t", "pre-1")
		badKey.Op.Key = ""
		if err := minirun.DoEffect(ctx, s, badKey, noop); err == nil {
			t.Fatalf("%s: empty key accepted", name)
		}
		badLease := specFor("t", "pre-1")
		badLease.Lease = 0
		if err := minirun.DoEffect(ctx, s, badLease, noop); err == nil {
			t.Fatalf("%s: empty lease accepted", name)
		}
		if _, err := s.Journal.Lookup(ctx, badActor.Op); !errors.Is(err, journal.ErrNoEffect) {
			t.Fatalf("%s: rejected effect journaled: %v", name, err)
		}
		kk := idempotency.Key{Tenant: "t", Namespace: ns, Key: "pre-1"}
		if _, err := s.Idempotency.Lookup(ctx, kk); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: rejected effect claimed: %v", name, err)
		}
	})

	// Ancestor-cancel stand-down (single-charge flake root cause):
	// the attempt fails while the CALLER's ctx is canceled (ancestor
	// fence lost — e.g. item renewal failed) with our own renewal
	// healthy and our generation matching (renewal failure is not
	// adoption). DoEffect must stand down (ErrFenced, journal left
	// ATTEMPTING) — never journal the fence-caused error as an op
	// outcome (FAILED would poison the op: redrive reports
	// "previously failed" instead of adopting). Deterministic:
	// channel choreography, no timing luck (even a scheduled
	// renewal tick succeeds — no adopter exists — so Lost stays
	// false on both orders).
	t.Run("ancestor-cancel-stands-down", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true}
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "anc-1"}
		spec := minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: 300 * time.Millisecond}
		parent, cancel := context.WithCancel(ctx)
		entered := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		go func() {
			done <- minirun.DoEffect(parent, s, spec, func(a minirun.AttemptCtx) (string, string, error) {
				once.Do(func() { close(entered) })
				<-a.Done() // parent cancel cascades (attempt ctx is a child)
				return "", "", errors.New("fence-caused boom")
			})
		}()
		<-entered
		cancel() // ancestor fence lost; own renewal still healthy
		if err := <-done; !errors.Is(err, idempotency.ErrFenced) {
			t.Fatalf("%s: err=%v, want ErrFenced stand-down", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, op)
		if err != nil || eff.State != journal.StateAttempting {
			t.Fatalf("%s: journal=%+v err=%v, want ATTEMPTING (undecided)", name, eff, err)
		}
		// Recoverability: past K6 expiry the op adopts and decides
		// (the poison this test pins would report "previously
		// failed" here instead).
		waitLeaseExpired(t, s.Idempotency, idempotency.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key})
		if err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateConfirmed, "recovered", nil
		}); err != nil {
			t.Fatalf("%s: redrive: %v", name, err)
		}
		eff, err = s.Journal.Lookup(ctx, op)
		if err != nil || eff.State != journal.StateConfirmed {
			t.Fatalf("%s: journal=%+v err=%v, want CONFIRMED", name, eff, err)
		}
	})
}
