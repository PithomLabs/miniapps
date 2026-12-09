package kerneltest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// CheckCursor pins versioned cursors over any CursorStore: validated
// keys/cursors, conditional saves (stale loses), terminal
// immutability, digest round-trip, and malformed refusal.
func CheckCursor(t *testing.T, name string, newStore func() minirun.CursorStore) {
	t.Helper()
	ctx := context.Background()
	st := newStore()
	k := minirun.CursorKey{Tenant: "t-" + name, Namespace: "ns", Batch: "b1"}
	if _, err := st.Load(ctx, k); !errors.Is(err, minirun.ErrNoCursor) {
		t.Fatalf("%s: ghost load = %v", name, err)
	}
	// Malformed keys/cursors refuse on both paths.
	for _, bad := range []minirun.CursorKey{{}, {Tenant: "t"}, {Tenant: "t", Namespace: "n", Batch: "b\x00"}} {
		if _, err := st.Load(ctx, bad); err == nil {
			t.Fatalf("%s: bad key loaded: %+v", name, bad)
		}
		if err := st.Save(ctx, bad, minirun.Cursor{Status: minirun.CursorRunning}); err == nil {
			t.Fatalf("%s: bad key saved: %+v", name, bad)
		}
	}
	for _, bad := range []minirun.Cursor{
		{Status: "bogus"}, {Status: minirun.CursorRunning, Offset: -1},
		{Status: minirun.CursorRunning, Version: -1},
	} {
		if err := st.Save(ctx, k, bad); err == nil {
			t.Fatalf("%s: bad cursor saved: %+v", name, bad)
		}
	}
	// Fresh save lands at version 1 with the digest intact.
	first := minirun.Cursor{Offset: 0, Status: minirun.CursorRunning,
		Report: []byte(`{"total":2}`), Version: 0, ItemsDigest: "abc"}
	if err := st.Save(ctx, k, first); err != nil {
		t.Fatalf("%s: save: %v", name, err)
	}
	got, err := st.Load(ctx, k)
	if err != nil || got.Version != 1 || got.ItemsDigest != "abc" || got.Offset != 0 {
		t.Fatalf("%s: load = %+v %v", name, got, err)
	}
	// Nonzero expectation on a missing row is stale (strict — never
	// a silent version fork).
	ghost := minirun.CursorKey{Tenant: "t-" + name, Namespace: "ns", Batch: "ghost"}
	if err := st.Save(ctx, ghost, minirun.Cursor{Status: minirun.CursorRunning, Version: 7}); !errors.Is(err, minirun.ErrStaleCursor) {
		t.Fatalf("%s: ghost-versioned save = %v", name, err)
	}
	// Matching version advances; stale loses.
	got.Offset = 1
	if err := st.Save(ctx, k, got); err != nil {
		t.Fatalf("%s: advance: %v", name, err)
	}
	stale := got
	stale.Offset = 2
	stale.Version = 1
	if err := st.Save(ctx, k, stale); !errors.Is(err, minirun.ErrStaleCursor) {
		t.Fatalf("%s: stale save = %v", name, err)
	}
	// Completed is immutable (replay, never rewrite).
	done, _ := st.Load(ctx, k)
	done.Status = minirun.CursorCompleted
	if err := st.Save(ctx, k, done); err != nil {
		t.Fatalf("%s: complete: %v", name, err)
	}
	done.Offset = 0
	if err := st.Save(ctx, k, done); !errors.Is(err, minirun.ErrTerminalCursor) {
		t.Fatalf("%s: terminal overwrite = %v", name, err)
	}
	// M3 alias pins: the store never aliases Report bytes across
	// the boundary, either direction. Compared semantically (pg
	// jsonb normalizes whitespace — byte shape is not the pin).
	ak := minirun.CursorKey{Tenant: "t-" + name, Namespace: "ns", Batch: "alias"}
	rep := []byte(`{"total":1}`)
	if err := st.Save(ctx, ak, minirun.Cursor{Status: minirun.CursorRunning, Report: rep}); err != nil {
		t.Fatalf("%s: alias save: %v", name, err)
	}
	rep[0] = 'X' // caller mutates its own slice after Save
	loaded, err := st.Load(ctx, ak)
	if err != nil {
		t.Fatalf("%s: load: %v", name, err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(loaded.Report, &decoded); err != nil || decoded["total"] != 1.0 {
		t.Fatalf("%s: Save aliases caller bytes: %q %v", name, loaded.Report, err)
	}
	loaded.Report[0] = 'Y' // caller mutates the returned slice
	loaded2, err := st.Load(ctx, ak)
	if err != nil {
		t.Fatalf("%s: load2: %v", name, err)
	}
	decoded = nil
	if err := json.Unmarshal(loaded2.Report, &decoded); err != nil || decoded["total"] != 1.0 {
		t.Fatalf("%s: Load aliases store bytes: %q %v", name, loaded2.Report, err)
	}
}

// wedgeClaimLifecycle blocks ClaimItemGated until ctx ends (a store
// whose claim never answers). Bundle seam, like adoptGateLifecycle:
// wrapping raw K6 would bypass the lifecycle gate.
type wedgeClaimLifecycle struct {
	minirun.AtomicLifecycle
}

func (w *wedgeClaimLifecycle) ClaimItemGated(ctx context.Context, ck minirun.CursorKey, item idempotency.Key, ttl time.Duration) (bool, idempotency.Outcome, error) {
	select {
	case <-ctx.Done():
		return false, idempotency.Outcome{}, ctx.Err()
	}
}

// CheckBatchRedrive pins H6/H7/M1/M7 over any Stores: concurrent
// drivers execute each item exactly once; crashed items adopt past
// expiry; keyless items surface UNKNOWN with zero re-calls;
// list-shape changes refuse; tampered digests refuse; incoherent
// terminals refuse; interleaved drivers converge monotonically.
// Stores must grant owner/campaign:7/send (the keyless handler
// routes through DoEffect — the layering rule under test).
func CheckBatchRedrive(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "redrive-" + name
	items := func(n int) []minirun.Item {
		var out []minirun.Item
		for i := 0; i < n; i++ {
			out = append(out, minirun.Item{ID: fmt.Sprintf("i-%d", i)})
		}
		return out
	}
	pol := minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}

	// Concurrent drivers: N racers, AT MOST one full success per
	// wave (the cursor is a single chain — two winners would be a
	// fork), losers conflict and redrive. One wave MAY elect zero
	// full winners: the leaders can mutually conflict (A completes
	// an item and saves while X skips the decided item, steals the
	// next claim, then loses the version race; A loses the claim
	// race) with every other driver already out — progress, not
	// single-wave victory, is the protocol guarantee. Redrive then
	// converges: holders always decide before returning, so every
	// item ends decided-or-unclaimed and a lone redriver finishes.
	// Across all waves each item runs exactly once.
	t.Run("concurrent-drivers", func(t *testing.T) {
		s := newStores()
		var mu sync.Mutex
		runs := map[string]int{}
		h := func(_ minirun.HandlerCtx, it minirun.Item) error {
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			runs[it.ID]++
			mu.Unlock()
			return nil
		}
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, _, errs[i] = minirun.RunBatch(ctx, s, "t", ns, "race", items(4), pol, "op", h)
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
			t.Fatalf("%s: %d full winners, want at most 1 (cursor fork %v)", name, wins, errs)
		}
		// Converge: redrive until the completed replay (at most a
		// completion plus its replay — deterministic, never a spin).
		replayed := false
		for round := 0; round < 3 && !replayed; round++ {
			rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "race", items(4), pol, "op", h)
			if err != nil {
				var dc *minirun.DriverConflictError
				if !errors.As(err, &dc) {
					t.Fatalf("%s: redrive round %d err = %v", name, round, err)
				}
				continue
			}
			if rep.Completed != 4 || rep.Total != 4 {
				t.Fatalf("%s: redrive round %d = %+v", name, round, rep)
			}
			replayed = dup
		}
		if !replayed {
			t.Fatalf("%s: no completed replay after redrive", name)
		}
		mu.Lock()
		defer mu.Unlock()
		for id, n := range runs {
			if n != 1 {
				t.Fatalf("%s: item %s ran %d times", name, id, n)
			}
		}
		if len(runs) != 4 {
			t.Fatalf("%s: %d items ran, want 4", name, len(runs))
		}
	})

	// Wedged-claim bound: a claim that never answers fails the
	// run bounded (30s claimCtx), never hangs it (v1
	// concurrent-drivers wedge: acquireItem on unbounded ctx).
	t.Run("wedged-claim-bounded", func(t *testing.T) {
		s := newStores()
		wedged := &wedgeClaimLifecycle{AtomicLifecycle: s.Lifecycle}
		sw := &minirun.Stores{
			Idempotency: s.Idempotency, Journal: s.Journal, Receipts: s.Receipts,
			Audit: s.Audit, Cursors: s.Cursors, Authz: s.Authz, Atomic: s.Atomic,
			TickControls: s.TickControls, Lifecycle: wedged,
		}
		wpol := pol
		wpol.MaxDuration = 2 * time.Second
		type result struct {
			err     error
			elapsed time.Duration
		}
		done := make(chan result, 1)
		go func() {
			start := time.Now()
			_, _, err := minirun.RunBatch(ctx, sw, "t", ns, "wedge", items(1), wpol, "op",
				func(minirun.HandlerCtx, minirun.Item) error { return nil })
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
			if r.elapsed < 2*time.Second {
				t.Fatalf("%s: instant fail %s (bound not engaged?)", name, r.elapsed)
			}
		case <-time.After(100 * time.Second):
			t.Fatalf("%s: run hung past 100s on a wedged claim", name)
		}
	})

	// Crashed-item adopt: a claimed-undecided key past expiry is
	// adopted (gen 2) and completes exactly once.
	t.Run("crash-adopt", func(t *testing.T) {
		s := newStores()
		ck := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("crash", "i-1")}
		if _, _, err := s.Idempotency.Claim(ctx, ck, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, ck)
		runs := 0
		rep, replayed, err := minirun.RunBatch(ctx, s, "t", ns, "crash",
			[]minirun.Item{{ID: "i-0"}, {ID: "i-1"}}, pol, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				runs++
				return nil
			})
		if err != nil || replayed || rep.Completed != 2 || runs != 2 {
			t.Fatalf("%s: recovered = %+v replayed=%v err=%v runs=%d", name, rep, replayed, err, runs)
		}
		got, err := s.Idempotency.Lookup(ctx, ck)
		if err != nil || got.Generation != 2 || !got.Completed {
			t.Fatalf("%s: adopted claim = %+v %v", name, got, err)
		}
	})

	// Keyless redrive: a crashed keyless effect surfaces UNKNOWN
	// with zero provider re-calls (DoEffect governs re-fire, the
	// batch only drives mechanics).
	t.Run("keyless-redrive", func(t *testing.T) {
		s := newStores()
		opNS, opKey := ns+"-fx", "pay-1"
		kk := idempotency.Key{Tenant: "t", Namespace: opNS, Key: opKey}
		if _, _, err := s.Idempotency.Claim(ctx, kk, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		jk := journal.Key{Tenant: "t", Namespace: opNS, Key: opKey}
		if _, err := s.Journal.Open(ctx, jk); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, jk); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, kk)
		var calls atomic.Int32
		fire := func() { calls.Add(1) } // provider would charge here
		perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "keyless",
			[]minirun.Item{{ID: "i-0"}}, minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, OnError: minirun.OnErrorContinue, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op",
			func(h minirun.HandlerCtx, _ minirun.Item) error {
				// Thread the item ctx (never Background): a sick
				// store must trip ItemTimeout, not hang the run
				// past every deadline (v4 keyless wedge).
				return minirun.DoEffect(h, s, minirun.EffectSpec{
					Op:   minirun.Key{Tenant: "t", Namespace: opNS, Key: opKey},
					Perm: perm, Actor: "op", Lease: time.Minute,
				}, func(a minirun.AttemptCtx) (string, string, error) {
					_ = a
					atts, err := s.Journal.Attempts(h, jk)
					if err != nil || len(atts) == 0 {
						fire()
						return journal.StateConfirmed, "fired (no prior attempt)", nil
					}
					// Prior open attempt at a keyless provider:
					// do NOT fire (possible prior effect).
					return journal.StateUnknown, "possible prior fire at keyless provider", nil
				})
			})
		if err != nil {
			t.Fatalf("%s: keyless batch err = %v", name, err)
		}
		if rep.Failed != 1 || !strings.Contains(rep.Errors["i-0"], "unknown") {
			t.Fatalf("%s: report = %+v (want UNKNOWN-surfaced item error)", name, rep)
		}
		if n := calls.Load(); n != 0 {
			t.Fatalf("%s: provider re-calls = %d, want 0", name, n)
		}
		eff, err := s.Journal.Lookup(ctx, jk)
		if err != nil || eff.State != journal.StateUnknown {
			t.Fatalf("%s: op = %+v %v", name, eff, err)
		}
	})

	// List-shape refusals: reorder, substitute, and prefix-shifted
	// same-length lists all refuse (a bare count cannot see the
	// last two). Refusal lands BEFORE any fast path or execution.
	t.Run("shape-refusals", func(t *testing.T) {
		s := newStores()
		base := items(4)
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "shape", base, pol, "op",
			func(_ minirun.HandlerCtx, _ minirun.Item) error { return nil }); err != nil {
			t.Fatal(err)
		}
		shifted := []minirun.Item{{ID: "i-1"}, {ID: "i-2"}, {ID: "i-3"}, {ID: "i-4"}}
		for shape, list := range map[string][]minirun.Item{
			"reorder":      {base[1], base[0], base[2], base[3]},
			"substitute":   {base[0], {ID: "evil"}, base[2], base[3]},
			"prefix-shift": shifted,
		} {
			if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "shape", list, pol, "op",
				func(_ minirun.HandlerCtx, _ minirun.Item) error { return nil }); err == nil {
				t.Fatalf("%s: %s resume accepted", name, shape)
			} else if !strings.Contains(err.Error(), "different item list") {
				t.Fatalf("%s: %s err = %v", name, shape, err)
			}
		}
	})

	// Digest-tamper: a corrupted stored digest refuses (fail closed
	// — never trust a cursor whose identity proof is broken).
	// Completed cursors are immutable, so the tamper lands on an
	// aborted cursor (version-matched save, digest only).
	t.Run("digest-tamper", func(t *testing.T) {
		s := newStores()
		abortOnce := func(_ minirun.HandlerCtx, it minirun.Item) error {
			if it.ID == "i-0" {
				return fmt.Errorf("boom")
			}
			return nil
		}
		abortPol := minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, OnError: minirun.OnErrorAbort, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "tamper", items(2), abortPol, "op", abortOnce); err == nil {
			t.Fatalf("%s: first run succeeded", name)
		}
		ck := minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "tamper"}
		cur, err := s.Cursors.Load(ctx, ck)
		if err != nil {
			t.Fatal(err)
		}
		cur.ItemsDigest = strings.Repeat("0", 64)
		if err := s.Cursors.Save(ctx, ck, cur); err != nil {
			t.Fatal(err)
		}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "tamper", items(2), abortPol, "op", abortOnce); err == nil {
			t.Fatalf("%s: tampered digest accepted", name)
		} else if !strings.Contains(err.Error(), "different item list") {
			t.Fatalf("%s: tamper err = %v", name, err)
		}
	})

	// Coherence: terminal counts derive from the ID sets — a stored
	// report whose sets disagree with its total refuses at
	// completion instead of certifying the lie.
	t.Run("coherence", func(t *testing.T) {
		s := newStores()
		abortPol := minirun.BatchPolicy{MaxItems: 10, Lease: 150 * time.Millisecond, OnError: minirun.OnErrorAbort, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
		flaky := map[string]int{}
		h := func(_ minirun.HandlerCtx, it minirun.Item) error {
			flaky[it.ID]++
			if it.ID == "i-0" && flaky[it.ID] == 1 {
				return fmt.Errorf("boom")
			}
			return nil
		}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "incoh", items(2), abortPol, "op", h); err == nil {
			t.Fatalf("%s: first run succeeded", name)
		}
		ck := minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "incoh"}
		cur, err := s.Cursors.Load(ctx, ck)
		if err != nil {
			t.Fatal(err)
		}
		// Corrupt the SETS (digest intact, so the shape rule passes
		// and the coherence assertion is what fires).
		raw, _ := json.Marshal(minirun.BatchReport{Total: 2, Completed: 0, Failed: 0,
			Done: []string{"i-0", "i-1", "ghost"}, Errors: map[string]string{}})
		cur.Report = raw
		if err := s.Cursors.Save(ctx, ck, cur); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("incoh", "i-0")})
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "incoh", items(2), abortPol, "op", h); err == nil {
			t.Fatalf("%s: incoherent batch completed", name)
		} else if !strings.Contains(err.Error(), "incoherent") {
			t.Fatalf("%s: coherence err = %v", name, err)
		}
	})

	// Interleaved drivers: sequential alternating runs converge —
	// offsets never retreat, and the terminal report is stable
	// across replays.
	t.Run("interleaved", func(t *testing.T) {
		s := newStores()
		ck := minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "inter"}
		abortPol := minirun.BatchPolicy{MaxItems: 10, Lease: 150 * time.Millisecond, OnError: minirun.OnErrorAbort, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
		flaky := map[string]int{}
		h := func(_ minirun.HandlerCtx, it minirun.Item) error {
			flaky[it.ID]++
			if it.ID == "i-1" && flaky[it.ID] == 1 {
				return fmt.Errorf("boom")
			}
			return nil
		}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "inter", items(3), abortPol, "op", h); err == nil {
			t.Fatalf("%s: first run succeeded", name)
		}
		waitLeaseExpired(t, s.Idempotency, idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("inter", "i-1")})
		lastOffset := -1
		for turn := 0; turn < 3; turn++ {
			rep, replayed, err := minirun.RunBatch(ctx, s, "t", ns, "inter", items(3), abortPol, "op", h)
			if err != nil {
				t.Fatalf("%s: turn %d err = %v", name, turn, err)
			}
			cur, err := s.Cursors.Load(ctx, ck)
			if err != nil {
				t.Fatal(err)
			}
			if cur.Offset < lastOffset {
				t.Fatalf("%s: offset retreated %d -> %d", name, lastOffset, cur.Offset)
			}
			lastOffset = cur.Offset
			if turn == 0 && (rep.Completed != 3 || replayed) {
				t.Fatalf("%s: resumed = %+v replayed=%v", name, rep, replayed)
			}
		}
		r1, _, _ := minirun.RunBatch(ctx, s, "t", ns, "inter", items(3), abortPol, "op", h)
		r2, replayed2, _ := minirun.RunBatch(ctx, s, "t", ns, "inter", items(3), abortPol, "op", h)
		if !replayed2 || r1.Completed != r2.Completed || r1.Total != r2.Total {
			t.Fatalf("%s: terminal unstable: %+v vs %+v", name, r1, r2)
		}
	})
}

// CheckBatchKeyIsolation pins H8 at the batch level: batch/item
// pairs that naive concatenation aliases onto one claim run as
// independent items (escaped composition — no silent skips), and
// hostile shapes (percent, unicode, long) run clean.
func CheckBatchKeyIsolation(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	pol := minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
	// Alias groups: members share one claim under naive
	// batchKey+"/"+itemID composition (groups 1, 2, 4 — separator
	// ambiguity) or under buggy escape order (group 3 — % must
	// escape before /); escaped composition runs each exactly once.
	groups := [][]struct {
		batch string
		item  string
	}{
		{{"a/b", "c"}, {"a", "b/c"}},
		{{"x/y/z", "w"}, {"x", "y/z/w"}},
		{{"a%2Fb", "c"}, {"a/b", "c"}},
		{{"ünï/ß", "x"}, {"ünï", "ß/x"}},
	}
	for gi, group := range groups {
		// Distinct namespace per group: PG legs share tables, so
		// batch keys must not collide across groups.
		ns := fmt.Sprintf("keyiso-%s-g%d", name, gi)
		s := newStores()
		var mu sync.Mutex
		runs := map[string]int{}
		for _, m := range group {
			m := m
			rep, _, err := minirun.RunBatch(ctx, s, "t", ns, m.batch,
				[]minirun.Item{{ID: m.item}}, pol, "op",
				func(_ minirun.HandlerCtx, it minirun.Item) error {
					mu.Lock()
					runs[idempotency.Join(m.batch, it.ID)]++
					mu.Unlock()
					return nil
				})
			if err != nil || rep.Completed != 1 {
				t.Fatalf("%s: group %d (%q,%q) = %+v err=%v", name, gi, m.batch, m.item, rep, err)
			}
		}
		if len(runs) != len(group) {
			t.Fatalf("%s: group %d ran %d distinct items, want %d (aliasing!)", name, gi, len(runs), len(group))
		}
		for k, n := range runs {
			if n != 1 {
				t.Fatalf("%s: group %d item %s ran %d times", name, gi, k, n)
			}
		}
	}
	// Hostile shapes run clean (total over arbitrary segments).
	s := newStores()
	longID := strings.Repeat("k", 200)
	rep, _, err := minirun.RunBatch(ctx, s, "t", "keyiso-"+name+"-hostile", "hostile",
		[]minirun.Item{{ID: "a%b/c%d"}, {ID: "ünï-ß-🎉"}, {ID: longID}}, pol, "op",
		func(_ minirun.HandlerCtx, _ minirun.Item) error { return nil })
	if err != nil || rep.Completed != 3 {
		t.Fatalf("%s: hostile = %+v err=%v", name, rep, err)
	}
}
