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

// togglePolicy is a Policy whose verdict flips at test time (one
// object, re-read every call — revocation-between-transitions
// proves the compositions never cache it).
type togglePolicy struct {
	mu    sync.Mutex
	allow bool
}

func (p *togglePolicy) Allows(_ context.Context, _ authz.Permission) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.allow, nil
}

func (p *togglePolicy) set(allow bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.allow = allow
}

// k6Key mirrors minirun's op-claim mapping (identity: the K6 claim
// lives under the op's own tenant/namespace/key).
func k6Key(op minirun.Key) idempotency.Key {
	return idempotency.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key}
}

// k6Gen reads the current K6 generation (fence-churn assertions).
func k6Gen(t *testing.T, ctx context.Context, s *minirun.Stores, op minirun.Key) int64 {
	t.Helper()
	out, err := s.Idempotency.Lookup(ctx, k6Key(op))
	if err != nil {
		t.Fatalf("k6 lookup: %v", err)
	}
	return out.Generation
}

// auditHas reports whether any event carries the action for the key
// (key-filtered: subtests share one PG table per Test; keys are
// unique per subtest, so any detail value may carry the identity —
// effects use "op", ticks "tick", batches "batch").
func auditHas(events []audit.Event, action, key string) bool {
	for _, e := range events {
		if e.Action != action {
			continue
		}
		for _, v := range e.Details {
			if v == key {
				return true
			}
		}
	}
	return false
}

// failEffect drives one op to FAILED through the public path.
func failEffect(t *testing.T, ctx context.Context, s *minirun.Stores, spec minirun.EffectSpec) {
	t.Helper()
	err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateFailed, "provider 500", nil
	})
	if err == nil {
		t.Fatal("DoEffect(failed) returned nil")
	}
	var failed *minirun.EffectFailedError
	if !errors.As(err, &failed) {
		t.Fatalf("DoEffect(failed) err type %T", err)
	}
}

// quarantineEffect drives one op to UNKNOWN through the public path.
func quarantineEffect(t *testing.T, ctx context.Context, s *minirun.Stores, spec minirun.EffectSpec) {
	t.Helper()
	err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateUnknown, "timeout: no provider response", nil
	})
	if err == nil {
		t.Fatal("DoEffect(unknown) returned nil")
	}
	var unk *minirun.EffectUnknownError
	if !errors.As(err, &unk) {
		t.Fatalf("DoEffect(unknown) err type %T", err)
	}
}

// confirmEffect drives one op to CONFIRMED through the public path.
func confirmEffect(t *testing.T, ctx context.Context, s *minirun.Stores, spec minirun.EffectSpec) {
	t.Helper()
	if err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateConfirmed, "receipt-1", nil
	}); err != nil {
		t.Fatalf("DoEffect(confirmed): %v", err)
	}
}

// attemptOp stages an ATTEMPTING op with an EXPIRED K6 lease via
// public store APIs (adoption drills start here).
func attemptOp(t *testing.T, ctx context.Context, s *minirun.Stores, op minirun.Key) {
	t.Helper()
	if _, _, err := s.Idempotency.Claim(ctx, k6Key(op), time.Millisecond); err != nil {
		t.Fatalf("claim: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := s.Journal.Open(ctx, journalKey(op)); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := s.Journal.BeginAttempt(ctx, journalKey(op)); err != nil {
		t.Fatalf("begin: %v", err)
	}
}

// journalKey maps a minirun key to its journal twin (identity).
func journalKey(op minirun.Key) journal.Key {
	return journal.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key}
}

// preAttemptState reports whether a Lookup result is valid for an
// effect whose attempt never executed (BUG-A precision): the journal
// holds nothing (Open never landed), PENDING (Open landed, Begin did
// not), or ATTEMPTING (Begin landed, the call itself never started)
// — none terminal. Honesty note: missing/ATTEMPTING are redriveable
// through existing paths, but PENDING pairs with no adopt path yet
// (BUG-C, filed separately — crash between Open and Begin wedges
// until it lands). Accepting PENDING here is acknowledgment of that
// tracked defect, not a claim of redriveability; a terminal state
// for a never-ran attempt is impossible single-threaded (only the
// attempt produces outcomes) and fails the caller.
func preAttemptState(eff journal.Effect, err error) bool {
	if err != nil {
		return errors.Is(err, journal.ErrNoEffect)
	}
	switch eff.State {
	case journal.StatePending, journal.StateAttempting:
		return true
	default:
		return false
	}
}

// CheckAuthorizedLifecycle pins RU-R4's five compositions: every
// retry/resume/resolve/reconcile re-checks K3 (revocation between
// transitions denies with the op unmoved), wrong states name the
// right call, and DoReconcile moves UNKNOWN only on qualifying
// evidence (bare not-found and approval-alone refuse; finality
// moves; duplicate-risk marks; transcripts persist verbatim).
func CheckAuthorizedLifecycle(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "lc-" + name
	perm := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	newSpec := func(key string, lease time.Duration) minirun.EffectSpec {
		return minirun.EffectSpec{
			Op:   minirun.Key{Tenant: "t", Namespace: ns, Key: key},
			Perm: perm, Actor: "op", Lease: lease,
		}
	}
	confOk := func(minirun.AttemptCtx) (string, string, error) {
		return journal.StateConfirmed, "adopted-ok", nil
	}

	t.Run("retry-success", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-1", time.Minute)
		failEffect(t, ctx, s, spec)
		att, err := minirun.DoRetry(ctx, s, spec, pol, "no-effect: key never sent (provider log)")
		if err != nil {
			t.Fatalf("%s: DoRetry: %v", name, err)
		}
		if att.Number != 2 {
			t.Fatalf("%s: attempt=%d, want 2", name, att.Number)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateAttempting || eff.Attempts != 2 {
			t.Fatalf("%s: reopened=%+v err=%v", name, eff, err)
		}
		if !auditHas(readAudit(s), "effect.retried", spec.Op.Key) {
			t.Fatalf("%s: no effect.retried audit", name)
		}
	})

	t.Run("retry-revoked", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-2", time.Minute)
		failEffect(t, ctx, s, spec)
		pol.set(false) // revocation between attempts
		if _, err := minirun.DoRetry(ctx, s, spec, pol, "no-effect: x"); err == nil {
			t.Fatalf("%s: revoked retry allowed", name)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateFailed {
			t.Fatalf("%s: revoked retry moved op: %+v err=%v", name, eff, err)
		}
		if !auditHas(readAudit(s), "effect.denied", spec.Op.Key) {
			t.Fatalf("%s: no effect.denied audit", name)
		}
	})

	t.Run("resolve-success", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-3", time.Minute)
		quarantineEffect(t, ctx, s, spec)
		const transcript = "provider describe: key K absent, ledger final (covers in-flight)"
		if err := minirun.DoResolve(ctx, s, spec, pol, journal.StateFailed, transcript); err != nil {
			t.Fatalf("%s: DoResolve: %v", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateFailed || eff.ResolvedEvidence != transcript {
			t.Fatalf("%s: resolved=%+v err=%v", name, eff, err)
		}
		if !auditHas(readAudit(s), "effect.resolved", spec.Op.Key) {
			t.Fatalf("%s: no effect.resolved audit", name)
		}
	})

	t.Run("resolve-revoked", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-4", time.Minute)
		quarantineEffect(t, ctx, s, spec)
		pol.set(false)
		if err := minirun.DoResolve(ctx, s, spec, pol, journal.StateFailed, "x"); err == nil {
			t.Fatalf("%s: revoked resolve allowed", name)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateUnknown {
			t.Fatalf("%s: revoked resolve moved op: %+v err=%v", name, eff, err)
		}
	})

	t.Run("resume-stale-adopts", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-5", time.Minute)
		attemptOp(t, ctx, s, spec.Op)
		if err := minirun.DoResume(ctx, s, spec, pol, confOk); err != nil {
			t.Fatalf("%s: DoResume: %v", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateConfirmed {
			t.Fatalf("%s: resumed=%+v err=%v", name, eff, err)
		}
		if !auditHas(readAudit(s), "effect.adopted", spec.Op.Key) {
			t.Fatalf("%s: no effect.adopted audit", name)
		}
	})

	t.Run("resume-live-refuses", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-6", time.Minute)
		if _, _, err := s.Idempotency.Claim(ctx, k6Key(spec.Op), time.Minute); err != nil {
			t.Fatalf("%s: claim: %v", name, err)
		}
		if _, err := s.Journal.Open(ctx, journalKey(spec.Op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, journalKey(spec.Op)); err != nil {
			t.Fatalf("%s: begin: %v", name, err)
		}
		err := minirun.DoResume(ctx, s, spec, pol, confOk)
		var inProgress *minirun.EffectInProgressError
		if !errors.As(err, &inProgress) {
			t.Fatalf("%s: err type %T (%v)", name, err, err)
		}
		eff, _ := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if eff.State != journal.StateAttempting {
			t.Fatalf("%s: live resume moved op: %+v", name, eff)
		}
	})

	t.Run("resume-confirmed-names-right-call", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := newSpec("lc-7", time.Minute)
		confirmEffect(t, ctx, s, spec)
		err := minirun.DoResume(ctx, s, spec, pol, confOk)
		if err == nil || !strings.Contains(err.Error(), journal.StateConfirmed) {
			t.Fatalf("%s: err=%v", name, err)
		}
	})

	t.Run("resumeEffect-dispatch", func(t *testing.T) {
		// CONFIRMED → nil (resume is idempotent-safe).
		s := newStores()
		pol := &togglePolicy{allow: true}
		spec := newSpec("lc-8a", time.Minute)
		confirmEffect(t, ctx, s, spec)
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err != nil {
			t.Fatalf("%s: confirmed resume: %v", name, err)
		}
		// FAILED → DoRetry.
		spec = newSpec("lc-8b", time.Minute)
		failEffect(t, ctx, s, spec)
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err == nil ||
			!strings.Contains(err.Error(), "DoRetry") {
			t.Fatalf("%s: failed resume err=%v", name, err)
		}
		// UNKNOWN → DoReconcile.
		spec = newSpec("lc-8c", time.Minute)
		quarantineEffect(t, ctx, s, spec)
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err == nil ||
			!strings.Contains(err.Error(), "DoReconcile") {
			t.Fatalf("%s: unknown resume err=%v", name, err)
		}
		// PENDING (claimed + opened, never begun) → DoEffect.
		spec = newSpec("lc-8d", time.Minute)
		if _, _, err := s.Idempotency.Claim(ctx, k6Key(spec.Op), time.Minute); err != nil {
			t.Fatalf("%s: claim: %v", name, err)
		}
		if _, err := s.Journal.Open(ctx, journalKey(spec.Op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err == nil ||
			!strings.Contains(err.Error(), "DoEffect") {
			t.Fatalf("%s: pending resume err=%v", name, err)
		}
		// ATTEMPTING + live → fresh refusal; ATTEMPTING + stale → adopts.
		spec = newSpec("lc-8e", time.Minute)
		if _, _, err := s.Idempotency.Claim(ctx, k6Key(spec.Op), time.Minute); err != nil {
			t.Fatalf("%s: claim: %v", name, err)
		}
		if _, err := s.Journal.Open(ctx, journalKey(spec.Op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, journalKey(spec.Op)); err != nil {
			t.Fatalf("%s: begin: %v", name, err)
		}
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err == nil ||
			!strings.Contains(err.Error(), "fresh") {
			t.Fatalf("%s: live resume err=%v", name, err)
		}
		spec = newSpec("lc-8f", time.Minute)
		attemptOp(t, ctx, s, spec.Op)
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err != nil {
			t.Fatalf("%s: stale resume: %v", name, err)
		}
		eff, _ := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if eff.State != journal.StateConfirmed {
			t.Fatalf("%s: stale resume state=%s", name, eff.State)
		}
	})

	t.Run("doeffect-in-progress-typed", func(t *testing.T) {
		s := newStores()
		spec := newSpec("lc-9", time.Minute)
		if _, _, err := s.Idempotency.Claim(ctx, k6Key(spec.Op), time.Minute); err != nil {
			t.Fatalf("%s: claim: %v", name, err)
		}
		err := minirun.DoEffect(ctx, s, spec, confOk)
		var inProgress *minirun.EffectInProgressError
		if !errors.As(err, &inProgress) {
			t.Fatalf("%s: err type %T (%v)", name, err, err)
		}
	})

	// unknownOp quarantines via a SHORT lease so the Adopt-based
	// quiescence proof can run after a beat (live K6 refuses fast).
	unknownOp := func(t *testing.T, s *minirun.Stores, key string) minirun.EffectSpec {
		t.Helper()
		spec := newSpec(key, 5*time.Millisecond)
		quarantineEffect(t, ctx, s, spec)
		time.Sleep(10 * time.Millisecond)
		spec.Lease = time.Minute
		return spec
	}
	stillUnknown := func(t *testing.T, s *minirun.Stores, op minirun.Key) {
		t.Helper()
		eff, err := s.Journal.Lookup(ctx, journalKey(op))
		if err != nil || eff.State != journal.StateUnknown || eff.ResolvedEvidence != "" {
			t.Fatalf("%s: refused reconcile moved op: %+v err=%v", name, eff, err)
		}
	}

	t.Run("reconcile-bare-notfound", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-10")
		gen := k6Gen(t, ctx, s, spec.Op)
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K",
				Transcript: "404 not found",
				// No Type: the adapter refused to classify a bare
				// not-found as authoritative (no finality
				// statement) — the Kernel accepts only the three
				// classified types.
			},
		}
		if _, err := minirun.DoReconcile(ctx, s, spec, pol, req); err == nil {
			t.Fatalf("%s: bare not-found moved", name)
		}
		stillUnknown(t, s, spec.Op)
		if got := k6Gen(t, ctx, s, spec.Op); got != gen {
			t.Fatalf("%s: garbage evidence churned fence %d→%d", name, gen, got)
		}
	})

	t.Run("reconcile-approval-alone", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-11")
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceOwnerAttested,
				Transcript: "owner clicked approve",
				// No Attestation: approval selects the path, only
				// bound evidence authorizes the retry.
			},
		}
		if _, err := minirun.DoReconcile(ctx, s, spec, pol, req); err == nil {
			t.Fatalf("%s: approval-alone moved", name)
		}
		stillUnknown(t, s, spec.Op)
	})

	t.Run("reconcile-finality-moves", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-12")
		const transcript = "finality: key K covered; no request accepted or pending (in-flight included)"
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceAuthoritativeAbsent,
				Transcript: transcript,
			},
		}
		att, err := minirun.DoReconcile(ctx, s, spec, pol, req)
		if err != nil {
			t.Fatalf("%s: DoReconcile: %v", name, err)
		}
		if att.Number != 2 {
			t.Fatalf("%s: attempt=%d, want 2", name, att.Number)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || eff.State != journal.StateAttempting || eff.Attempts != 2 {
			t.Fatalf("%s: reopened=%+v err=%v", name, eff, err)
		}
		if !strings.Contains(eff.ResolvedEvidence, "authoritative-absent") ||
			!strings.Contains(eff.ResolvedEvidence, transcript) {
			t.Fatalf("%s: record=%q", name, eff.ResolvedEvidence)
		}
		if !auditHas(readAudit(s), "effect.reconciled", spec.Op.Key) {
			t.Fatalf("%s: no effect.reconciled audit", name)
		}
		// NOTE (stuck window): the proof Adopt re-armed K6, so the
		// reopened attempt cannot execute until it lapses — assert
		// the refusal shape, not execution.
		if err := minirun.ResumeEffect(ctx, s, spec, pol, confOk); err == nil ||
			!strings.Contains(err.Error(), "fresh") {
			t.Fatalf("%s: immediate resume err=%v", name, err)
		}
	})

	t.Run("reconcile-duplicate-risk", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-13")
		params := map[string]string{"amount": "4999", "recipient": "mom-n-pop"}
		const transcript = "owner accepts duplicate risk (provider has no finality API)"
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone, Params: params,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceOwnerAttested,
				Transcript: transcript,
				Attestation: &idempotency.OwnerAttestation{
					Tenant: "t", Namespace: ns, Op: "lc-13", Provider: "acme",
					ParamsDigest: idempotency.DigestParams(params),
					FirstAttempt: 1, MaxAttempts: 2, AttestedBy: "owner",
				},
			},
		}
		if _, err := minirun.DoReconcile(ctx, s, spec, pol, req); err != nil {
			t.Fatalf("%s: DoReconcile: %v", name, err)
		}
		eff, err := s.Journal.Lookup(ctx, journalKey(spec.Op))
		if err != nil || !strings.Contains(eff.ResolvedEvidence, "duplicate-risk-accepted by owner") ||
			!strings.Contains(eff.ResolvedEvidence, transcript) {
			t.Fatalf("%s: record=%q err=%v", name, eff.ResolvedEvidence, err)
		}
	})

	t.Run("reconcile-attestation-drift", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-14")
		issued := map[string]string{"amount": "4999", "recipient": "mom-n-pop"}
		drifted := map[string]string{"amount": "5999", "recipient": "mom-n-pop"}
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone, Params: drifted,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceOwnerAttested,
				Transcript: "owner accepts duplicate risk",
				Attestation: &idempotency.OwnerAttestation{
					Tenant: "t", Namespace: ns, Op: "lc-14", Provider: "acme",
					ParamsDigest: idempotency.DigestParams(issued),
					FirstAttempt: 1, MaxAttempts: 2, AttestedBy: "owner",
				},
			},
		}
		if _, err := minirun.DoReconcile(ctx, s, spec, pol, req); err == nil ||
			!strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("%s: drifted attestation moved: %v", name, err)
		}
		stillUnknown(t, s, spec.Op)
	})

	t.Run("reconcile-window-future", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-15")
		params := map[string]string{"amount": "4999"}
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone, Params: params,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceOwnerAttested,
				Transcript: "owner accepts duplicate risk",
				Attestation: &idempotency.OwnerAttestation{
					Tenant: "t", Namespace: ns, Op: "lc-15", Provider: "acme",
					ParamsDigest: idempotency.DigestParams(params),
					FirstAttempt: 2, MaxAttempts: 2, AttestedBy: "owner",
				},
			},
		}
		if _, err := minirun.DoReconcile(ctx, s, spec, pol, req); err == nil {
			t.Fatalf("%s: future-window attestation moved", name)
		}
		stillUnknown(t, s, spec.Op)
	})

	t.Run("reconcile-revoked", func(t *testing.T) {
		s, pol := newStores(), &togglePolicy{allow: true}
		spec := unknownOp(t, s, "lc-16")
		gen := k6Gen(t, ctx, s, spec.Op)
		pol.set(false)
		req := minirun.ReconcileRequest{
			Provider: "acme", Caps: idempotency.IdempotencyNone,
			Evidence: idempotency.ReconcileEvidence{
				Provider: "acme", Key: "K", Type: idempotency.EvidenceAuthoritativeAbsent,
				Transcript: "finality: key K covered; nothing accepted or pending",
			},
		}
		if _, err := minirun.DoReconcile(ctx, s, spec, pol, req); err == nil {
			t.Fatalf("%s: revoked reconcile allowed", name)
		}
		stillUnknown(t, s, spec.Op)
		if got := k6Gen(t, ctx, s, spec.Op); got != gen {
			t.Fatalf("%s: denied reconcile churned fence %d→%d", name, gen, got)
		}
		if !auditHas(readAudit(s), "effect.denied", spec.Op.Key) {
			t.Fatalf("%s: no effect.denied audit", name)
		}
	})
}

// bundleDecision builds a valid bundle input (single construction site).
func bundleDecision(op minirun.Key, attempt int, outcome, evidence string, gen int64) minirun.AtomicDecision {
	return minirun.AtomicDecision{
		Op: op, Attempt: attempt, Outcome: outcome, Evidence: evidence,
		FenceGeneration: gen, Actor: "op",
		AuditDetails: map[string]string{"op": op.Key, "outcome": outcome, "http_calls": "0"},
		Audit: minirun.AuditRef{
			Object:      idempotency.ProviderKey(op.Tenant, op.Namespace, op.Key),
			Correlation: idempotency.Join(op.Tenant, op.Namespace, op.Key, "attempt-1"),
			Provenance:  "kernel/minirun",
		},
	}
}

// receiptCount lists one op's receipts (single-decision assertions).
func receiptCount(t *testing.T, ctx context.Context, s *minirun.Stores, op minirun.Key) int {
	t.Helper()
	rs, err := s.Receipts.List(ctx, op.Tenant, op.Namespace, op.Key)
	if err != nil {
		t.Fatalf("receipt list: %v", err)
	}
	return len(rs)
}

// decidedCount counts one op's effect.decided audits (single-decision
// assertions, key-filtered like auditHas).
func decidedCount(events []audit.Event, opKey string) int {
	n := 0
	for _, e := range events {
		if e.Action == "effect.decided" && e.Details["op"] == opKey {
			n++
		}
	}
	return n
}

// CheckAtomicRace pins the closure-1 binding in both orders through
// the PUBLIC bundle API (both legs): a stale fence refuses with
// ErrFenced and zero new writes; a same-fence double-decide stands
// down with ErrBadTransition and a single decision; a concurrent
// double-decide elects exactly one winner. (The deterministic
// in-tx pause-between interleave lives in pgstore's same-package
// suite, which owns the beforeDecide seam.)
func CheckAtomicRace(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "race-" + name
	key := func(k string) minirun.Key { return minirun.Key{Tenant: "t", Namespace: ns, Key: k} }

	t.Run("stale-gen-refused", func(t *testing.T) {
		s := newStores()
		op := key("rc-1")
		if _, _, err := s.Idempotency.Claim(ctx, k6Key(op), time.Millisecond); err != nil {
			t.Fatalf("%s: claim: %v", name, err)
		}
		time.Sleep(5 * time.Millisecond)
		if _, err := s.Journal.Open(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: begin: %v", name, err)
		}
		// Adopter commits first under the advanced fence.
		adopted, err := s.Idempotency.Adopt(ctx, k6Key(op), time.Minute)
		if err != nil {
			t.Fatalf("%s: adopt: %v", name, err)
		}
		if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "adopter-wins", adopted.Generation)); err != nil {
			t.Fatalf("%s: adopter decide: %v", name, err)
		}
		// Old worker's stale fence refuses with zero new writes.
		if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "stale", adopted.Generation-1)); !errors.Is(err, idempotency.ErrFenced) {
			t.Fatalf("%s: stale decide err=%v", name, err)
		}
		if n := receiptCount(t, ctx, s, op); n != 1 {
			t.Fatalf("%s: receipts=%d, want 1", name, n)
		}
		if n := decidedCount(readAudit(s), op.Key); n != 1 {
			t.Fatalf("%s: decided audits=%d, want 1", name, n)
		}
		eff, _ := s.Journal.Lookup(ctx, journalKey(op))
		if eff.State != journal.StateConfirmed {
			t.Fatalf("%s: state=%s", name, eff.State)
		}
	})

	t.Run("same-gen-double-decide", func(t *testing.T) {
		s := newStores()
		op := key("rc-2")
		held, out, err := s.Idempotency.Claim(ctx, k6Key(op), time.Minute)
		if err != nil || !held {
			t.Fatalf("%s: claim: %v %v", name, held, err)
		}
		if _, err := s.Journal.Open(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: begin: %v", name, err)
		}
		if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "first", out.Generation)); err != nil {
			t.Fatalf("%s: first decide: %v", name, err)
		}
		var badTx *journal.ErrBadTransition
		if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateFailed, "second", out.Generation)); !errors.As(err, &badTx) {
			t.Fatalf("%s: second decide err=%v (%T)", name, err, err)
		}
		if n := receiptCount(t, ctx, s, op); n != 1 {
			t.Fatalf("%s: receipts=%d, want 1", name, n)
		}
		rs, _ := s.Receipts.List(ctx, op.Tenant, op.Namespace, op.Key)
		if rs[0].Outcome != journal.StateConfirmed || rs[0].Evidence["evidence"] != "first" {
			t.Fatalf("%s: receipt=%+v (first wins)", name, rs[0])
		}
	})

	t.Run("concurrent-double-decide", func(t *testing.T) {
		s := newStores()
		op := key("rc-3")
		held, out, err := s.Idempotency.Claim(ctx, k6Key(op), time.Minute)
		if err != nil || !held {
			t.Fatalf("%s: claim: %v %v", name, held, err)
		}
		if _, err := s.Journal.Open(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: begin: %v", name, err)
		}
		start := make(chan struct{})
		errs := make(chan error, 2)
		for i := 0; i < 2; i++ {
			go func(i int) {
				<-start
				outcome := journal.StateConfirmed
				if i == 1 {
					outcome = journal.StateFailed
				}
				errs <- s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, outcome, "racer", out.Generation))
			}(i)
		}
		close(start)
		var wins, stands int
		for i := 0; i < 2; i++ {
			err := <-errs
			if err == nil {
				wins++
				continue
			}
			var badTx *journal.ErrBadTransition
			if errors.As(err, &badTx) {
				stands++
				continue
			}
			t.Fatalf("%s: racer err=%v (%T)", name, err, err)
		}
		if wins != 1 || stands != 1 {
			t.Fatalf("%s: wins=%d stands=%d", name, wins, stands)
		}
		if n := receiptCount(t, ctx, s, op); n != 1 {
			t.Fatalf("%s: receipts=%d, want 1", name, n)
		}
	})
}

// CheckAtomicCrash pins defined recovery when the bundle fails
// mid-sequence. PG is one transaction: ANY failure rolls back to
// zero writes (K5 unmoved, no receipt, no audit) and a clean redrive
// commits. Memory is mutex-serialized but NOT transactional: a late
// failure surfaces the error with K5 already decided, and redrive
// stands down on the recorded decision. DIVERGENT mechanics, ONE
// shared invariant: no failure mode duplicates a decision or
// silently succeeds.
func CheckAtomicCrash(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "crash-" + name
	key := func(k string) minirun.Key { return minirun.Key{Tenant: "t", Namespace: ns, Key: k} }
	stage := func(t *testing.T, s *minirun.Stores, op minirun.Key) int64 {
		t.Helper()
		held, out, err := s.Idempotency.Claim(ctx, k6Key(op), time.Minute)
		if err != nil || !held {
			t.Fatalf("%s: claim: %v %v", name, held, err)
		}
		if _, err := s.Journal.Open(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: open: %v", name, err)
		}
		if _, err := s.Journal.BeginAttempt(ctx, journalKey(op)); err != nil {
			t.Fatalf("%s: begin: %v", name, err)
		}
		return out.Generation
	}

	t.Run("receipt-conflict", func(t *testing.T) {
		s := newStores()
		op := key("cc-1")
		gen := stage(t, s, op)
		// A pre-seated receipt (a partial past write) makes the
		// bundle receipt step fail mid-sequence.
		seed := minirun.Receipt{Outcome: journal.StateConfirmed, Evidence: map[string]string{}, At: time.Now(), Actor: "op"}
		if err := s.Receipts.Append(ctx, minirun.ReceiptKey{Tenant: op.Tenant, Namespace: op.Namespace, Op: op.Key, Attempt: 1}, seed); err != nil {
			t.Fatalf("%s: seed: %v", name, err)
		}
		err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "x", gen))
		if err == nil || !strings.Contains(err.Error(), "receipt") {
			t.Fatalf("%s: err=%v", name, err)
		}
		eff, _ := s.Journal.Lookup(ctx, journalKey(op))
		if name == "pg" && eff.State != journal.StateAttempting {
			t.Fatalf("%s: pg must roll back K5, state=%s", name, eff.State)
		}
		if name == "memory" && eff.State != journal.StateConfirmed {
			t.Fatalf("%s: memory decides-then-fails, state=%s", name, eff.State)
		}
		// Redrive never duplicates: the conflict persists (fail
		// closed), and exactly one receipt exists (the seed).
		if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "x", gen)); err == nil {
			t.Fatalf("%s: redrive silently succeeded", name)
		}
		if n := receiptCount(t, ctx, s, op); n != 1 {
			t.Fatalf("%s: receipts=%d, want 1", name, n)
		}
	})

	t.Run("audit-poison", func(t *testing.T) {
		s := newStores()
		op := key("cc-2")
		gen := stage(t, s, op)
		poisoned := bundleDecision(op, 1, journal.StateConfirmed, "x", gen)
		poisoned.AuditDetails["note"] = "nul\x00byte"
		if err := s.Atomic.DecideAtomic(ctx, poisoned); err == nil {
			t.Fatalf("%s: poisoned decide silently succeeded", name)
		}
		eff, _ := s.Journal.Lookup(ctx, journalKey(op))
		if name == "pg" {
			if eff.State != journal.StateAttempting {
				t.Fatalf("%s: pg must roll back K5, state=%s", name, eff.State)
			}
			if n := receiptCount(t, ctx, s, op); n != 0 {
				t.Fatalf("%s: pg must roll back receipt, n=%d", name, n)
			}
			// Clean redrive commits (defined recovery).
			if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "clean", gen)); err != nil {
				t.Fatalf("%s: clean redrive: %v", name, err)
			}
			if n := receiptCount(t, ctx, s, op); n != 1 {
				t.Fatalf("%s: receipts=%d, want 1", name, n)
			}
			if n := decidedCount(readAudit(s), op.Key); n != 1 {
				t.Fatalf("%s: decided audits=%d, want 1", name, n)
			}
		} else {
			// Memory decided before the audit failed; redrive
			// stands down on the recorded decision (no dup).
			if eff.State != journal.StateConfirmed {
				t.Fatalf("%s: memory decides-then-fails, state=%s", name, eff.State)
			}
			var badTx *journal.ErrBadTransition
			if err := s.Atomic.DecideAtomic(ctx, bundleDecision(op, 1, journal.StateConfirmed, "clean", gen)); !errors.As(err, &badTx) {
				t.Fatalf("%s: redrive err=%v (%T)", name, err, err)
			}
			if n := receiptCount(t, ctx, s, op); n != 1 {
				t.Fatalf("%s: receipts=%d, want 1", name, n)
			}
		}
	})
}

// CheckSuccessReadbacks closes the §9 gap: success paths persist
// readable evidence, not just nil errors. DoEffect success reads
// back its receipt (outcome/evidence/actor/digest) and its decided
// audit; Tick success replays the recorded value with duplicate set
// (replay reads, never rewrites); Batch success replays the
// identical report with duplicate set.
func CheckSuccessReadbacks(t *testing.T, name string, newStores func() *minirun.Stores, readAudit func(*minirun.Stores) []audit.Event) {
	t.Helper()
	ctx := context.Background()
	ns := "rb-" + name

	t.Run("effect", func(t *testing.T) {
		s := newStores()
		op := minirun.Key{Tenant: "t", Namespace: ns, Key: "rb-1"}
		spec := minirun.EffectSpec{
			Op: op, Perm: authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"},
			Actor: "op", Lease: time.Minute,
		}
		if err := minirun.DoEffect(ctx, s, spec, func(minirun.AttemptCtx) (string, string, error) {
			return journal.StateConfirmed, "rcpt-9", nil
		}); err != nil {
			t.Fatalf("%s: DoEffect: %v", name, err)
		}
		rs, err := s.Receipts.List(ctx, op.Tenant, op.Namespace, op.Key)
		if err != nil || len(rs) != 1 {
			t.Fatalf("%s: receipts=%+v err=%v", name, rs, err)
		}
		r := rs[0]
		if r.Outcome != journal.StateConfirmed || r.Evidence["evidence"] != "rcpt-9" || r.Actor != "op" {
			t.Fatalf("%s: receipt=%+v", name, r)
		}
		if want := minirun.EffectDigest(op, 1, journal.StateConfirmed, "rcpt-9"); r.Digest != want {
			t.Fatalf("%s: digest=%q want %q", name, r.Digest, want)
		}
		found := false
		for _, e := range readAudit(s) {
			if e.Action == "effect.decided" && e.Details["op"] == op.Key {
				found = true
				if e.Details["outcome"] != journal.StateConfirmed || e.Details["http_calls"] != "0" {
					t.Fatalf("%s: decided details=%v", name, e.Details)
				}
			}
		}
		if !found {
			t.Fatalf("%s: no effect.decided audit for %s", name, op.Key)
		}
	})

	t.Run("tick", func(t *testing.T) {
		s := newStores()
		pol := minirun.TickPolicy{Await: time.Second, Lease: time.Minute, MaxDuration: time.Minute}
		val, dup, err := minirun.Tick(ctx, s, "t", ns, "rb-tick", "op", pol,
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("v9"), nil })
		if err != nil || dup || string(val) != "v9" {
			t.Fatalf("%s: tick val=%q dup=%v err=%v", name, val, dup, err)
		}
		if !auditHas(readAudit(s), "tick.completed", "rb-tick") {
			t.Fatalf("%s: no tick.completed audit", name)
		}
		// Replay reads the recorded value (never rewrites).
		val2, dup2, err := minirun.Tick(ctx, s, "t", ns, "rb-tick", "op", pol,
			func(minirun.HandlerCtx) ([]byte, error) { return []byte("OTHER"), nil })
		if err != nil || !dup2 || string(val2) != "v9" {
			t.Fatalf("%s: replay val=%q dup=%v err=%v", name, val2, dup2, err)
		}
	})

	t.Run("batch", func(t *testing.T) {
		s := newStores()
		items := []minirun.Item{{ID: "i-1"}, {ID: "i-2"}}
		pol := minirun.BatchPolicy{MaxItems: 10, Lease: time.Minute, OnError: minirun.OnErrorAbort, MaxDuration: time.Minute, ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1}
		h := func(minirun.HandlerCtx, minirun.Item) error { return nil }
		rep, dup, err := minirun.RunBatch(ctx, s, "t", ns, "rb-batch", items, pol, "op", h)
		if err != nil || dup || rep.Completed != 2 || rep.Total != 2 {
			t.Fatalf("%s: batch rep=%+v dup=%v err=%v", name, rep, dup, err)
		}
		if !auditHas(readAudit(s), "batch.completed", "rb-batch") {
			t.Fatalf("%s: no batch.completed audit", name)
		}
		// Replay returns the identical report with duplicate set.
		rep2, dup2, err := minirun.RunBatch(ctx, s, "t", ns, "rb-batch", items, pol, "op", h)
		if err != nil || !dup2 {
			t.Fatalf("%s: replay dup=%v err=%v", name, dup2, err)
		}
		if rep2.Completed != 2 || len(rep2.Done) != 2 || len(rep2.Errors) != 0 {
			t.Fatalf("%s: replay rep=%+v", name, rep2)
		}
	})
}
