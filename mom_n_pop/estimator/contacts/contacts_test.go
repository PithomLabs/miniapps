package contacts

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
)

type allowAll struct{}

func (allowAll) Allows(context.Context, authz.Permission) (bool, error) { return true, nil }

func testStores() *minirun.Stores {
	s := minirun.MemoryStores()
	s.Authz = allowAll{}
	return s
}

func testPolicy() minirun.BatchPolicy {
	return minirun.BatchPolicy{
		MaxItems: 100, OnError: minirun.OnErrorContinue,
		Lease: time.Minute, MaxDuration: time.Minute,
		ItemTimeout: time.Minute, MaxPayloadBytes: 1 << 20, MaxConcurrency: 1,
	}
}

func sampleContacts(n int) []Contact {
	var out []Contact
	for i := 0; i < n; i++ {
		out = append(out, Contact{ID: string(rune('a' + i)), Name: "N", Email: "e@x.io"})
	}
	return out
}

func TestContacts_FullImport(t *testing.T) {
	sink := NewMemorySink()
	ev := evidence.NewMemory()
	rep, err := Import(identity.WithIdentity(context.Background(), identity.Identity{Tenant: "acme"}), testStores(), sink, ev,
		"op-1", "imp-1", sampleContacts(5), testPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Completed != 5 || rep.Failed != 0 {
		t.Fatalf("rep = %+v", rep)
	}
	if n := sink.Count("acme"); n != 5 {
		t.Fatalf("sink has %d, want 5", n)
	}
	recs, err := ev.Query(context.Background(), evidence.Filter{Tenant: "acme", Layer: evidence.LayerAudit})
	if err != nil || len(recs) != 1 || recs[0].Key != "imp-1" {
		t.Fatalf("evidence = %+v, %v", recs, err)
	}
}

func TestContacts_ResumeWithoutReprocessing(t *testing.T) {
	s := testStores()
	ev := evidence.NewMemory()
	sink := &flakySink{failOn: map[string]bool{"c": true}}
	pol := testPolicy()
	pol.OnError = minirun.OnErrorAbort
	pol.Lease = 200 * time.Millisecond
	ctx := identity.WithIdentity(context.Background(), identity.Identity{Tenant: "acme"})
	_, err := Import(ctx, s, sink, ev, "op-1", "imp-2", sampleContacts(5), pol)
	if err == nil {
		t.Fatal("aborting run must fail")
	}
	// Fix the world (clear the fault), await the live lease, then
	// resume the same batch (adopt-and-decide past expiry).
	sink.mu.Lock()
	sink.failOn = map[string]bool{}
	sink.mu.Unlock()
	waitItemExpired(t, s, "acme", "imp-2", "c")
	rep, err := Import(identity.WithIdentity(context.Background(), identity.Identity{Tenant: "acme"}), s, sink, ev, "op-1", "imp-2", sampleContacts(5), pol)
	if err != nil {
		t.Fatalf("resume = %v", err)
	}
	if rep.Completed != 5 {
		t.Fatalf("rep = %+v", rep)
	}
	// Committed outcomes (a, b, d, e) never re-execute; the failed
	// item (c, never committed under Abort) runs exactly twice:
	// one failed attempt plus its successful redrive.
	want := map[string]int{"acme/a": 1, "acme/b": 1, "acme/c": 2, "acme/d": 1, "acme/e": 1}
	got := sink.counts()
	if len(got) != len(want) {
		t.Fatalf("counts = %v", got)
	}
	for id, n := range want {
		if got[id] != n {
			t.Fatalf("contact %s processed %d times, want %d (%v)", id, got[id], n, got)
		}
	}
}

func TestContacts_PartialFailure(t *testing.T) {
	ev := evidence.NewMemory()
	sink := &flakySink{failOn: map[string]bool{"b": true}}
	rep, err := Import(identity.WithIdentity(context.Background(), identity.Identity{Tenant: "acme"}), testStores(), sink, ev,
		"op-1", "imp-3", sampleContacts(3), testPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Completed != 2 || rep.Failed != 1 {
		t.Fatalf("rep = %+v, want 2/1", rep)
	}
	// Empty IDs never reach the runner (fail closed upfront).
	if _, err := Import(identity.WithIdentity(context.Background(), identity.Identity{Tenant: "acme"}), testStores(), NewMemorySink(), ev,
		"op-1", "imp-3b", []Contact{{ID: "", Name: "bad"}}, testPolicy()); err == nil {
		t.Fatal("empty-ID record accepted")
	}
}

func TestContacts_TenantIsolation(t *testing.T) {
	s := testStores()
	ev := evidence.NewMemory()
	sink := NewMemorySink()
	for _, tenant := range []string{"acme", "other"} {
		if _, err := Import(identity.WithIdentity(context.Background(), identity.Identity{Tenant: tenant}), s, sink, ev, "op-1", "imp-t", sampleContacts(2), testPolicy()); err != nil {
			t.Fatal(err)
		}
	}
	if n := sink.Count("acme"); n != 2 {
		t.Fatalf("acme = %d", n)
	}
	if n := sink.Count("other"); n != 2 {
		t.Fatalf("other = %d", n)
	}
}

// flakySink fails Put for flagged IDs and counts every call.
type flakySink struct {
	mu     sync.Mutex
	failOn map[string]bool
	puts   map[string]int
}

func (s *flakySink) List(_ context.Context, _ string, _ int) ([]Contact, error) {
	return nil, nil
}

func (s *flakySink) Put(_ context.Context, tenant string, c Contact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.puts == nil {
		s.puts = map[string]int{}
	}
	s.puts[tenant+"/"+c.ID]++
	if s.failOn[c.ID] {
		return errTestBoom
	}
	return nil
}

// waitItemExpired polls (bounded) until an item K6 lease lapses —
// the adoptability precondition for redrive tests.
func waitItemExpired(t *testing.T, s *minirun.Stores, tenant, batch, item string) {
	t.Helper()
	key := idempotency.Key{Tenant: tenant, Namespace: "contacts", Key: idempotency.Join(batch, item)}
	deadline := time.Now().Add(30 * time.Second)
	for {
		out, err := s.Idempotency.Lookup(context.Background(), key)
		if err == nil && time.Now().After(out.LeaseUntil) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("item lease never expired (out=%+v err=%v)", out, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *flakySink) counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for k, v := range s.puts {
		out[k] = v
	}
	return out
}

type testErr string

func (e testErr) Error() string { return string(e) }

const errTestBoom = testErr("boom")

func TestSink_ListTenantScoped(t *testing.T) {
	sink := NewMemorySink()
	ctx := context.Background()
	if err := sink.Put(ctx, "acme", Contact{ID: "c2", Name: "B"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Put(ctx, "acme", Contact{ID: "c1", Name: "A"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Put(ctx, "other", Contact{ID: "c9", Name: "X"}); err != nil {
		t.Fatal(err)
	}
	got, err := sink.List(ctx, "acme", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "c1" || got[1].ID != "c2" {
		t.Fatalf("list = %+v, want ID order c1,c2", got)
	}
	one, err := sink.List(ctx, "acme", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 1 || one[0].ID != "c1" {
		t.Fatalf("limited = %+v", one)
	}
	if _, err := sink.List(ctx, "acme", 0); err == nil {
		t.Fatal("expected error for non-positive limit")
	}
	if _, err := sink.List(ctx, "", 10); err == nil {
		t.Fatal("expected error for empty tenant")
	}
}

func TestMemorySinkConformance(t *testing.T) {
	SinkConformance(t, "mem", func() Sink { return NewMemorySink() })
}
