package kerneltest

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// runnerAllowPolicy is the non-authz suites' authorizer: tick/batch
// runner permissions always allow (those suites prove mechanics, not
// authorization), while effect permissions delegate to the wrapped
// policy (denial-sensitive effect subtests keep their teeth).
// Authz behavior itself is pinned by CheckTickAuthz/CheckBatchAuthz/
// CheckDecideRecheck with precise grants.
type runnerAllowPolicy struct {
	effect authz.Policy
}

// Allows implements authz.Policy.
func (p runnerAllowPolicy) Allows(ctx context.Context, perm authz.Permission) (bool, error) {
	if perm.Operation == minirun.OpTickExecute || perm.Operation == minirun.OpBatchExecute {
		return true, nil
	}
	return p.effect.Allows(ctx, perm)
}

// AllowRunnerAuthz wraps s so tick/batch entry checks allow while
// effect checks delegate to the bundle's configured policy. Every
// Check* suite that drives Tick/RunBatch without testing
// authorization applies this to its stores.
func AllowRunnerAuthz(s *minirun.Stores) *minirun.Stores {
	s.Authz = runnerAllowPolicy{effect: s.Authz}
	return s
}

// countPolicy allows exactly the first n evaluations, then denies.
// Deterministic revocation choreography: entry consumes one
// evaluation, each recheck one more — no sleeps, no races.
type countPolicy struct {
	mu     sync.Mutex
	allows int
	calls  int
}

func (p *countPolicy) Allows(_ context.Context, _ authz.Permission) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	return p.calls <= p.allows, nil
}

func (p *countPolicy) setAllows(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.allows = n
}

// CheckTickAuthz pins D1 for Class B over any Stores: entry denies
// before claim/work with nothing allocated and the denial audited;
// precise grants bind subject + object + operation; adoption
// re-checks (denied adopters churn nothing and an authorized
// duplicate recovers); nil/DenyAll/typed-nil policies deny without
// panicking.
func CheckTickAuthz(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "tka-" + name
	pol := minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute}
	never := func(minirun.HandlerCtx) ([]byte, error) {
		t.Error("denied tick ran its handler")
		return []byte("x"), nil
	}

	t.Run("entry-denied", func(t *testing.T) {
		s := newStores()
		s.Authz = authz.NewStaticPolicy([]authz.Grant{
			{Subject: "owner", Object: "campaign:7", Operation: "send"},
		})
		_, _, err := minirun.Tick(ctx, s, "t", ns, "deny-1", "op", pol, never)
		if err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: err=%v, want denial", name, err)
		}
		if _, err := s.Idempotency.Lookup(ctx, idempotency.Key{Tenant: "t", Namespace: ns, Key: "deny-1"}); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: denied tick left a claim: %v", name, err)
		}
		if !auditHas(readAudit(s), "tick.denied", "deny-1") {
			t.Fatalf("%s: no tick.denied audit", name)
		}
	})

	t.Run("entry-policies-deny", func(t *testing.T) {
		for _, setup := range []struct {
			name string
			set  func(s *minirun.Stores)
		}{
			{"nil", func(s *minirun.Stores) { s.Authz = nil }},
			{"denyall", func(s *minirun.Stores) { s.Authz = authz.DenyAll{} }},
			{"typednil", func(s *minirun.Stores) {
				var typedNil *authz.StaticPolicy
				s.Authz = typedNil
			}},
		} {
			s := newStores()
			setup.set(s)
			if _, _, err := minirun.Tick(ctx, s, "t", ns, setup.name+"-1", "op", pol, never); err == nil ||
				!strings.Contains(err.Error(), "denied") {
				t.Fatalf("%s/%s: err=%v, want denial", name, setup.name, err)
			}
		}
	})

	t.Run("entry-grant-binds-subject-object-operation", func(t *testing.T) {
		s := newStores()
		s.Authz = authz.NewStaticPolicy([]authz.Grant{
			{Subject: "op", Object: minirun.TickObject("t", ns, "ok-1"), Operation: minirun.OpTickExecute},
		})
		runs := 0
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "ok-1", "op", pol,
			func(minirun.HandlerCtx) ([]byte, error) { runs++; return []byte("v"), nil })
		if err != nil || dup || string(out) != "v" || runs != 1 {
			t.Fatalf("%s: granted tick = %q dup=%v err=%v runs=%d", name, out, dup, err, runs)
		}
		// Same grant, different tick: object mismatch denies.
		if _, _, err := minirun.Tick(ctx, s, "t", ns, "other-1", "op", pol, never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: cross-tick execution allowed: %v", name, err)
		}
		// Same tick, different actor: subject mismatch denies.
		if _, _, err := minirun.Tick(ctx, s, "t", ns, "ok-1", "intruder", pol, never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: cross-actor execution allowed: %v", name, err)
		}
	})

	t.Run("adopt-recheck-denied", func(t *testing.T) {
		s := newStores()
		k := idempotency.Key{Tenant: "t", Namespace: ns, Key: "adopt-1"}
		if _, _, err := s.Idempotency.Claim(ctx, k, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		waitLeaseExpired(t, s.Idempotency, k)
		// Entry consumes the single grant; the adoption re-check
		// then denies (revocation observed between entry and adopt).
		s.Authz = &countPolicy{allows: 1}
		if _, _, err := minirun.Tick(ctx, s, "t", ns, "adopt-1", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute}, never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: revoked adopter ran: %v", name, err)
		}
		got, err := s.Idempotency.Lookup(ctx, k)
		if err != nil || got.Generation != 1 || got.Completed || got.Failed {
			t.Fatalf("%s: denied adopter churned the fence: %+v %v", name, got, err)
		}
		if !auditHas(readAudit(s), "tick.denied", "adopt-1") {
			t.Fatalf("%s: no tick.denied audit", name)
		}
		// Recovery: an authorized duplicate adopts and completes
		// (the denial left resumable state, not a wedge).
		s.Authz = &togglePolicy{allow: true}
		out, dup, err := minirun.Tick(ctx, s, "t", ns, "adopt-1", "op",
			minirun.TickPolicy{Await: 10 * time.Second, Lease: time.Minute, MaxDuration: time.Minute},
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("recovered"), nil })
		if err != nil || dup || string(out) != "recovered" {
			t.Fatalf("%s: recovery = %q dup=%v err=%v", name, out, dup, err)
		}
	})
}

// CheckBatchAuthz pins D1 for Class C over any Stores: entry denies
// before any cursor read/claim/work (no cursor created or read);
// precise grants bind subject + object + operation; revocation
// between items stops the next item while committed outcomes persist
// and the batch stays resumable.
func CheckBatchAuthz(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "bka-" + name
	pol := minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, OnError: minirun.OnErrorAbort, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
	never := func(minirun.HandlerCtx, minirun.Item) error {
		t.Error("denied batch ran its handler")
		return nil
	}

	t.Run("entry-denied", func(t *testing.T) {
		s := newStores()
		s.Authz = authz.NewStaticPolicy([]authz.Grant{
			{Subject: "owner", Object: "campaign:7", Operation: "send"},
		})
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "deny-1", items, pol, "op", never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: err=%v, want denial", name, err)
		}
		if _, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "deny-1"}); !errors.Is(err, minirun.ErrNoCursor) {
			t.Fatalf("%s: denied batch left a cursor: %v", name, err)
		}
		ik := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("deny-1", "i-0")}
		if _, err := s.Idempotency.Lookup(ctx, ik); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: denied batch left an item claim: %v", name, err)
		}
		if !auditHas(readAudit(s), "batch.denied", "deny-1") {
			t.Fatalf("%s: no batch.denied audit", name)
		}
	})

	t.Run("entry-grant-binds-subject-object-operation", func(t *testing.T) {
		s := newStores()
		s.Authz = authz.NewStaticPolicy([]authz.Grant{
			{Subject: "op", Object: minirun.BatchObject("t", ns, "ok-1"), Operation: minirun.OpBatchExecute},
		})
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "ok-1", []minirun.Item{{ID: "i-0"}}, pol, "op",
			func(minirun.HandlerCtx, minirun.Item) error { return nil })
		if err != nil || dup || rep.Completed != 1 {
			t.Fatalf("%s: granted batch = %+v dup=%v err=%v", name, rep, dup, err)
		}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "other-1", []minirun.Item{{ID: "i-0"}}, pol, "op", never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: cross-batch execution allowed: %v", name, err)
		}
		if _, _, err := minirun.RunBatch(ctx, s, "t", ns, "ok-1", []minirun.Item{{ID: "i-0"}}, pol, "intruder", never); err == nil ||
			!strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: cross-actor execution allowed: %v", name, err)
		}
	})

	t.Run("revoke-between-items", func(t *testing.T) {
		s := newStores()
		// Entry + first-item recheck allow; the second item's
		// re-check denies (revocation observed mid-run).
		cp := &countPolicy{allows: 2}
		s.Authz = cp
		items := []minirun.Item{{ID: "i-0"}, {ID: "i-1"}, {ID: "i-2"}}
		runs := map[string]int{}
		rep, _, err := minirun.RunBatch(ctx, s, "t", ns, "revoke-1", items, pol, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				runs[it.ID]++
				return nil
			})
		if err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: err=%v, want mid-run denial", name, err)
		}
		if runs["i-0"] != 1 || runs["i-1"] != 0 || runs["i-2"] != 0 {
			t.Fatalf("%s: runs=%v (want exactly i-0 once)", name, runs)
		}
		if rep.Completed != 1 || rep.Total != 3 {
			t.Fatalf("%s: report=%+v (committed outcome must persist)", name, rep)
		}
		cur, err := s.Cursors.Load(ctx, minirun.CursorKey{Tenant: "t", Namespace: ns, Batch: "revoke-1"})
		if err != nil || cur.Offset != 1 || cur.Status != minirun.CursorRunning {
			t.Fatalf("%s: cursor=%+v err=%v (want offset 1, running)", name, cur, err)
		}
		ik := idempotency.Key{Tenant: "t", Namespace: ns, Key: idempotency.Join("revoke-1", "i-1")}
		if _, err := s.Idempotency.Lookup(ctx, ik); !errors.Is(err, idempotency.ErrNoClaim) {
			t.Fatalf("%s: denied item left a claim: %v", name, err)
		}
		if !auditHas(readAudit(s), "batch.denied", "revoke-1") {
			t.Fatalf("%s: no batch.denied audit", name)
		}
		// Recovery: re-authorized resume runs only the eligible
		// remainder (committed i-0 replays via decided-item skip).
		cp.setAllows(100)
		rep2, dup2, err := minirun.RunBatch(ctx, s, "t", ns, "revoke-1", items, pol, "op",
			func(_ minirun.HandlerCtx, it minirun.Item) error {
				runs[it.ID]++
				return nil
			})
		if err != nil || dup2 || rep2.Completed != 3 {
			t.Fatalf("%s: resumed=%+v dup=%v err=%v", name, rep2, dup2, err)
		}
		if runs["i-0"] != 1 || runs["i-1"] != 1 || runs["i-2"] != 1 {
			t.Fatalf("%s: runs=%v after resume (want 1/1/1)", name, runs)
		}
	})
}

// CheckDecideRecheck pins the Row 8 boundary: the entry policy is
// re-verified before the atomic decide bundle runs, so a principal
// revoked mid-execution records nothing — the op stays ATTEMPTING
// (redrivable), no receipt lands, and the denial is audited. Covers
// the winner path (DoEffect), the adoption path (DoResume), and the
// quarantine path (caller-bug outcome + revocation joins both
// errors).
func CheckDecideRecheck(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "dcr-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	newSpec := func(key string) minirun.EffectSpec {
		return minirun.EffectSpec{
			Op:   minirun.Key{Tenant: "t", Namespace: ns, Key: key},
			Perm: perm, Actor: "op", Lease: time.Minute,
		}
	}

	t.Run("doeffect-midflight-revoke", func(t *testing.T) {
		s := newStores()
		pol := &togglePolicy{allow: true}
		s.Authz = pol // DoEffect re-verifies the bundle policy at decide
		spec := newSpec("dr-1")
		attempts := 0
		err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			attempts++
			pol.set(false) // revocation lands mid-execution
			return journal.StateConfirmed, "provider:ok", nil
		})
		if err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: err=%v, want decide-time denial", name, err)
		}
		if attempts != 1 {
			t.Fatalf("%s: attempts=%d, want 1 (the attempt ran; the DECISION was refused)", name, attempts)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateAttempting {
			t.Fatalf("%s: revoked decide moved op: %+v err=%v", name, eff, err)
		}
		if n := receiptCount(t, ctx, s, spec.Op); n != 0 {
			t.Fatalf("%s: receipts=%d, want 0", name, n)
		}
		if !auditHas(readAudit(s), "effect.denied", spec.Op.Key) {
			t.Fatalf("%s: no effect.denied audit", name)
		}
	})

	t.Run("resume-midflight-revoke", func(t *testing.T) {
		s := newStores()
		pol := &togglePolicy{allow: true}
		spec := newSpec("dr-2")
		spec.Lease = 150 * time.Millisecond // denied adoption re-arms briefly; recovery adopts past it
		attemptOp(t, ctx, s, spec.Op)       // ATTEMPTING + expired lease
		err := minirun.DoResume(ctx, s, spec, pol, func(minirun.AttemptCtx) (string, string, error) {
			pol.set(false) // revocation lands mid-adoption-decide
			return journal.StateConfirmed, "adopted-ok", nil
		})
		if err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: err=%v, want decide-time denial", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateAttempting {
			t.Fatalf("%s: revoked resume moved op: %+v err=%v", name, eff, err)
		}
		if n := receiptCount(t, ctx, s, spec.Op); n != 0 {
			t.Fatalf("%s: receipts=%d, want 0", name, n)
		}
		// Recovery: re-authorized resume adopts and decides (the
		// denial left redrivable state). The denied adoption re-armed
		// the fence while authorized, so recovery adopts past its
		// lapse — the decision was refused, not the adoption.
		pol.set(true)
		waitLeaseExpired(t, s.Idempotency, k6Key(spec.Op))
		if err := minirun.DoResume(ctx, s, spec, pol, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateConfirmed, "adopted-ok", nil
		}); err != nil {
			t.Fatalf("%s: recovery resume: %v", name, err)
		}
		eff, _ = s.Journal.Lookup(ctx, journalKey(spec.Op))
		if eff.State != journal.StateConfirmed {
			t.Fatalf("%s: recovered state=%s", name, eff.State)
		}
	})

	t.Run("quarantine-denied-joins", func(t *testing.T) {
		s := newStores()
		pol := &togglePolicy{allow: true}
		s.Authz = pol
		spec := newSpec("dr-3")
		err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			pol.set(false)
			return "BOGUS", "x", nil
		})
		if err == nil || !strings.Contains(err.Error(), "non-terminal") || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("%s: err=%v, want bug+denial joined", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateAttempting {
			t.Fatalf("%s: denied quarantine moved op: %+v err=%v", name, eff, err)
		}
	})
}
