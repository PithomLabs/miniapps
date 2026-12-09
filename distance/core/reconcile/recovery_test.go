package reconcile

import (
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// fixturePendingEffect builds tenant/project/contact/conversation plus
// one PENDING effect (fixtureEffect marks unknown; recovery tests
// need the pre-execution state).
func fixturePendingEffect(t *testing.T, s *store.Store) (tenant, effectID, key string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tenant = mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tenant, "t"); err != nil {
		t.Fatal(err)
	}
	pr := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, pr, "p"); err != nil {
		t.Fatal(err)
	}
	ct := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, ct, "c"); err != nil {
		t.Fatal(err)
	}
	cv := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, cv, pr, ct); err != nil {
		t.Fatal(err)
	}
	key = mk(t, "key")
	ef, err := s.CreateEffect(ctx, tenant, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	return tenant, ef.ID, key
}

// TestPendingFastPathAdoptsFirst: pending + expired undecided claim
// recovers evidence-free — adopt (killing the zombie generation),
// lock + re-read (still pending ⇒ authorize never committed ⇒ the
// provider provably never ran), authorized-retry for the NEW
// generation, execution requeued. The provider is never queried:
// no scripts are installed, so any query fails loudly.
func TestPendingFastPathAdoptsFirst(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixturePendingEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	time.Sleep(20 * time.Millisecond)
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" || res.RetryAfter <= 0 {
		t.Fatalf("resolution: %+v (want deferred)", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileAuthorizedRetry || rec.Generation != 2 {
		t.Fatalf("record: %+v %v (want authorized-retry for adopted gen 2)", rec, err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'effect.execute'
		AND args->>'effect_id' = $1`, ef).Scan(&n); err != nil || n != 1 {
		t.Fatalf("re-enqueue: %d %v", n, err)
	}
	if got := fp.JournalSnapshot(); len(got) != 0 {
		t.Fatalf("fast path queried the provider %d times (must be evidence-free)", len(got))
	}
	out, err := r.Claims.Lookup(ctx, claimKey)
	if err != nil || out.Generation != 2 || out.Completed || out.Failed {
		t.Fatalf("adoption: %+v %v (want live gen 2, undecided)", out, err)
	}
}

// TestStaleAbsentRefuses: stale UNKNOWN + authoritative absence with
// proven quiescence ⇒ refused without execution (observation-first).
// The K6 key stays undecided throughout: the reconciler observes and
// records, never decides execution keys.
func TestStaleAbsentRefuses(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	got, err := s.GetEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1
		WHERE id = $1 AND tenant_id = $2`, got.ConversationID, tn); err != nil {
		t.Fatal(err)
	}
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	time.Sleep(20 * time.Millisecond)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"final":"absent"}`, Ref: "absent-1",
		Type: idempotency.EvidenceAuthoritativeAbsent}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != store.EffectRefused {
		t.Fatalf("resolution: %+v (want refused)", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileStaleRefused {
		t.Fatalf("record: %+v %v", rec, err)
	}
	out, err := r.Claims.Lookup(ctx, claimKey)
	if err != nil {
		t.Fatal(err)
	}
	if out.Completed || out.Failed {
		t.Fatalf("reconciler decided the key: %+v", out)
	}
}

// TestStaleAppliedDone: stale UNKNOWN + provider-confirmed applied ⇒
// done. Staleness forbids RE-execution, never forbids recording the
// provider's observed truth.
func TestStaleAppliedDone(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	got, err := s.GetEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1
		WHERE id = $1 AND tenant_id = $2`, got.ConversationID, tn); err != nil {
		t.Fatal(err)
	}
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"applied":true}`, Applied: true, Ref: "bk_late"}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != store.EffectDone || res.OutcomeRef != "bk_late" {
		t.Fatalf("resolution: %+v", res)
	}
}

// TestStaleIdempotentSafeStaysUnknown: stale UNKNOWN + idempotent-safe
// evidence stays UNKNOWN. Safe-to-retry permits re-execution but
// proves nothing — and retry is forbidden for stale effects — so
// insufficient evidence defers with no grant and no record.
func TestStaleIdempotentSafeStaysUnknown(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Caps: idempotency.IdempotencySupported, Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	got, err := s.GetEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1
		WHERE id = $1 AND tenant_id = $2`, got.ConversationID, tn); err != nil {
		t.Fatal(err)
	}
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"ambiguous":true}`,
		Type: idempotency.EvidenceIdempotentSafe}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" || res.RetryAfter <= 0 {
		t.Fatalf("resolution: %+v (want deferred UNKNOWN)", res)
	}
	if _, err := s.LatestReconcile(ctx, tn, "effect", ef); err == nil {
		t.Fatal("stale deferral recorded evidence (must stay silent)")
	}
	if got, _ := s.GetEffect(ctx, tn, ef); got.Status != store.EffectUnknown {
		t.Fatalf("stale effect moved to %s", got.Status)
	}
}

// TestRecoveryBudgetTerminates: past RecoveryMaxAttempts recorded
// evaluations, recovery stops granting and goes terminal failed with
// ReconcileRecoveryExhausted history — bounded loops, never silent
// drops, never infinite churn.
func TestRecoveryBudgetTerminates(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixturePendingEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	time.Sleep(20 * time.Millisecond)
	for i := 0; i < RecoveryMaxAttempts; i++ {
		id, err := store.NewID("rc")
		if err != nil {
			t.Fatal(err)
		}
		// Non-grant history (dedup only matches authorized-retry).
		if _, err := s.RecordReconcile(ctx, tn, id, "effect", ef,
			"fake", "k", store.ReconcileRefused, "{}", "churn", 0); err != nil {
			t.Fatal(err)
		}
	}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != store.EffectFailed {
		t.Fatalf("resolution: %+v (want terminal failed)", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileRecoveryExhausted {
		t.Fatalf("record: %+v %v", rec, err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'effect.execute'
		AND args->>'effect_id' = $1`, ef).Scan(&n); err != nil || n != 0 {
		t.Fatalf("exhausted recovery requeued %d executions", n)
	}
}

// TestQueuedNotificationEvidenceRecovery: queued + expired claim
// recovers through provider evidence (never the fast path): an
// applied transcript resolves delivered with history.
func TestQueuedNotificationEvidenceRecovery(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	nf, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.NotifyClaimNamespace, Key: nf.ID}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	time.Sleep(20 * time.Millisecond)
	opKey := idempotency.ProviderKey(tn, worker.NotifyClaimNamespace, nf.ID)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"applied":true}`, Applied: true, Ref: "p9"}}
	res, err := r.ReconcileNotification(ctx, tn, nf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "delivered" || res.OutcomeRef != "p9" {
		t.Fatalf("resolution: %+v", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "notification", nf.ID)
	if err != nil || rec.EvidenceType != store.ReconcileApplied {
		t.Fatalf("record: %+v %v", rec, err)
	}
}

// TestAuthorizedAbandonsFastPath: authorized + expired claim abandons
// the evidence-free path for provider evidence (the holder may have
// executed) and reuses the recovery adoption as its quiescence proof:
// exactly one adoption (generation 2, never 3), one provider query,
// authorized-retry bound to the adopted generation, execution
// requeued. A second adoption against the live lease would fail the
// evaluation loudly instead of converging.
func TestAuthorizedAbandonsFastPath(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixturePendingEffect(t, s)
	first, _, err := s.TryAuthorizeEffect(ctx, tn, ef)
	if err != nil || !first {
		t.Fatalf("authorize flip: %v %v", first, err)
	}
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	time.Sleep(20 * time.Millisecond)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"final":"absent"}`,
		Type: idempotency.EvidenceAuthoritativeAbsent}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" || res.RetryAfter <= 0 {
		t.Fatalf("resolution: %+v (want deferred grant)", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileAuthorizedRetry || rec.Generation != 2 {
		t.Fatalf("record: %+v %v (want authorized-retry for adopted gen 2)", rec, err)
	}
	if got := fp.JournalSnapshot(); len(got) != 1 {
		t.Fatalf("provider queried %d times (evidence path must query once)", len(got))
	}
	out, err := r.Claims.Lookup(ctx, claimKey)
	if err != nil || out.Generation != 2 {
		t.Fatalf("adoption count: %+v %v (want exactly one adoption)", out, err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'effect.execute'
		AND args->>'effect_id' = $1`, ef).Scan(&n); err != nil || n != 1 {
		t.Fatalf("re-enqueue: %d %v", n, err)
	}
}

// TestPendingFastPathDedup: a standing authorized-retry for the live
// generation is reused, not re-adopted — duplicate recovery
// evaluations requeue without churning generations.
func TestPendingFastPathDedup(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixturePendingEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	time.Sleep(20 * time.Millisecond)
	id, err := store.NewID("rc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordReconcile(ctx, tn, id, "effect", ef,
		"fake", "k", store.ReconcileAuthorizedRetry, "{}", "standing", 1); err != nil {
		t.Fatal(err)
	}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" || res.RetryAfter <= 0 {
		t.Fatalf("resolution: %+v (want deferred)", res)
	}
	out, err := r.Claims.Lookup(ctx, claimKey)
	if err != nil || out.Generation != 1 {
		t.Fatalf("dedup adopted: %+v %v (generation must not advance)", out, err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'effect.execute'
		AND args->>'effect_id' = $1`, ef).Scan(&n); err != nil || n != 1 {
		t.Fatalf("re-enqueue: %d %v", n, err)
	}
}
