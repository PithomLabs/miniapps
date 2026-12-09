package lead

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PithomLabs/miniapp-studio/t1/identity"
)

// Conformance proves a Store behaves like the reference: tenant
// derivation from ambient identity, tenant-qualified IDs, fail-
// closed validation, tenant-scoped reads, creation-ordered lists.
// Production adapters run this against their own backend (callers:
// name the subtest after the backend). Tag qualifies tenant names
// so reruns against a persistent backend never see older rows.
func Conformance(t *testing.T, tag string, fresh func() Store) {
	t.Helper()
	ctxFor := func(tenant string) context.Context {
		return identity.WithIdentity(context.Background(),
			identity.Identity{Tenant: tenant + "-" + tag, Principal: "conf"})
	}
	tn := func(base string) string { return base + "-" + tag }

	t.Run("CreateGet", func(t *testing.T) {
		s := fresh()
		ctx := ctxFor("conf-a")
		l, err := s.Create(ctx, Lead{Name: "Ana", Phone: "555-1"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(l.ID, tn("conf-a")+"/lead-") || l.Tenant != tn("conf-a") {
			t.Fatalf("id/tenant = %q/%q", l.ID, l.Tenant)
		}
		got, err := s.Get(ctx, l.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "Ana" || got.Phone != "555-1" {
			t.Fatalf("got = %+v", got)
		}
	})

	t.Run("Isolation", func(t *testing.T) {
		s := fresh()
		l, err := s.Create(ctxFor("conf-b"), Lead{Name: "B"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctxFor("conf-c"), l.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign get = %v, want ErrNotFound", err)
		}
		if _, err := s.Get(ctxFor("conf-b"), tn("conf-b")+"/lead-nope"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing get = %v, want ErrNotFound", err)
		}
	})

	t.Run("FailClosed", func(t *testing.T) {
		s := fresh()
		if _, err := s.Create(context.Background(), Lead{Name: "X"}); err == nil {
			t.Fatal("create without identity must fail")
		}
		if _, err := s.Get(context.Background(), "x"); err == nil {
			t.Fatal("get without identity must fail")
		}
		if _, err := s.List(context.Background(), 10); err == nil {
			t.Fatal("list without identity must fail")
		}
		if _, err := s.Create(ctxFor("conf-d"), Lead{}); err == nil {
			t.Fatal("create without name must fail")
		}
	})

	t.Run("List", func(t *testing.T) {
		s := fresh()
		ctx := ctxFor("conf-e")
		for _, n := range []string{"one", "two", "three"} {
			if _, err := s.Create(ctx, Lead{Name: n}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Create(ctxFor("conf-f"), Lead{Name: "foreign"}); err != nil {
			t.Fatal(err)
		}
		got, err := s.List(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 3 || got[0].Name != "one" || got[2].Name != "three" {
			t.Fatalf("list = %+v, want creation order", got)
		}
		one, err := s.List(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(one) != 1 || one[0].Name != "one" {
			t.Fatalf("limited = %+v", one)
		}
		if _, err := s.List(ctx, 0); err == nil {
			t.Fatal("non-positive limit must fail")
		}
	})
}
