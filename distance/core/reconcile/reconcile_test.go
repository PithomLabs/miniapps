package reconcile

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
	idSeq    atomic.Int64
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := db.Migrate(ctx, dsn); err != nil {
			poolErr = err
			return
		}
		pool, poolErr = pgxpool.New(ctx, dsn)
	})
	if poolErr != nil {
		t.Fatalf("pool: %v", poolErr)
	}
	return pool
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

func mk(t *testing.T, prefix string) string {
	t.Helper()
	n := idSeq.Add(1)
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, t.Name())
	return fmt.Sprintf("%s_%s_%d", prefix, name, n)
}

func testReconciler(t *testing.T, p *pgxpool.Pool, fp *FakeProvider) (*Reconciler, *store.Store) {
	t.Helper()
	s := store.New(p)
	client, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return &Reconciler{
		Pool: p, Store: s, Claims: idempotency.NewMemory(), Provider: fp,
		Client: client, Auth: auth.CoreTenantAuth{Store: s}, AdoptTTL: time.Minute,
	}, s
}

func fixtureEffect(t *testing.T, s *store.Store) (tenant, effectID, key string) {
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
	if err := s.SetEffectOutcome(ctx, tenant, ef.ID, store.EffectUnknown, "u0"); err != nil {
		t.Fatal(err)
	}
	return tenant, ef.ID, key
}

func TestAppliedResolvesDone(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Caps: idempotency.IdempotencySupported, Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"applied":true,"ref":"bk_9"}`, Applied: true, Ref: "bk_9"}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != store.EffectDone || res.OutcomeRef != "bk_9" {
		t.Fatalf("resolution: %+v", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileApplied || rec.Transcript == "" {
		t.Fatalf("record: %+v %v", rec, err)
	}
	// Reconciler never touches execution keys on terminal paths.
	_, err = r.Claims.Lookup(ctx, idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key})
	if err != idempotency.ErrNoClaim {
		t.Fatalf("claim touched: %v", err)
	}
	if len(fp.JournalSnapshot()) != 1 {
		t.Fatalf("provider queried %d times", len(fp.JournalSnapshot()))
	}
}

func TestTerminalResolvesFailed(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"error":"slot-taken"}`, TerminalFailure: true, Ref: "slot-taken"}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != store.EffectFailed {
		t.Fatalf("resolution: %+v", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileTerminal {
		t.Fatalf("record: %+v %v", rec, err)
	}
}

func TestIdempotentSafeAuthorizesRetry(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Caps: idempotency.IdempotencySupported, Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Minute); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"ambiguous":true}`,
		Type: idempotency.EvidenceIdempotentSafe}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" || res.RetryAfter <= 0 {
		t.Fatalf("resolution: %+v", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileAuthorizedRetry || rec.Generation != 1 {
		t.Fatalf("record: %+v %v", rec, err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'effect.execute'
		AND args->>'effect_id' = $1`, ef).Scan(&n); err != nil || n != 1 {
		t.Fatalf("re-enqueue: %d %v", n, err)
	}
}

func TestCapabilitiesRefused(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Caps: idempotency.IdempotencyNone, Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"ambiguous":true}`,
		Type: idempotency.EvidenceIdempotentSafe}}
	if _, err := r.ReconcileEffect(ctx, tn, ef); err == nil {
		t.Fatal("unbacked safe-claim authorized")
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileRefused {
		t.Fatalf("record: %+v %v", rec, err)
	}
}

func TestAuthoritativeAbsentNeedsQuiescence(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Hour); err != nil || !held {
		t.Fatal(err)
	}
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	absent := Transcript{Raw: `{"final":"absent"}`, Type: idempotency.EvidenceAuthoritativeAbsent}
	fp.Scripts[opKey] = []Transcript{absent, absent}
	if _, err := r.ReconcileEffect(ctx, tn, ef); err == nil {
		t.Fatal("authorized without quiescence")
	}
}

func TestQuiescenceAfterExpiry(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	r.AdoptTTL = 50 * time.Millisecond
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Millisecond); err != nil || !held {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"final":"absent"}`,
		Type: idempotency.EvidenceAuthoritativeAbsent}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" {
		t.Fatalf("resolution: %+v", res)
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef)
	if err != nil || rec.EvidenceType != store.ReconcileAuthorizedRetry || rec.Generation != 2 {
		t.Fatalf("record: %+v %v", rec, err)
	}
}

func TestOwnerAttestedBindsParams(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Scripts: map[string][]Transcript{}}
	r, s := testReconciler(t, p, fp)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, ef, key := fixtureEffect(t, s)
	claimKey := idempotency.Key{Tenant: tn, Namespace: worker.EffectClaimNamespace, Key: key}
	if held, _, err := r.Claims.Claim(ctx, claimKey, time.Minute); err != nil || !held {
		t.Fatalf("seed claim: %v %v", held, err)
	}
	params := map[string]string{"kind": "book", "idempotency_key": key}
	digest := idempotency.DigestParams(params)
	opKey := idempotency.ProviderKey(tn, worker.EffectClaimNamespace, key)
	good := idempotency.OwnerAttestation{Tenant: tn, Namespace: worker.EffectClaimNamespace,
		Op: "effect", Provider: "fake", ParamsDigest: digest,
		FirstAttempt: 1, MaxAttempts: 3, AttestedBy: "owner-test"}
	fp.Scripts[opKey] = []Transcript{{Raw: `{"attested":true}`,
		Type: idempotency.EvidenceOwnerAttested, Attestation: &good}}
	res, err := r.ReconcileEffect(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "" {
		t.Fatalf("attested should authorize retry, got %+v", res)
	}
	bad := good
	bad.ParamsDigest = "00"
	fp.Scripts[opKey] = []Transcript{{Raw: `{"attested":true}`,
		Type: idempotency.EvidenceOwnerAttested, Attestation: &bad}}
	if _, err := r.ReconcileEffect(ctx, tn, ef); err == nil {
		t.Fatal("tampered attestation authorized")
	}
}

func TestNotificationReconcileEndToEnd(t *testing.T) {
	p := testPool(t)
	fp := &FakeProvider{Caps: idempotency.IdempotencySupported, Scripts: map[string][]Transcript{}}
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
	if err := s.SetNotificationOutcome(ctx, tn, nf.ID, "unknown", "u0"); err != nil {
		t.Fatal(err)
	}
	opKey := idempotency.ProviderKey(tn, worker.NotifyClaimNamespace, nf.ID)
	fp.Scripts[opKey] = []Transcript{{Raw: `{"applied":true}`, Applied: true, Ref: "p9"}}
	res, err := r.ReconcileNotification(ctx, tn, nf.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Domain-native vocabulary (the worker applies it verbatim).
	if res.Status != "delivered" || res.OutcomeRef != "p9" {
		t.Fatalf("resolution: %+v", res)
	}
}
