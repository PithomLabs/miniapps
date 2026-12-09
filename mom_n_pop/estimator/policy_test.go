package main

import (
	"context"
	"testing"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
)

func ctxFor(tenant, principal string) context.Context {
	return identity.WithIdentity(context.Background(),
		identity.Identity{Tenant: tenant, Principal: principal})
}

func TestAppPolicy(t *testing.T) {
	pol := appPolicy{}
	allow := authz.Permission{Subject: "op-1", Object: "acme/estimate/k1", Operation: "issue"}
	if ok, err := pol.Allows(ctxFor("acme", "op-1"), allow); err != nil || !ok {
		t.Fatalf("allow = %v,%v", ok, err)
	}
	deny := []struct {
		name string
		ctx  context.Context
		perm authz.Permission
	}{
		{"foreign-subject", ctxFor("acme", "op-1"),
			authz.Permission{Subject: "mallory", Object: "acme/estimate/k1", Operation: "issue"}},
		{"foreign-object", ctxFor("acme", "op-1"),
			authz.Permission{Subject: "op-1", Object: "evil/estimate/k1", Operation: "issue"}},
		{"prefix-escape", ctxFor("acme", "op-1"),
			authz.Permission{Subject: "op-1", Object: "acme-evil/x", Operation: "issue"}},
		{"no-identity", context.Background(), allow},
		{"no-principal", ctxFor("acme", ""), allow},
		{"malformed", ctxFor("acme", "op-1"), authz.Permission{}},
	}
	for _, tc := range deny {
		if ok, err := pol.Allows(tc.ctx, tc.perm); err != nil || ok {
			t.Fatalf("%s: allow = %v,%v", tc.name, ok, err)
		}
		if ok, err := pol.AllowsTx(tc.ctx, nil, tc.perm); err != nil || ok {
			t.Fatalf("%s tx: allow = %v,%v", tc.name, ok, err)
		}
	}
	if ok, err := pol.AllowsTx(ctxFor("acme", "op-1"), nil, allow); err != nil || !ok {
		t.Fatalf("tx allow = %v,%v", ok, err)
	}
}
