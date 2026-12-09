// Package kerneltest is the bounded conformance suite for the
// frozen Kernel v0 contract (roadmap8.3 §3.7): every Check*
// function asserts the OBSERVABLE semantics one primitive promises,
// independent of implementation. Memory implementations and the
// canonical Postgres adapter BOTH run these suites — a Miniapp (or
// a future adapter author) proves conformance by going green, not by
// code inspection. This package tests the named eight-primitive
// contract only; it is not a general testing framework.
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
	"github.com/PithomLabs/miniapp-studio/kernel/identity"
	"github.com/PithomLabs/miniapp-studio/kernel/tenant"
)

// CheckIdentity pins K1: propagation round-trips, absence fails
// closed, malformed identities are rejected, contexts don't leak.
func CheckIdentity(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := identity.Require(ctx); err == nil {
		t.Fatal("missing identity admitted")
	}
	a := identity.Identity{ID: "workload-a", Name: "Alpha"}
	b := identity.Identity{ID: "workload-b", Name: "Beta"}
	ctxA := identity.WithContext(ctx, a)
	got, ok := identity.FromContext(ctxA)
	if !ok || got != a {
		t.Fatalf("round trip = %+v, %v", got, ok)
	}
	if _, ok := identity.FromContext(ctx); ok {
		t.Fatal("parent context polluted")
	}
	if _, ok := identity.FromContext(identity.WithContext(ctx, b)); !ok {
		t.Fatal("second identity missing")
	}
	req, err := identity.Require(ctxA)
	if err != nil || req != a {
		t.Fatalf("require = %+v, %v", req, err)
	}
	for _, bad := range []identity.Identity{{}, {ID: "x\x00y"}, {ID: string(make([]byte, 129))}} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("identity %+v accepted", bad)
		}
		if _, err := identity.Require(identity.WithContext(ctx, bad)); err == nil {
			t.Fatalf("Require admitted %+v", bad)
		}
	}
}

// CheckTenant pins K2: same propagation contract as K1 with tenant
// semantics; untrusted (empty/malformed) IDs are refused, never
// defaulted.
func CheckTenant(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := tenant.Require(ctx); err == nil {
		t.Fatal("missing tenant admitted")
	}
	a := tenant.Tenant{ID: "tenant-a"}
	got, ok := tenant.FromContext(tenant.WithContext(ctx, a))
	if !ok || got != a {
		t.Fatalf("round trip = %+v, %v", got, ok)
	}
	if _, ok := tenant.FromContext(ctx); ok {
		t.Fatal("parent context polluted")
	}
	for _, bad := range []tenant.Tenant{{}, {ID: ""}, {ID: "t\x00x"}} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("tenant %+v accepted", bad)
		}
	}
}

// errPolicy is a Policy that always errors (conformance probe: errors
// must deny, never allow or panic).
type errPolicy struct{}

func (errPolicy) Allows(context.Context, authz.Permission) (bool, error) {
	return true, fmt.Errorf("boom")
}

// CheckAuthz pins K3 over any Policy implementation factory:
// exact-match allow, default deny, nil-policy deny, malformed deny,
// erroring-policy deny.
func CheckAuthz(t *testing.T, name string, pol authz.Policy) {
	t.Helper()
	ctx := context.Background()
	allow := authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "send"}
	if err := authz.Check(ctx, pol, allow); err != nil {
		t.Fatalf("%s: listed grant denied: %v", name, err)
	}
	for _, tc := range []struct {
		diff string
		perm authz.Permission
	}{
		{"subject", authz.Permission{Subject: "stranger", Object: "campaign:7", Operation: "send"}},
		{"object", authz.Permission{Subject: "owner", Object: "campaign:8", Operation: "send"}},
		{"operation", authz.Permission{Subject: "owner", Object: "campaign:7", Operation: "delete"}},
	} {
		if err := authz.Check(ctx, pol, tc.perm); err == nil {
			t.Fatalf("%s: %s mismatch allowed", name, tc.diff)
		}
	}
	if err := authz.Check(ctx, authz.DenyAll{}, allow); err == nil {
		t.Fatalf("%s: DenyAll allowed", name)
	}
	if err := authz.Check(ctx, nil, allow); err == nil {
		t.Fatalf("%s: nil policy allowed", name)
	}
	// Typed-nil: a non-nil interface holding a nil pointer must
	// deny, never panic (L2 reflect guard).
	var typedNil *authz.StaticPolicy
	if err := authz.Check(ctx, typedNil, allow); err == nil {
		t.Fatalf("%s: typed-nil policy allowed", name)
	} else if !strings.Contains(err.Error(), "denied") {
		t.Fatalf("%s: typed-nil err=%v", name, err)
	}
	if err := authz.Check(ctx, errPolicy{}, allow); err == nil {
		t.Fatalf("%s: erroring policy allowed", name)
	} else if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("%s: error cause lost: %v", name, err)
	}
	for _, bad := range []authz.Permission{
		{}, {Subject: "o"}, {Subject: "o", Object: "x"}, {Subject: "o\x00", Object: "x", Operation: "y"},
	} {
		if err := authz.Check(ctx, pol, bad); err == nil {
			t.Fatalf("%s: malformed %+v allowed", name, bad)
		}
	}
}

// CheckAuditSink pins K4 over any Sink plus a reader: valid events
// append and read back byte-identical (fields + details + order);
// malformed events are refused before persistence.
func CheckAuditSink(t *testing.T, name string, sink audit.Sink, read func() []audit.Event) {
	t.Helper()
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Microsecond)
	mk := func(i int) audit.Event {
		return audit.Event{Tenant: "t", Actor: "op", Action: fmt.Sprintf("act-%d", i),
			Outcome: "ok", Details: map[string]string{"k": fmt.Sprintf("v-%d", i)},
			At: base.Add(time.Duration(i) * time.Second)}
	}
	for i := 0; i < 3; i++ {
		if err := sink.Append(ctx, mk(i)); err != nil {
			t.Fatalf("%s: append %d: %v", name, i, err)
		}
	}
	got := read()
	if len(got) != 3 {
		t.Fatalf("%s: read %d events, want 3", name, len(got))
	}
	for i, e := range got {
		want := mk(i)
		if e.Tenant != want.Tenant || e.Actor != want.Actor || e.Action != want.Action ||
			e.Outcome != want.Outcome || e.Details["k"] != want.Details["k"] ||
			!e.At.Equal(want.At) {
			t.Fatalf("%s: event %d = %+v, want %+v", name, i, e, want)
		}
		// Legacy-shaped rows surface empty M5 fields (absence of
		// legacy drift — never garbage, never backfilled).
		if e.Object != "" || e.CorrelationID != "" || e.Provenance != "" || e.Digest != "" {
			t.Fatalf("%s: legacy event %d carries new fields: %+v", name, i, e)
		}
	}
	// Typed rows round-trip identically.
	typed := mk(9)
	typed.Object, typed.CorrelationID, typed.Provenance = "t/ns/op-1", "t/ns/op-1/attempt-1", "kernel/minirun"
	typed.Digest = strings.Repeat("ab", 32)
	if err := sink.Append(ctx, typed); err != nil {
		t.Fatalf("%s: typed append: %v", name, err)
	}
	got4 := read()
	if len(got4) != 4 {
		t.Fatalf("%s: read %d events, want 4", name, len(got4))
	}
	last := got4[3]
	if last.Object != typed.Object || last.CorrelationID != typed.CorrelationID ||
		last.Provenance != typed.Provenance || last.Digest != typed.Digest {
		t.Fatalf("%s: typed round trip = %+v", name, last)
	}
	for _, bad := range []audit.Event{
		{}, {Tenant: "t", Actor: "a", Action: "x", Outcome: "ok"},
		{Tenant: "t", Actor: "a", Action: "x", Outcome: "ok", At: base, Details: map[string]string{"k\x00": "v"}},
		{Tenant: "t", Actor: "a", Action: "x", Outcome: "ok", At: base, Digest: "zz"},
		{Tenant: "t", Actor: "a", Action: "x", Outcome: "ok", At: base, Digest: strings.Repeat("ab", 31)},
		{Tenant: "t", Actor: "a", Action: "x", Outcome: "ok", At: base, Object: "o\x00"},
	} {
		if err := sink.Append(ctx, bad); err == nil {
			t.Fatalf("%s: malformed event accepted: %+v", name, bad)
		}
	}
	if len(read()) != 4 {
		t.Fatalf("%s: refused append persisted rows", name)
	}
	// M3 alias pin: mutating a returned Details map corrupts
	// nothing (the sink copies out; the review's [R] probe).
	got4[0].Details["k"] = "MUTATED"
	again := read()
	if again[0].Details["k"] != "v-0" {
		t.Fatalf("%s: returned Details aliases the sink: %q", name, again[0].Details["k"])
	}
}

// CheckIdempotencyStore pins K6 over any Store: first claim wins,
// losers read the winner's outcome, results replay byte-identical,
// double-decide fails, unknown keys report ErrNoClaim, concurrent
// claims settle exactly one winner, and tenant/namespace isolate.
func CheckIdempotencyStore(t *testing.T, name string, newStore func() idempotency.Store) {
	t.Helper()
	ctx := context.Background()
	st := newStore()
	k := idempotency.Key{Tenant: "t-" + name, Namespace: "ns", Key: "op-1"}
	held, _, err := st.Claim(ctx, k, time.Minute)
	if err != nil || !held {
		t.Fatalf("%s: first claim held=%v err=%v", name, held, err)
	}
	held2, _, err := st.Claim(ctx, k, time.Minute)
	if err != nil || held2 {
		t.Fatalf("%s: second claim held=%v err=%v", name, held2, err)
	}
	out, err := st.Lookup(ctx, k)
	if err != nil || out.Completed || out.Failed {
		t.Fatalf("%s: in-progress lookup = %+v, %v", name, out, err)
	}
	if err := st.Complete(ctx, k, []byte(`{"n":1}`)); err != nil {
		t.Fatalf("%s: complete: %v", name, err)
	}
	out, err = st.Lookup(ctx, k)
	if err != nil || !out.Completed || string(out.Result) != `{"n":1}` {
		t.Fatalf("%s: replay = %+v, %v", name, out, err)
	}
	if err := st.Complete(ctx, k, []byte(`{"n":2}`)); err == nil {
		t.Fatalf("%s: double complete accepted", name)
	}
	if err := st.Fail(ctx, k, "late"); err == nil {
		t.Fatalf("%s: fail-after-complete accepted", name)
	}
	fk := idempotency.Key{Tenant: "t-" + name, Namespace: "ns", Key: "op-fail"}
	if held, _, err := st.Claim(ctx, fk, time.Minute); err != nil || !held {
		t.Fatalf("%s: fail-path claim: %v %v", name, held, err)
	}
	if err := st.Fail(ctx, fk, "provider down"); err != nil {
		t.Fatalf("%s: fail: %v", name, err)
	}
	fout, err := st.Lookup(ctx, fk)
	if err != nil || !fout.Failed || fout.ErrText != "provider down" {
		t.Fatalf("%s: failed lookup = %+v, %v", name, fout, err)
	}
	ghost := idempotency.Key{Tenant: "t-" + name, Namespace: "ns", Key: "ghost"}
	if _, err := st.Lookup(ctx, ghost); !errors.Is(err, idempotency.ErrNoClaim) {
		t.Fatalf("%s: ghost lookup = %v, want ErrNoClaim", name, err)
	}
	if err := st.Complete(ctx, ghost, []byte("x")); !errors.Is(err, idempotency.ErrNoClaim) {
		t.Fatalf("%s: ghost complete = %v, want ErrNoClaim", name, err)
	}
	// Isolation: same key, other tenant/namespace are independent.
	for _, other := range []idempotency.Key{
		{Tenant: "other-" + name, Namespace: "ns", Key: "op-1"},
		{Tenant: "t-" + name, Namespace: "other", Key: "op-1"},
	} {
		held, _, err := st.Claim(ctx, other, time.Minute)
		if err != nil || !held {
			t.Fatalf("%s: isolated claim %+v held=%v err=%v", name, other, held, err)
		}
	}
	// Malformed keys never claim.
	for _, bad := range []idempotency.Key{{}, {Tenant: "t"}, {Tenant: "t", Namespace: "n", Key: "k\x00"}} {
		if held, _, err := st.Claim(ctx, bad, time.Minute); held || err == nil {
			t.Fatalf("%s: malformed %+v held=%v err=%v", name, bad, held, err)
		}
	}
	// Concurrent claims: exactly one winner, all losers read it.
	rk := idempotency.Key{Tenant: "t-" + name, Namespace: "ns", Key: "race"}
	var wg sync.WaitGroup
	wins := make([]bool, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			held, _, err := st.Claim(ctx, rk, time.Minute)
			if err != nil {
				t.Errorf("%s: racer %d: %v", name, i, err)
				return
			}
			wins[i] = held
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
		t.Fatalf("%s: %d race winners, want 1", name, n)
	}
	// M3 alias pin: mutating a returned Result corrupts nothing
	// (Lookup copies out; Complete copies in).
	ak := idempotency.Key{Tenant: "t-" + name, Namespace: "ns", Key: "alias"}
	if held, _, err := st.Claim(ctx, ak, time.Minute); err != nil || !held {
		t.Fatalf("%s: alias claim held=%v err=%v", name, held, err)
	}
	if err := st.Complete(ctx, ak, []byte("res")); err != nil {
		t.Fatalf("%s: complete: %v", name, err)
	}
	aout, err := st.Lookup(ctx, ak)
	if err != nil {
		t.Fatalf("%s: lookup: %v", name, err)
	}
	for i := range aout.Result {
		aout.Result[i] = 'X'
	}
	out2, err := st.Lookup(ctx, ak)
	if err != nil || string(out2.Result) != "res" {
		t.Fatalf("%s: returned Result aliases the store: %q %v", name, out2.Result, err)
	}
}
