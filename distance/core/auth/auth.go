package auth

import (
	"context"
	"errors"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// CoreTenantAuth verifies tenants against Core's tenants table.
type CoreTenantAuth struct{ Store *store.Store }

// VerifyTenant implements t1river.TenantAuth.
func (a CoreTenantAuth) VerifyTenant(ctx context.Context, tenantID string) error {
	if err := a.Store.VerifyTenant(ctx, tenantID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return t1river.ErrTenantUnknown
		}
		return err
	}
	return nil
}
