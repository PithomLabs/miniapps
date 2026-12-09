package kerneltest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// CheckTickTimeout pins the Class B execution bound over any Stores:
// MaxDuration is required positive; cooperative AND non-cooperative
// handlers that outrun it FAIL terminally (a late success never
// records); the timeout is audited; duplicates replay the failure;
// underlying K5 effects keep their own outcomes (CONFIRMED stays
// confirmed, UNKNOWN stays quarantined).
func CheckTickTimeout(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "tto-" + name

	t.Run("maxduration-required", func(t *testing.T) {
		s := newStores()
		for _, d := range []time.Duration{0, -time.Second} {
			_, _, err := minirun.Tick(ctx, s, "t", ns, "nodur", "op",
				minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: d},
				func(minirun.HandlerCtx) ([]byte, error) { return []byte("v"), nil })
			if err == nil || !strings.Contains(err.Error(), "MaxDuration") {
				t.Fatalf("%s: MaxDuration=%v err=%v, want refusal", name, d, err)
			}
		}
		if _, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "nodur"}); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: refused tick left a claim: %v", name, err)
		}
	})

	t.Run("cooperative-timeout", func(t *testing.T) {
		s := newStores()
		_, _, err := minirun.Tick(ctx, s, "t", ns, "coop-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: 150 * time.Millisecond},
			func(h minirun.HandlerCtx) ([]byte, error) {
				<-h.Done()
				return nil, h.Err()
			})
		var terr *minirun.TickTimeoutError
		if !errors.As(err, &terr) {
			t.Fatalf("%s: err=%v (%T), want TickTimeoutError", name, err, err)
		}
		got, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "coop-1"})
		if err != nil || !got.Failed || !strings.Contains(got.ErrText, "deadline") {
			t.Fatalf("%s: claim=%+v err=%v (want terminal FAILED with timeout text)", name, got, err)
		}
		if !auditHas(readAudit(s), "tick.timeout", "coop-1") {
			t.Fatalf("%s: no tick.timeout audit", name)
		}
		// Replay returns the recorded failure (never re-executes).
		runs := 0
		_, dup, err := minirun.Tick(ctx, s, "t", ns, "coop-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) { runs++; return []byte("late"), nil })
		if err == nil || !dup || runs != 0 {
			t.Fatalf("%s: replay err=%v dup=%v runs=%d", name, err, dup, runs)
		}
	})

	t.Run("noncooperative-timeout", func(t *testing.T) {
		s := newStores()
		// The handler ignores the context, sleeps past the deadline,
		// and returns SUCCESS — the tick must still FAIL (a late
		// success never records).
		_, _, err := minirun.Tick(ctx, s, "t", ns, "noncoop-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: 150 * time.Millisecond},
			func(minirun.HandlerCtx) ([]byte, error) {
				time.Sleep(500 * time.Millisecond)
				return []byte("too-late"), nil
			})
		var terr *minirun.TickTimeoutError
		if !errors.As(err, &terr) {
			t.Fatalf("%s: err=%v (%T), want TickTimeoutError", name, err, err)
		}
		got, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "noncoop-1"})
		if err != nil || !got.Failed || got.Completed || len(got.Result) != 0 {
			t.Fatalf("%s: claim=%+v err=%v (late bytes must not record)", name, got, err)
		}
	})

	t.Run("effects-keep-outcomes", func(t *testing.T) {
		s := newStores()
		s.Authz = &togglePolicy{allow: true} // tick entry + in-handler DoEffects
		perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
		opC := minirun.Key{Tenant: "t", Namespace: ns, Key: "tto-fx-c"}
		opU := minirun.Key{Tenant: "t", Namespace: ns, Key: "tto-fx-u"}
		// ranC/ranU record whether each attempt fn EXECUTED (BUG-A
		// precision): under RTT inflation the 150ms tick deadline can
		// beat an effect's Open/Begin, so its attempt never starts and
		// no outcome exists to keep. Asserting UNKNOWN unconditionally
		// would demand a recorded outcome for a non-event (worse: a
		// phantom UNKNOWN for a never-sent op would poison redrive).
		// attempts-that-ran keep terminal outcomes (unchanged,
		// full-strength); attempts-that-never-started must leave only
		// pre-attempt state (missing/PENDING/ATTEMPTING — never a
		// terminal state they did not produce; PENDING's missing
		// adopt path is BUG-C, filed separately).
		var ranC, ranU bool
		_, _, err := minirun.Tick(ctx, s, "t", ns, "fx-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: 150 * time.Millisecond},
			func(h minirun.HandlerCtx) ([]byte, error) {
				if err := h.DoEffect(minirun.EffectSpec{Op: opC, Perm: perm, Actor: "op", Lease: time.Minute},
					func(minirun.AttemptCtx) (string, string, error) {
						ranC = true
						return journal.StateConfirmed, "charged", nil
					}); err != nil {
					return nil, err
				}
				if err := h.DoEffect(minirun.EffectSpec{Op: opU, Perm: perm, Actor: "op", Lease: time.Minute},
					func(minirun.AttemptCtx) (string, string, error) {
						ranU = true
						return journal.StateUnknown, "timeout-after-send", nil
					}); err == nil {
					return nil, errors.New("unknown effect returned nil")
				}
				time.Sleep(500 * time.Millisecond) // outrun the tick deadline
				return []byte("late"), nil
			})
		var terr *minirun.TickTimeoutError
		if !errors.As(err, &terr) {
			t.Fatalf("%s: err=%v (%T), want TickTimeoutError", name, err, err)
		}
		effC, err := s.Journal.Lookup(ctx, journalKey(opC))
		if ranC {
			if err != nil || effC.State != journal.StateConfirmed {
				t.Fatalf("%s: confirmed effect=%+v err=%v (tick timeout must not move it)", name, effC, err)
			}
		} else if !preAttemptState(effC, err) {
			t.Fatalf("%s: never-ran confirmed effect=%+v err=%v (want redriveable pre-attempt state)", name, effC, err)
		}
		effU, err := s.Journal.Lookup(ctx, journalKey(opU))
		if ranU {
			if err != nil || effU.State != journal.StateUnknown {
				t.Fatalf("%s: unknown effect=%+v err=%v (must stay quarantined)", name, effU, err)
			}
		} else if !preAttemptState(effU, err) {
			t.Fatalf("%s: never-ran unknown effect=%+v err=%v (want redriveable pre-attempt state)", name, effU, err)
		}
	})

	t.Run("caller-deadline-wins", func(t *testing.T) {
		s := newStores()
		cctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		_, _, err := minirun.Tick(cctx, s, "t", ns, "caller-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(h minirun.HandlerCtx) ([]byte, error) {
				<-h.Done()
				return nil, h.Err()
			})
		// The shorter caller deadline fires first: still a timeout
		// (the policy bound cannot extend the caller's window).
		var terr *minirun.TickTimeoutError
		if !errors.As(err, &terr) {
			t.Fatalf("%s: err=%v (%T), want TickTimeoutError", name, err, err)
		}
	})
}

// CheckBatchBounds pins the Class C bounds over any Stores: positive
// MaxDuration/ItemTimeout/MaxPayloadBytes and MaxConcurrency==1 are
// required (refused pre-run, nothing allocated); aggregate payload
// over the limit refuses; items run sequentially in list order; the
// overall deadline stops new items (cursor parks aborted, resumable,
// timeout audited); per-item timeouts flow through OnError (late
// successes never record).
func CheckBatchBounds(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "bbo-" + name
	base := minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute,
		MaxDuration: time.Minute, ItemTimeout: time.Minute,
		MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
	never := func(minirun.HandlerCtx, minirun.Item) error {
		t.Error("refused batch ran its handler")
		return nil
	}

	t.Run("bounds-required", func(t *testing.T) {
		s := newStores()
		items := []minirun.Item{{ID: "i-0"}}
		mk := func(mut func(*minirun.BatchPolicy)) minirun.BatchPolicy {
			p := base
			mut(&p)
			return p
		}
		for _, tc := range []struct {
			name string
			pol  minirun.BatchPolicy
			want string
		}{
			{"zero-maxduration", mk(func(p *minirun.BatchPolicy) { p.MaxDuration = 0 }), "MaxDuration"},
			{"zero-itemtimeout", mk(func(p *minirun.BatchPolicy) { p.ItemTimeout = 0 }), "ItemTimeout"},
			{"zero-payload", mk(func(p *minirun.BatchPolicy) { p.MaxPayloadBytes = 0 }), "MaxPayloadBytes"},
			{"concurrency-0", mk(func(p *minirun.BatchPolicy) { p.MaxConcurrency = 0 }), "MaxConcurrency"},
			{"concurrency-2", mk(func(p *minirun.BatchPolicy) { p.MaxConcurrency = 2 }), "MaxConcurrency"},
		} {
			if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "ref-"+tc.name, items, tc.pol, "op", never); err == nil ||
				!strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s/%s: err=%v, want %q refusal", name, tc.name, err, tc.want)
			}
		}
		if _, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "ref-zero-maxduration"}); !errors.Is(err, minirun.ErrNoCursor) {
			t.Fatalf("%s: refused batch left a cursor: %v", name, err)
		}
	})

	t.Run("payload-bound", func(t *testing.T) {
		s := newStores()
		pol := base
		pol.MaxPayloadBytes = 16
		items := []minirun.Item{{ID: "i-0", Payload: []byte("0123456789abcdef")}, {ID: "i-1", Payload: []byte("x")}}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "pay-1", items, pol, "op", never); err == nil ||
			!strings.Contains(err.Error(), "MaxPayloadBytes") {
			t.Fatalf("%s: err=%v, want payload refusal", name, err)
		}
		if _, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "pay-1"}); !errors.Is(err, minirun.ErrNoCursor) {
			t.Fatalf("%s: oversize batch left a cursor: %v", name, err)
		}
		// Exactly at the limit fits.
		pol.MaxPayloadBytes = 17
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "pay-2", items, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { return nil })
		if err != nil || dup || rep.Completed != 2 {
			t.Fatalf("%s: at-limit batch=%+v dup=%v err=%v", name, rep, dup, err)
		}
	})

	t.Run("sequential-order", func(t *testing.T) {
		s := newStores()
		var order []string
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}, {ID: "i-2"}}
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "ord-1", items, base, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				order = append(order, it.ID)
				return nil
			})
		if err != nil || rep.Completed != 3 {
			t.Fatalf("%s: batch=%+v err=%v", name, rep, err)
		}
		if strings.Join(order, ",") != "i-0,i-1,i-2" {
			t.Fatalf("%s: run order=%v (want list order, sequential)", name, order)
		}
	})

	t.Run("overall-timeout", func(t *testing.T) {
		s := newStores()
		pol := base
		pol.Lease = time.Minute
		pol.MaxDuration = 500 * time.Millisecond // item0 (800ms) always overruns it
		pol.ItemTimeout = time.Minute            // only the overall bound fires here
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		runs := map[string]int{}
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "ott-1", items, pol, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				runs[it.ID]++
				time.Sleep(800 * time.Millisecond)
				return nil
			})
		var terr *minirun.BatchTimeoutError
		if !errors.As(err, &terr) {
			t.Fatalf("%s: err=%v (%T), want BatchTimeoutError", name, err, err)
		}
		if runs["i-0"] != 1 || runs["i-1"] != 0 {
			t.Fatalf("%s: runs=%v (want exactly i-0 once)", name, runs)
		}
		if rep.Completed != 1 || rep.Total != 2 {
			t.Fatalf("%s: report=%+v (committed outcome must persist)", name, rep)
		}
		cur, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "ott-1"})
		if err != nil || cur.Offset != 1 || cur.Status != minirun.CursorAborted {
			t.Fatalf("%s: cursor=%+v err=%v (want offset 1, aborted)", name, cur, err)
		}
		if !auditHas(readAudit(s), "batch.timeout", "ott-1") {
			t.Fatalf("%s: no batch.timeout audit", name)
		}
		// Resume under a fresh deadline completes the remainder
		// (each item runs exactly once overall — no dup).
		rep2, dup2, err := minirun.RunBatch(ctx, s, "t", ns, "ott-1", items, base, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				runs[it.ID]++
				return nil
			})
		if err != nil || dup2 || rep2.Completed != 2 {
			t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep2, dup2, err)
		}
		if runs["i-0"] != 1 || runs["i-1"] != 1 {
			t.Fatalf("%s: runs=%v after resume (want 1/1)", name, runs)
		}
	})

	t.Run("item-timeout-continue", func(t *testing.T) {
		s := newStores()
		pol := base
		pol.OnError = minirun.OnErrorContinue
		pol.ItemTimeout = 100 * time.Millisecond
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "itc-1", items, pol, "op",
			func(h minirun.HandlerCtx, it minirun.Item) error {
				if it.ID == "i-0" {
					<-h.Done() // cooperative: abort when the item clock fires
					return h.Err()
				}
				return nil
			})
		if err != nil {
			t.Fatalf("%s: continue batch errored: %v", name, err)
		}
		if rep.Completed != 1 || rep.Failed != 1 || !strings.Contains(rep.Errors["i-0"], "item deadline") {
			t.Fatalf("%s: report=%+v (want timeout item error)", name, rep)
		}
		found := false
		for _, e := range readAudit(s) {
			if e.Action == "batch.item.failed" && e.Details["item"] == "i-0" &&
				strings.Contains(e.Details["error"], "item deadline") {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: no batch.item.failed audit carrying the timeout cause", name)
		}
	})

	t.Run("item-timeout-abort-noncooperative", func(t *testing.T) {
		s := newStores()
		pol := base
		pol.OnError = minirun.OnErrorAbort
		pol.Lease = 150 * time.Millisecond // recovery adopts past the undecided claim
		pol.ItemTimeout = 100 * time.Millisecond
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		runs := 0
		_, _, err := minirun.RunBatch(ctx, s, "t", ns, "ita-1", items, pol, "op",
			func(_ minirun.HandlerCtx, _ minirun.Item) error {
				runs++
				time.Sleep(400 * time.Millisecond) // ignore the item clock, then "succeed"
				return nil
			})
		if err == nil || !strings.Contains(err.Error(), "item deadline") {
			t.Fatalf("%s: err=%v, want abort carrying the item timeout", name, err)
		}
		// Abort leaves the item UNDECIDED (claimed, no result):
		// resume redrives it instead of wedging.
		ik := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("ita-1", "i-0")}
		got, err := s.Idempotency.Lookup(ctx, ik)
		if err != nil || got.Completed || got.Failed {
			t.Fatalf("%s: timed-out item recorded: %+v %v", name, got, err)
		}
		cur, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "ita-1"})
		if err != nil || cur.Offset != 0 || cur.Status != minirun.CursorAborted {
			t.Fatalf("%s: cursor=%+v err=%v (want offset 0, aborted)", name, cur, err)
		}
		waitLeaseExpired(t, s.Idempotency, ik)
		rep2, _, err := minirun.RunBatch(ctx, s, "t", ns, "ita-1", items, base, "op",
			func(_ minirun.HandlerCtx, _ minirun.Item) error {
				runs++
				return nil
			})
		if err != nil || rep2.Completed != 2 {
			t.Fatalf("%s: resumed=%+v err=%v", name, rep2, err)
		}
		if runs != 3 { // i-0 timed out once, then i-0 + i-1 ran on resume
			t.Fatalf("%s: runs=%d, want 3", name, runs)
		}
	})
}
