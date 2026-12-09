// Package tenant implements Kernel K2: typed tenant identity
// propagation through Miniapp request and data-access paths.
//
// Tenant context is NOT an authorization boundary: trusted Miniapp
// code and database policy (including RLS where used) enforce
// isolation. User-supplied tenant identifiers are never trusted
// without binding to authenticated identity — see Require.
package tenant

import (
	"context"
	"fmt"
	"strings"
)

// Limits (engineering bounds).
const MaxIDLen = 128

// Tenant is one Miniapp tenant handle: an opaque operator-assigned ID.
// The Kernel attaches no meaning to its format beyond shape safety.
type Tenant struct {
	ID string
}

// Validate rejects empty, overlong, or NUL-bearing tenant IDs.
func (t Tenant) Validate() error {
	if strings.TrimSpace(t.ID) == "" {
		return fmt.Errorf("kernel: tenant id required")
	}
	if len(t.ID) > MaxIDLen {
		return fmt.Errorf("kernel: tenant id too long")
	}
	if strings.ContainsRune(t.ID, 0) {
		return fmt.Errorf("kernel: tenant id must not contain NUL")
	}
	return nil
}

type ctxKey struct{}

// WithContext attaches the tenant to ctx. The caller must have bound
// this value to authenticated identity already; this helper only
// propagates.
func WithContext(ctx context.Context, t Tenant) context.Context {
	return context.WithValue(ctx, ctxKey{}, t)
}

// FromContext returns the attached tenant and whether one was present.
func FromContext(ctx context.Context) (Tenant, bool) {
	t, ok := ctx.Value(ctxKey{}).(Tenant)
	return t, ok
}

// Require returns the attached tenant or fails closed. Data-access
// paths call this instead of defaulting to an ambient tenant.
func Require(ctx context.Context) (Tenant, error) {
	t, ok := FromContext(ctx)
	if !ok {
		return Tenant{}, fmt.Errorf("kernel: no tenant in context")
	}
	if err := t.Validate(); err != nil {
		return Tenant{}, err
	}
	return t, nil
}
