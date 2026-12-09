package main

import (
	"context"
	"strings"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/jackc/pgx/v5"
)

// appPolicy is the reference tenant-bound policy: the subject must
// be the ambient principal and the object must live under the
// ambient tenant. Static (no database consult): revocation and
// grants are out of scope for the reference deployment, so the
// TxPolicy answers identically without touching the transaction.
type appPolicy struct{}

var (
	_ authz.Policy   = appPolicy{}
	_ authz.TxPolicy = appPolicy{}
)

func (appPolicy) Allows(ctx context.Context, p authz.Permission) (bool, error) {
	id, ok := identity.FromContext(ctx)
	if !ok || id.Tenant == "" || id.Principal == "" {
		return false, nil
	}
	if err := p.Validate(); err != nil {
		return false, nil
	}
	if p.Subject != id.Principal {
		return false, nil
	}
	return strings.HasPrefix(p.Object, id.Tenant+"/"), nil
}

func (a appPolicy) AllowsTx(ctx context.Context, _ pgx.Tx, p authz.Permission) (bool, error) {
	return a.Allows(ctx, p)
}
