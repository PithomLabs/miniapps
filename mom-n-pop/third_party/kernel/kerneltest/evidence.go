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
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
)

// failActionsSink fails Append for listed actions and delegates the
// rest to the wrapped sink (surgical evidence-failure drills — the
// operation reaches the targeted emit, then loses it).
type failActionsSink struct {
	next audit.Sink
	fail map[string]bool
	err  error
}

func (s *failActionsSink) Append(ctx context.Context, e audit.Event) error {
	if s.fail[e.Action] {
		return s.err
	}
	return s.next.Append(ctx, e)
}

// CheckEvidenceFailure pins M4: evidence-write failure fails the
// operation everywhere, with operation + evidence errors BOTH
// attached (neither is lost).
func CheckEvidenceFailure(t *testing.T, name string, newStores func() *minirun.Stores) {
	t.Helper()
	ctx := context.Background()
	ns := "evfail-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	deaden := func(s *minirun.Stores, actions ...string) {
		fail := map[string]bool{}
		for _, a := range actions {
			fail[a] = true
		}
		s.Audit = &failActionsSink{next: s.Audit, fail: fail, err: errors.New("sink down (drill)")}
	}

	// Tick started-evidence is mandatory: dead sink fails before fn.
	t.Run("tick-started", func(t *testing.T) {
		s := newStores()
		deaden(s, "tick.started")
		ran := false
		_, _, err := minirun.Tick(ctx, s, "t", ns, "ev-1", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				ran = true
				return []byte("v"), nil
			})
		if err == nil || ran || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: ran=%v err=%v", name, ran, err)
		}
	})

	// Tick fn-failure + dead failed-evidence: both attached.
	// Memory-only: the PG bundle writes its audit row in-tx
	// (SQL-direct, bypassing the decorated sink) so sink-deadening
	// cannot reach it — the PG-native twin
	// TestEvidenceFailureTickFailedPostgres fails the audit INSERT
	// for real (DDL) and pins the same Join shape plus rollback.
	t.Run("tick-fn-failure", func(t *testing.T) {
		if name == "pg" {
			t.Skip("pg bundle writes audit in-tx, bypassing the deadened sink (see TestEvidenceFailureTickFailedPostgres)")
		}
		s := newStores()
		deaden(s, "tick.failed")
		_, _, err := minirun.Tick(ctx, s, "t", ns, "ev-2", "op",
			minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				return nil, errors.New("boom")
			})
		if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
	})

	// Tick fence-loss + dead fenced-evidence: both attached.
	t.Run("tick-fenced", func(t *testing.T) {
		s := newStores()
		wrapped := &renewFailStore{Store: s.Idempotency}
		wrapped.SetFail(true)
		s.Idempotency = wrapped
		deaden(s, "tick.fenced")
		_, _, err := minirun.Tick(ctx, s, "t", ns, "ev-3", "op",
			minirun.TickPolicy{Await: time.Second, Lease: 300 * time.Millisecond, MaxDuration: time.Minute},
			func(h minirun.HandlerCtx) ([]byte, error) {
				<-h.Done()
				return nil, h.Err()
			})
		if !errors.Is(err, idempotency.ErrFenced) || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
	})

	// Effect denied + dead denial-evidence: both attached, nothing
	// journaled.
	t.Run("effect-denied", func(t *testing.T) {
		s := newStores()
		deaden(s, "effect.denied")
		bad := authz.Permission{Subject: "stranger", Object: "campaign:7", Operation: "send"}
		spec := minirun.EffectSpec{Op: minirun.Key{Tenant: "t", Namespace: ns, Key: "ev-4"}, Perm: bad, Actor: "op", Lease: time.Minute}
		err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateConfirmed, "x", nil
		})
		if err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
		if _, err := s.Journal.Lookup(ctx, spec.Op); !errors.Is(err, journal.ErrNoEffect) {
			t.Fatalf("%s: denied effect journaled", name)
		}
	})

	// Batch item-failure + dead item-evidence: the item error
	// carries both (Continue records it; Abort wraps it).
	t.Run("batch-item", func(t *testing.T) {
		for batch, mode := range map[string]minirun.OnError{
			// Distinct keys per mode: PG legs share tables
			// across modes within one test.
			"evb-cont":  minirun.OnErrorContinue,
			"evb-abort": minirun.OnErrorAbort,
		} {
			s := newStores()
			deaden(s, "batch.item.failed")
			h := func(_ minirun.HandlerCtx, it minirun.Item) error {
				if it.ID == "i-0" {
					return errors.New("boom")
				}
				return nil
			}
			rep, _, err := minirun.RunBatch(ctx, s, "t", ns, batch, []minirun.Item{{ID: "i-0"}},
				minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, OnError: mode, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}, "op", h)
			if mode == minirun.OnErrorContinue {
				if err != nil {
					t.Fatalf("%s: continue err=%v", name, err)
				}
				msg := rep.Errors["i-0"]
				if !strings.Contains(msg, "boom") || !strings.Contains(msg, "audit") {
					t.Fatalf("%s: item error=%q", name, msg)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "audit") {
					t.Fatalf("%s: abort err=%v", name, err)
				}
			}
		}
	})

	// Quarantine + dead decided-evidence: the bug error carries the
	// evidence failure too (shared helper, never forked). Memory-only:
	// the PG bundle writes its audit row in-tx (SQL-direct, bypassing
	// the decorated sink) so sink-deadening cannot reach it — the
	// receipt-duplicate case below covers the PG bundle failure Join
	// on both legs instead.
	t.Run("quarantine", func(t *testing.T) {
		if name == "pg" {
			t.Skip("pg bundle writes audit in-tx, bypassing the deadened sink (see quarantine-receipt-dup)")
		}
		s := newStores()
		deaden(s, "effect.decided")
		spec := minirun.EffectSpec{Op: minirun.Key{Tenant: "t", Namespace: ns, Key: "ev-6"}, Perm: perm, Actor: "op", Lease: time.Minute}
		err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return "BOGUS", "x", nil
		})
		if err == nil || !strings.Contains(err.Error(), "non-terminal") || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
	})

	// Quarantine + receipt write-once conflict: a pre-seated receipt
	// makes the bundle receipt INSERT fail (both legs — write-once
	// errors like Append), so the bug error Joins the record failure.
	t.Run("quarantine-receipt-dup", func(t *testing.T) {
		s := newStores()
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ev-6d"}
		if err := s.Receipts.Append(ctx,
			receipts.Key{Tenant: op.Tenant, Namespace: op.Namespace, Op: op.Key, Attempt: 1},
			receipts.Receipt{Outcome: "confirmed", Evidence: map[string]string{}, At: time.Now(), Actor: "op"}); err != nil {
			t.Fatalf("%s: seed receipt: %v", name, err)
		}
		spec := minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute}
		err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return "BOGUS", "x", nil
		})
		if err == nil || !strings.Contains(err.Error(), "non-terminal") || !strings.Contains(err.Error(), "receipt") {
			t.Fatalf("%s: err=%v", name, err)
		}
	})

	// Adopted but unaudited: fail before deciding (effect path).
	t.Run("effect-adopted", func(t *testing.T) {
		s := newStores()
		jk := journal.Key{Tenant: "t", Namespace: ns, Key: "ev-7"}
		kk := idempotency.Key{Tenant: "t", Namespace: ns, Key: "ev-7"}
		if _, _, err := s.Idempotency.Claim(ctx, kk, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Journal.Open(ctx, jk); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, jk); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, kk)
		deaden(s, "effect.adopted")
		spec := minirun.EffectSpec{Op: minirun.Key{Tenant: "t", Namespace: ns, Key: "ev-7"}, Perm: perm, Actor: "op", Lease: time.Minute}
		err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateConfirmed, "x", nil
		})
		if err == nil || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, jk)
		if err != nil || eff.State != journal.StateAttempting {
			t.Fatalf("%s: decided despite dead audit: %+v %v", name, eff, err)
		}
	})

	// Adopted but unaudited: fail before running (tick path).
	t.Run("tick-adopted", func(t *testing.T) {
		s := newStores()
		kk := idempotency.Key{Tenant: "t", Namespace: ns, Key: "ev-8"}
		if _, _, err := s.Idempotency.Claim(ctx, kk, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, kk)
		deaden(s, "tick.adopted")
		ran := false
		_, _, err := minirun.Tick(ctx, s, "t", ns, "ev-8", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) {
				ran = true
				return []byte("v"), nil
			})
		if err == nil || ran || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: ran=%v err=%v", name, ran, err)
		}
	})

	// Retry-denied + dead denial-evidence: the denial must carry the
	// sink failure too (M4 clearance — DoRetry used to discard
	// denyEffect's return, concealing the outage behind a bare denial).
	t.Run("retry-denied", func(t *testing.T) {
		s := newStores()
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ev-9"}
		spec := minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute}
		if err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateFailed, "provider 500", nil
		}); err == nil {
			t.Fatalf("%s: setup did not fail", name)
		}
		deaden(s, "effect.denied")
		pol := &togglePolicy{allow: false}
		_, err := minirun.DoRetry(ctx, s, spec, pol, "no-effect: x")
		if err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
		eff, lerr := s.Journal.Lookup(ctx, journal.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key})
		if lerr != nil || eff.State != journal.StateFailed {
			t.Fatalf("%s: denied retry moved op: %+v %v", name, eff, lerr)
		}
	})

	// Reconcile-denied + dead denial-evidence: same Join rule on the
	// DoReconcile denial path (qualifying evidence supplied, so the
	// failure is the denial — and its lost evidence — not refusal).
	t.Run("reconcile-denied", func(t *testing.T) {
		s := newStores()
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "ev-10"}
		spec := minirun.EffectSpec{Op: op, Perm: perm, Actor: "op", Lease: time.Minute}
		if err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateUnknown, "timeout: no provider response", nil
		}); err == nil {
			t.Fatalf("%s: setup did not quarantine", name)
		}
		deaden(s, "effect.denied")
		pol := &togglePolicy{allow: false}
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceAuthoritativeAbsent,
				Transcript: "finality: key K covered; nothing accepted or pending",
			},
		}
		_, err := minirun.DoReconcile(ctx, s, spec, pol, req)
		if err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "audit") {
			t.Fatalf("%s: err=%v", name, err)
		}
		eff, lerr := s.Journal.Lookup(ctx, journal.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key})
		if lerr != nil || eff.State != journal.StateUnknown || eff.ResolvedEvidence != "" {
			t.Fatalf("%s: denied reconcile moved op: %+v %v", name, eff, lerr)
		}
	})
}
