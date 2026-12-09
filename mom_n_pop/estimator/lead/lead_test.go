package lead

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
)

func ctxWith(id identity.Identity) context.Context {
	return identity.WithIdentity(context.Background(), id)
}

func TestLead_GetRoundTrip(t *testing.T) {
	leads := NewMemoryStore()
	ev := evidence.NewMemory()
	l, err := leads.Create(ctxWith(identity.Identity{Tenant: "acme"}), Lead{Name: "Ana", Address: "1 Main", Phone: "555-1", Email: "a@x.io"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := GetLead(ctxWith(identity.Identity{Tenant: "acme", Principal: "op-1"}), leads, ev, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Ana" || got.ID != l.ID {
		t.Fatalf("got = %+v", got)
	}
	recs, err := ev.Query(context.Background(), evidence.Filter{Tenant: "acme", Layer: evidence.LayerAudit})
	if err != nil || len(recs) != 1 || recs[0].Key != l.ID {
		t.Fatalf("evidence = %+v, %v", recs, err)
	}
}

func TestLead_TenantIsolation(t *testing.T) {
	leads := NewMemoryStore()
	ev := evidence.NewMemory()
	l, err := leads.Create(ctxWith(identity.Identity{Tenant: "acme"}), Lead{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GetLead(ctxWith(identity.Identity{Tenant: "other", Principal: "op-9"}), leads, ev, l.ID); err == nil {
		t.Fatal("cross-tenant read accepted")
	}
}

func TestLead_UnknownIsNotFound(t *testing.T) {
	leads := NewMemoryStore()
	ev := evidence.NewMemory()
	if _, err := GetLead(ctxWith(identity.Identity{Tenant: "acme"}), leads, ev, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestLead_Validation(t *testing.T) {
	leads := NewMemoryStore()
	if _, err := leads.Create(context.Background(), Lead{}); err == nil {
		t.Fatal("empty lead accepted")
	}
	_ = time.Now
}

func TestLead_ListTenantScoped(t *testing.T) {
	leads := NewMemoryStore()
	acme := ctxWith(identity.Identity{Tenant: "acme"})
	if _, err := leads.Create(acme, Lead{Name: "B"}); err != nil {
		t.Fatal(err)
	}
	if _, err := leads.Create(acme, Lead{Name: "A"}); err != nil {
		t.Fatal(err)
	}
	if _, err := leads.Create(ctxWith(identity.Identity{Tenant: "other"}), Lead{Name: "X"}); err != nil {
		t.Fatal(err)
	}
	got, err := leads.List(acme, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "B" || got[1].Name != "A" {
		t.Fatalf("list = %+v, want creation order B,A", got)
	}
	other, err := leads.List(ctxWith(identity.Identity{Tenant: "other"}), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 1 || other[0].Name != "X" {
		t.Fatalf("other list = %+v", other)
	}
	if _, err := leads.List(acme, 0); err == nil {
		t.Fatal("expected error for non-positive limit")
	}
	// Missing identity fails closed (no tenant to scope to).
	if _, err := leads.List(context.Background(), 10); err == nil {
		t.Fatal("expected error without identity")
	}
}

func TestMemoryStoreConformance(t *testing.T) {
	Conformance(t, "mem", func() Store { return NewMemoryStore() })
}
