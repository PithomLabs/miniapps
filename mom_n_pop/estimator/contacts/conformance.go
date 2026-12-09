package contacts

import (
	"context"
	"testing"
)

// SinkConformance proves a Sink behaves like the reference:
// explicit-tenant validation, ID-ordered tenant-scoped lists,
// last-write-wins Put. Production adapters run this against
// their own backend (callers: name the subtest after the backend).
func SinkConformance(t *testing.T, tag string, fresh func() Sink) {
	t.Helper()
	ctx := context.Background()
	tn := func(base string) string { return base + "-" + tag }

	t.Run("PutList", func(t *testing.T) {
		s := fresh()
		if err := s.Put(ctx, tn("sc-a"), Contact{ID: "c2", Name: "B"}); err != nil {
			t.Fatal(err)
		}
		if err := s.Put(ctx, tn("sc-a"), Contact{ID: "c1", Name: "A"}); err != nil {
			t.Fatal(err)
		}
		if err := s.Put(ctx, tn("sc-b"), Contact{ID: "c9", Name: "X"}); err != nil {
			t.Fatal(err)
		}
		got, err := s.List(ctx, tn("sc-a"), 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].ID != "c1" || got[1].ID != "c2" {
			t.Fatalf("list = %+v, want ID order", got)
		}
		if got[0].Name != "A" {
			t.Fatalf("row = %+v", got[0])
		}
		one, err := s.List(ctx, tn("sc-a"), 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(one) != 1 || one[0].ID != "c1" {
			t.Fatalf("limited = %+v", one)
		}
	})

	t.Run("Overwrite", func(t *testing.T) {
		s := fresh()
		if err := s.Put(ctx, tn("sc-c"), Contact{ID: "c1", Name: "old"}); err != nil {
			t.Fatal(err)
		}
		if err := s.Put(ctx, tn("sc-c"), Contact{ID: "c1", Name: "new"}); err != nil {
			t.Fatal(err)
		}
		got, err := s.List(ctx, tn("sc-c"), 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Name != "new" {
			t.Fatalf("list = %+v, want last-write-wins", got)
		}
	})

	t.Run("FailClosed", func(t *testing.T) {
		s := fresh()
		if err := s.Put(ctx, "", Contact{ID: "c1"}); err == nil {
			t.Fatal("empty tenant must fail")
		}
		if err := s.Put(ctx, tn("sc-d"), Contact{}); err == nil {
			t.Fatal("empty ID must fail")
		}
		if _, err := s.List(ctx, "", 10); err == nil {
			t.Fatal("empty tenant list must fail")
		}
		if _, err := s.List(ctx, tn("sc-d"), 0); err == nil {
			t.Fatal("non-positive limit must fail")
		}
	})
}
