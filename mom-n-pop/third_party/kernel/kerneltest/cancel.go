package kerneltest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/jackc/pgx/v5"
)

// CancelTestPolicy is the cancellation-conformance policy seam: a
// TxPolicy with grant mutation (Revoke/Grant) for the Decision 7
// revoke-vs-cancel serialization proof. Memory and PG fakes share
// this shape; each backend wires its own atomicity (bundle mutex
// vs transaction locks) underneath. Exported: the PG fake lives in
// the pgstore test package (it needs the pool).
type CancelTestPolicy interface {
	authz.TxPolicy
	Grant(subject, object, operation string)
	Revoke(subject, object, operation string)
}

// CancelHookPolicy is implemented by conformance policies
// supporting the deterministic revoke-vs-cancel proof: ParkCheck
// arms a one-shot hook (the next AllowsTx sends the permission on
// entered, then blocks until release closes — while the check's
// serialization is held: the bundle mutex on Memory, the bundle tx
// on PG). A revoke issued while parked MUST block until release;
// if it slips through yet the request still succeeds, check and
// record were not atomic.
type CancelHookPolicy interface {
	CancelTestPolicy
	ParkCheck() (entered <-chan authz.Permission, release chan<- struct{})
}

// memCancelPolicy is the Memory cancelTestPolicy and the reference
// mutex-sharing pattern: grants live in a sync.Map; Revoke/Grant
// (external mutation) take the SHARED bundle mutex so they serialize
// against in-bundle checks; AllowsTx takes NOTHING — the bundle
// holds its mutex across the check (taking it here would self-
// deadlock), and the sync.Map keeps entry-path checks (no bundle
// held) race-safe against concurrent revocation. checkHook/
// releaseHook park an in-check evaluation (bundle mutex held by the
// caller) for the deterministic serialization test; nil disables.
type memCancelPolicy struct {
	mu          *sync.Mutex
	grants      sync.Map // authz.Grant -> bool (presence = granted)
	checkHook   chan authz.Permission
	releaseHook chan struct{}
}

func newMemCancelPolicy(s *minirun.Stores) CancelTestPolicy {
	lc, ok := s.Lifecycle.(*minirun.MemoryLifecycle)
	if !ok {
		panic(fmt.Sprintf("memCancelPolicy needs *MemoryLifecycle, have %T", s.Lifecycle))
	}
	return &memCancelPolicy{mu: lc.Mutex()}
}

func (p *memCancelPolicy) Allows(ctx context.Context, perm authz.Permission) (bool, error) {
	return p.AllowsTx(ctx, nil, perm)
}

func (p *memCancelPolicy) AllowsTx(_ context.Context, tx pgx.Tx, perm authz.Permission) (bool, error) {
	if tx != nil {
		return false, fmt.Errorf("memCancelPolicy: memory polarity requires nil tx")
	}
	// No lock: the caller (bundle) holds the shared mutex across
	// the check on cancel paths; sync.Map is safe on entry paths.
	if p.checkHook != nil {
		p.checkHook <- perm
		<-p.releaseHook
	}
	// Runner entry always allows (this suite proves cancellation
	// mechanics, not entry authorization — same rationale as
	// runnerAllowPolicy); cancel operations exact-match their
	// grants (denial-sensitive, the teeth of this suite).
	if perm.Operation == minirun.OpTickExecute || perm.Operation == minirun.OpBatchExecute {
		return true, nil
	}
	_, ok := p.grants.Load(authz.Grant{Subject: perm.Subject, Object: perm.Object, Operation: perm.Operation})
	return ok, nil
}

func (p *memCancelPolicy) Grant(subject, object, operation string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.grants.Store(authz.Grant{Subject: subject, Object: object, Operation: operation}, true)
}

func (p *memCancelPolicy) Revoke(subject, object, operation string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.grants.Delete(authz.Grant{Subject: subject, Object: object, Operation: operation})
}

// ParkCheck implements CancelHookPolicy: the next AllowsTx parks
// with the bundle mutex held by the caller.
func (p *memCancelPolicy) ParkCheck() (entered <-chan authz.Permission, release chan<- struct{}) {
	checkHook := make(chan authz.Permission, 1)
	releaseHook := make(chan struct{})
	p.checkHook = checkHook
	p.releaseHook = releaseHook
	return checkHook, releaseHook
}

// CheckCancelLifecycle pins ADR-Kernel-0001 over any Stores:
// pre-emptive cancel, mid-run cancel (record-gate + renewal-hook
// quiescence), terminal replay, deny/infra separation, cross-tenant
// denial, batch direct-close, gated claim/adopt determinism, and
// the Decision 7 revoke-vs-cancel serialization proof. The PG legs
// run the identical suite (Phase D wiring); Memory runs it now.
func CheckCancelLifecycle(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event, newPolicy func(*minirun.Stores) CancelTestPolicy) {
	t.Helper()
	ctx := context.Background()
	ns := "tcc-" + name
	tickPol := minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute}
	batchPol := func() minirun.BatchPolicy {
		return minirun.BatchPolicy{MaxItems: 8, OnError: minirun.OnErrorContinue,
			Lease: time.Minute, MaxDuration: time.Minute, ItemTimeout: time.Minute,
			MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
	}
	// cancelStores wires runner entry authz plus a TxPolicy carrying
	// exactly grants (cancel needs the transactional policy; entry
	// checks ride the same policy's Allows).
	cancelStores := func(grants ...authz.Grant) (*minirun.Stores, CancelTestPolicy) {
		s := AllowRunnerAuthz(newStores())
		p := newPolicy(s)
		for _, g := range grants {
			p.Grant(g.Subject, g.Object, g.Operation)
		}
		s.Authz = p
		return s, p
	}
	tickGrant := func(tickID string) authz.Grant {
		return authz.Grant{Subject: "op", Object: minirun.TickObject("t", ns, tickID), Operation: minirun.OpTickCancel}
	}
	batchGrant := func(batchKey string) authz.Grant {
		return authz.Grant{Subject: "op", Object: minirun.BatchObject("t", ns, batchKey), Operation: minirun.OpBatchCancel}
	}

	t.Run("tick-preemptive", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("pre-1"))
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "pre-1", "op", "halt"); err != nil {
			t.Fatalf("request: %v", err)
		}
		ran := false
		_, dup, err := minirun.Tick(ctx, s, "t", ns, "pre-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { ran = true; return []byte("x"), nil })
		var cancelled *minirun.TickCanceledError
		if !errors.As(err, &cancelled) || !dup || ran {
			t.Fatalf("tick: dup=%v ran=%v err=%v, want typed canceled replay", dup, ran, err)
		}
		if cancelled.Actor != "op" || cancelled.Reason != "halt" {
			t.Fatalf("provenance %+v, want op/halt", cancelled)
		}
		if _, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "pre-1"}); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("pre-emptive cancel left K6 state: %v", err)
		}
		if !auditHas(readAudit(s), "tick.canceled", "pre-1") {
			t.Fatal("no tick.canceled audit")
		}
	})

	t.Run("tick-request-refuses-record", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("rec-1"))
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		go func() {
			_, _, err := minirun.Tick(ctx, s, "t", ns, "rec-1", "op", tickPol,
				func(h minirun.HandlerCtx) ([]byte, error) {
					once.Do(func() { close(started) })
					<-release
					return []byte("v"), nil
				})
			done <- err
		}()
		<-started
		// Request only (no settle): the holder's record must refuse
		// with the typed error and write NOTHING (record-gate
		// quiescence — the K6 row stays undecided).
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "rec-1", "op", "halt"); err != nil {
			t.Fatalf("request: %v", err)
		}
		close(release)
		var cancelled *minirun.TickCanceledError
		if err := <-done; !errors.As(err, &cancelled) {
			t.Fatalf("winner: %v, want typed TickCanceledError", err)
		}
		out, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "rec-1"})
		if err != nil || out.Completed || out.Failed {
			t.Fatalf("recorded despite refusal: %+v, %v", out, err)
		}
		// Settle converges; redrive replays typed cancellation.
		if err := minirun.SettleTickCancel(ctx, s, "t", ns, "rec-1", "op", ""); err != nil {
			t.Fatalf("settle: %v", err)
		}
		_, dup, err := minirun.Tick(ctx, s, "t", ns, "rec-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { t.Error("canceled tick re-ran"); return nil, nil })
		if !errors.As(err, &cancelled) || !dup {
			t.Fatalf("redrive: dup=%v err=%v, want typed canceled", dup, err)
		}
	})

	t.Run("tick-settle-quiesces-holder", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("set-1"))
		// Short lease: renewal ticks at ttl/3, so the settle-close
		// latches within ~100ms instead of ~20s (a minute lease
		// would stall this test on the renewal interval).
		quickPol := minirun.TickPolicy{Await: time.Second, Lease: 300 * time.Millisecond, MaxDuration: time.Minute}
		started := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		go func() {
			_, _, err := minirun.Tick(ctx, s, "t", ns, "set-1", "op", quickPol,
				func(h minirun.HandlerCtx) ([]byte, error) {
					once.Do(func() { close(started) })
					<-h.Done() // cooperative: settle cancels the lease ctx
					return nil, h.Err()
				})
			done <- err
		}()
		<-started
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "set-1", "op", "halt"); err != nil {
			t.Fatalf("request: %v", err)
		}
		// Settle closes K6 → the holder's renewal fails → the lease
		// ctx cancels → the winner stands down FENCED (renewal-hook
		// quiescence — no record, no completion).
		if err := minirun.SettleTickCancel(ctx, s, "t", ns, "set-1", "op", ""); err != nil {
			t.Fatalf("settle: %v", err)
		}
		if err := <-done; !errors.Is(err, idempotency.ErrFenced) {
			t.Fatalf("winner: %v, want ErrFenced stand-down", err)
		}
		out, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "set-1"})
		if err != nil || !out.Failed {
			t.Fatalf("K6: %+v, %v, want failed-with-cancel-text", out, err)
		}
		var cancelled *minirun.TickCanceledError
		if _, _, err := minirun.Tick(ctx, s, "t", ns, "set-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { t.Error("canceled tick re-ran"); return nil, nil }); !errors.As(err, &cancelled) {
			t.Fatalf("redrive: %v, want typed canceled", err)
		}
	})

	t.Run("tick-terminal-replay", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("done-1"))
		if _, _, err := minirun.Tick(ctx, s, "t", ns, "done-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("v"), nil }); err != nil {
			t.Fatalf("run: %v", err)
		}
		// Cancel after terminal replays success with zero writes
		// (cancel cannot rewrite history).
		before := len(readAudit(s))
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "done-1", "op", "late"); err != nil {
			t.Fatalf("late request: %v", err)
		}
		if n := len(readAudit(s)); n != before {
			t.Fatal("late cancel wrote audits")
		}
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "done-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { t.Error("completed tick re-ran"); return nil, nil })
		if err != nil || !dup || string(out) != "v" {
			t.Fatalf("replay: %q dup=%v err=%v", out, dup, err)
		}
	})

	t.Run("tick-failed-then-cancel-replays-generic", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("fail-1"))
		herr := errors.New("handler blew up")
		if _, _, err := minirun.Tick(ctx, s, "t", ns, "fail-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { return nil, herr }); !errors.Is(err, herr) {
			t.Fatalf("run: %v, want handler error", err)
		}
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "fail-1", "op", "late"); err != nil {
			t.Fatalf("late request: %v", err)
		}
		// No request was recorded (terminal replay) — settle refuses
		// to initiate.
		if err := minirun.SettleTickCancel(ctx, s, "t", ns, "fail-1", "op", ""); !errors.Is(err, minirun.ErrCancelNotRequested) {
			t.Fatalf("settle: %v, want ErrCancelNotRequested", err)
		}
		// The preserved handler failure replays GENERIC (its text
		// cannot match a closure written after it — no recorded
		// closure exists at all here).
		_, _, err := minirun.Tick(ctx, s, "t", ns, "fail-1", "op", tickPol,
			func(minirun.HandlerCtx) ([]byte, error) { t.Error("failed tick re-ran"); return nil, nil })
		var cancelled *minirun.TickCanceledError
		if errors.As(err, &cancelled) {
			t.Fatalf("replay typed canceled: %v", err)
		}
		if err == nil || !strings.Contains(err.Error(), "handler blew up") {
			t.Fatalf("replay: %v, want generic handler failure", err)
		}
	})

	t.Run("tick-deny-and-tenant", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("deny-1"))
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "other-1", "op", "why"); !errors.Is(err, authz.ErrDenied) {
			t.Fatalf("ungranted tick: %v, want ErrDenied", err)
		}
		if err := minirun.RequestTickCancel(ctx, s, "foreign", ns, "deny-1", "op", "why"); !errors.Is(err, authz.ErrDenied) {
			t.Fatalf("cross-tenant: %v, want ErrDenied", err)
		}
		if err := minirun.RequestTickCancel(ctx, s, "t", "foreign-ns", "deny-1", "op", "why"); !errors.Is(err, authz.ErrDenied) {
			t.Fatalf("cross-namespace: %v, want ErrDenied", err)
		}
		if !auditHas(readAudit(s), "tick.cancel_denied", "other-1") {
			t.Fatal("no tick.cancel_denied audit")
		}
	})

	t.Run("batch-preemptive", func(t *testing.T) {
		s, _ := cancelStores(batchGrant("bpre-1"))
		if err := minirun.CancelBatch(ctx, s, "t", ns, "bpre-1", "op", "halt"); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		ran := false
		_, _, err := minirun.RunBatch(ctx, s, "t", ns, "bpre-1",
			[]minirun.Item{{ID: "i-0"}}, batchPol(), "op",
			func(minirun.HandlerCtx, minirun.Item) error { ran = true; return nil })
		var cancelled *minirun.BatchCanceledError
		if !errors.As(err, &cancelled) || ran {
			t.Fatalf("run: ran=%v err=%v, want typed canceled", ran, err)
		}
		if _, err := minirun.OpenStores(s).BatchReport(ctx, "t", ns, "bpre-1"); !errors.As(err, &cancelled) {
			t.Fatalf("report: %v, want typed canceled", err)
		}
	})

	t.Run("batch-cancel-mid-run", func(t *testing.T) {
		s, _ := cancelStores(batchGrant("bmid-1"))
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		done := make(chan error, 1)
		go func() {
			_, _, err := minirun.RunBatch(ctx, s, "t", ns, "bmid-1",
				[]minirun.Item{{ID: "i-0"}, {ID: "i-1"}}, batchPol(), "op",
				func(_ minirun.HandlerCtx, it minirun.Item) error {
					if it.ID == "i-1" {
						once.Do(func() { close(started) })
						<-release
					}
					return nil
				})
			done <- err
		}()
		<-started
		if err := minirun.CancelBatch(ctx, s, "t", ns, "bmid-1", "op", "halt"); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		close(release)
		var cancelled *minirun.BatchCanceledError
		if err := <-done; !errors.As(err, &cancelled) {
			t.Fatalf("run: %v, want typed BatchCanceledError", err)
		}
		// Item i-1's K6 row is UNDECIDED (record refused, nothing
		// written); item i-0's committed outcome persists.
		i1 := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("bmid-1", "i-1")}
		out, err := s.Idempotency.Lookup(ctx, i1)
		if err != nil || out.Completed || out.Failed {
			t.Fatalf("i-1 recorded despite refusal: %+v, %v", out, err)
		}
		i0 := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("bmid-1", "i-0")}
		if out, err := s.Idempotency.Lookup(ctx, i0); err != nil || !out.Completed {
			t.Fatalf("i-0 lost: %+v, %v", out, err)
		}
		if err := minirun.SettleBatchCancel(ctx, s, "t", ns, "bmid-1", "op", ""); err != nil {
			t.Fatalf("settle: %v", err)
		}
		_, _, err = minirun.RunBatch(ctx, s, "t", ns, "bmid-1",
			[]minirun.Item{{ID: "i-0"}, {ID: "i-1"}}, batchPol(), "op",
			func(minirun.HandlerCtx, minirun.Item) error { t.Error("canceled batch re-ran"); return nil })
		if !errors.As(err, &cancelled) {
			t.Fatalf("resume: %v, want typed canceled", err)
		}
	})

	t.Run("batch-aborted-direct-close", func(t *testing.T) {
		s, _ := cancelStores(batchGrant("babort-1"))
		pol := batchPol()
		pol.OnError = minirun.OnErrorAbort
		boom := errors.New("item blew up")
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "babort-1",
			[]minirun.Item{{ID: "i-0"}}, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { return boom }); err == nil {
			t.Fatal("abort run accepted")
		}
		if err := minirun.CancelBatch(ctx, s, "t", ns, "babort-1", "op", "halt"); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		// Quiescent-direct close: exactly one batch.canceled (no
		// batch.cancel_requested intermediate). Filtered by batch
		// key: PG subtests share one Test's truncated tables, so
		// other subtests' cancel audits are visible here too.
		var requested, canceled int
		for _, e := range readAudit(s) {
			var ours bool
			for _, v := range e.Details {
				if v == "babort-1" {
					ours = true
					break
				}
			}
			if !ours {
				continue
			}
			switch e.Action {
			case "batch.cancel_requested":
				requested++
			case "batch.canceled":
				canceled++
			}
		}
		if requested != 0 || canceled != 1 {
			t.Fatalf("requested=%d canceled=%d, want 0/1", requested, canceled)
		}
		if err := minirun.SettleBatchCancel(ctx, s, "t", ns, "babort-1", "op", ""); err != nil {
			t.Fatalf("settle idempotent: %v", err)
		}
		var cancelled *minirun.BatchCanceledError
		_, _, err := minirun.RunBatch(ctx, s, "t", ns, "babort-1",
			[]minirun.Item{{ID: "i-0"}}, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { t.Error("canceled batch re-ran"); return nil })
		if !errors.As(err, &cancelled) {
			t.Fatalf("resume: %v, want typed canceled", err)
		}
	})

	t.Run("batch-completed-replay", func(t *testing.T) {
		s, _ := cancelStores(batchGrant("bdone-1"))
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "bdone-1",
			[]minirun.Item{{ID: "i-0"}}, batchPol(), "op",
			func(minirun.HandlerCtx, minirun.Item) error { return nil })
		if err != nil || rep.Completed != 1 {
			t.Fatalf("run: %+v, %v", rep, err)
		}
		before := len(readAudit(s))
		if err := minirun.CancelBatch(ctx, s, "t", ns, "bdone-1", "op", "late"); err != nil {
			t.Fatalf("late cancel: %v", err)
		}
		if n := len(readAudit(s)); n != before {
			t.Fatal("late cancel wrote audits")
		}
		rep2, dup, err := minirun.RunBatch(ctx, s, "t", ns, "bdone-1",
			[]minirun.Item{{ID: "i-0"}}, batchPol(), "op",
			func(minirun.HandlerCtx, minirun.Item) error { t.Error("completed batch re-ran"); return nil })
		if err != nil || !dup || rep2.Completed != 1 {
			t.Fatalf("replay: %+v dup=%v err=%v", rep2, dup, err)
		}
	})

	t.Run("gated-claim-adopt-determinism", func(t *testing.T) {
		s, _ := cancelStores(tickGrant("g-1"), batchGrant("gb-1"))
		lc := s.Lifecycle
		// Pre-emptive tick cancel: gated claim refuses with zero K6.
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "g-1", "op", "halt"); err != nil {
			t.Fatalf("request: %v", err)
		}
		tkey := idempotency.Key{Tenant: "t", Namespace: ns, Key: "g-1"}
		tctl := minirun.TickControlKey{Tenant: "t", Namespace: ns, Tick: "g-1"}
		var tcancelled *minirun.TickCanceledError
		if _, _, err := lc.ClaimTickGated(ctx, tkey, tctl, time.Minute); !errors.As(err, &tcancelled) {
			t.Fatalf("gated claim: %v, want typed canceled", err)
		}
		if _, err := lc.AdoptTickGated(ctx, tkey, tctl, time.Minute); !errors.As(err, &tcancelled) {
			t.Fatalf("gated adopt: %v, want typed canceled", err)
		}
		if _, err := s.Idempotency.Lookup(ctx, tkey); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("refused claim left K6: %v", err)
		}
		// Decided legacy (K6 decided, no control): gated claim replays
		// with zero control creation.
		lkey := idempotency.Key{Tenant: "t", Namespace: ns, Key: "legacy-1"}
		if _, _, err := s.Idempotency.Claim(ctx, lkey, time.Minute); err != nil {
			t.Fatalf("legacy claim: %v", err)
		}
		if err := s.Idempotency.Complete(ctx, lkey, []byte("old")); err != nil {
			t.Fatalf("legacy complete: %v", err)
		}
		lctl := minirun.TickControlKey{Tenant: "t", Namespace: ns, Tick: "legacy-1"}
		held, out, err := lc.ClaimTickGated(ctx, lkey, lctl, time.Minute)
		if err != nil || held || !out.Completed || string(out.Result) != "old" {
			t.Fatalf("legacy replay: held=%v out=%+v err=%v", held, out, err)
		}
		if _, err := s.TickControls.Load(ctx, lctl); !errors.Is(err, minirun.ErrNoTickControl) {
			t.Fatalf("legacy replay created control: %v", err)
		}
		// Pre-emptive batch cancel: gated item claim/adopt refuse.
		if err := minirun.CancelBatch(ctx, s, "t", ns, "gb-1", "op", "halt"); err != nil {
			t.Fatalf("batch cancel: %v", err)
		}
		ck := minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "gb-1"}
		ikey := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("gb-1", "i-0")}
		var bcancelled *minirun.BatchCanceledError
		if _, _, err := lc.ClaimItemGated(ctx, ck, ikey, time.Minute); !errors.As(err, &bcancelled) {
			t.Fatalf("gated item claim: %v, want typed canceled", err)
		}
		if _, err := lc.AdoptItemGated(ctx, ck, ikey, time.Minute); !errors.As(err, &bcancelled) {
			t.Fatalf("gated item adopt: %v, want typed canceled", err)
		}
		if _, err := s.Idempotency.Lookup(ctx, ikey); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("refused item claim left K6: %v", err)
		}
	})

	t.Run("cancel-vs-complete-race", func(t *testing.T) {
		// Hammer cancel against completion: every iteration must end
		// in a LEGAL terminal pair (no partial lifecycle/K6 outcome,
		// no skew), with the handler running at most once. Both
		// winners are legal; partial states are not.
		for i := 0; i < 25; i++ {
			id := fmt.Sprintf("race-%d", i)
			s, _ := cancelStores(tickGrant(id))
			release := make(chan struct{})
			var once sync.Once
			started := make(chan struct{})
			runs := 0
			tickDone := make(chan error, 1)
			go func() {
				_, _, err := minirun.Tick(ctx, s, "t", ns, id, "op", tickPol,
					func(minirun.HandlerCtx) ([]byte, error) {
						runs++
						once.Do(func() { close(started) })
						<-release
						return []byte("v"), nil
					})
				tickDone <- err
			}()
			<-started
			cancelDone := make(chan error, 1)
			go func() {
				cancelDone <- minirun.RequestTickCancel(ctx, s, "t", ns, id, "op", "race")
			}()
			// Release the handler while the request is (probably) in
			// flight: interleave record against request/settle.
			close(release)
			tickErr := <-tickDone
			cancelErr := <-cancelDone
			_ = minirun.SettleTickCancel(ctx, s, "t", ns, id, "op", "")
			if runs > 1 {
				t.Fatalf("%s: handler ran %d times", id, runs)
			}
			ctl, cerr := s.TickControls.Load(ctx, minirun.TickControlKey{Tenant: "t", Namespace: ns, Tick: id})
			out, kerr := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: id})
			if cerr != nil || kerr != nil {
				t.Fatalf("%s: missing terminal state: ctl=%v k6=%v (tick=%v cancel=%v)", id, cerr, kerr, tickErr, cancelErr)
			}
			legal := false
			switch {
			case ctl.State == minirun.TickControlCompleted && out.Completed && string(out.Result) == "v":
				legal = true // completion won; cancel replayed terminal
			case ctl.State == minirun.TickControlCanceled && out.Failed:
				// Cancellation won: K6 carries the recorded closure
				// text (settle closed the undecided row). The test
				// handler never fails, so any other text is skew —
				// no leniency disjunct (a firing leniency would
				// mask a real atomicity violation).
				want := (&minirun.TickCanceledError{Tick: id, Actor: ctl.Actor, Reason: ctl.Reason}).Error()
				legal = out.ErrText == want
			}
			if !legal {
				t.Fatalf("%s: illegal pair ctl=%+v k6=%+v (tick=%v cancel=%v runs=%d)", id, ctl, out, tickErr, cancelErr, runs)
			}
			_ = cancelErr
		}
	})

	t.Run("revoke-vs-cancel-serialized", func(t *testing.T) {
		// Decision 7, deterministic on every backend: park an
		// in-check evaluation (serialization held — bundle mutex
		// on Memory, bundle tx on PG). A revoke issued while the
		// check is parked MUST block until release — if it slips
		// through yet the request still succeeds, check and record
		// were not atomic.
		s := AllowRunnerAuthz(newStores())
		hp, ok := newPolicy(s).(CancelHookPolicy)
		if !ok {
			t.Fatalf("%s: conformance policy lacks the check hook", name)
		}
		hp.Grant("op", minirun.TickObject("t", ns, "rv-1"), minirun.OpTickCancel)
		s.Authz = hp
		entered, release := hp.ParkCheck()
		reqDone := make(chan error, 1)
		go func() {
			reqDone <- minirun.RequestTickCancel(ctx, s, "t", ns, "rv-1", "op", "race")
		}()
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("check never parked")
		}
		revDone := make(chan struct{})
		go func() {
			hp.Revoke("op", minirun.TickObject("t", ns, "rv-1"), minirun.OpTickCancel)
			close(revDone)
		}()
		select {
		case <-revDone:
			t.Fatal("revoke slipped past a parked check (not serialized)")
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		if err := <-reqDone; err != nil {
			t.Fatalf("parked request: %v, want success (its check preceded the revoke)", err)
		}
		<-revDone
		// The revoke has now landed: a fresh request on another tick
		// with the same (revoked) grant shape must deny.
		hp.Grant("op", minirun.TickObject("t", ns, "rv-2"), minirun.OpTickCancel)
		hp.Revoke("op", minirun.TickObject("t", ns, "rv-2"), minirun.OpTickCancel)
		if err := minirun.RequestTickCancel(ctx, s, "t", ns, "rv-2", "op", "x"); !errors.Is(err, authz.ErrDenied) {
			t.Fatalf("post-revoke request: %v, want ErrDenied", err)
		}
	})
}
