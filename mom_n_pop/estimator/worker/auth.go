package worker

import (
	"context"
	"strings"

	"github.com/PithomLabs/miniapp-studio/t1/river"
)

// TenantAuth verifies tenant ownership for River jobs against the
// deployment's tenant allowlist. Empty and unknown IDs fail with
// river.ErrTenantUnknown (the middleware cancels those jobs —
// retry can never succeed).
type TenantAuth struct {
	allowed map[string]bool
}

// NewTenantAuth builds the verifier (empty allowlist verifies
// nothing — the deployment must name its tenants).
func NewTenantAuth(allowed []string) *TenantAuth {
	a := &TenantAuth{allowed: map[string]bool{}}
	for _, t := range allowed {
		if strings.TrimSpace(t) != "" {
			a.allowed[t] = true
		}
	}
	return a
}

func (a *TenantAuth) VerifyTenant(_ context.Context, tenantID string) error {
	if tenantID == "" || !a.allowed[tenantID] {
		return river.ErrTenantUnknown
	}
	return nil
}
