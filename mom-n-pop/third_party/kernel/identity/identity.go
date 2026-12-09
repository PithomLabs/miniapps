// Package identity implements Kernel K1: a typed identity for a
// Miniapp's own running workload. It answers "which workload is
// acting" inside Miniapp process boundaries — it is not a user
// login, not a Studio credential, and confers no platform authority.
package identity

import (
	"context"
	"fmt"
	"strings"
)

// Limits (engineering bounds).
const MaxIDLen = 128

// Identity is one workload principal: a stable operator-assigned ID
// plus a human display name. Both come from explicit Miniapp
// configuration, never from self-assertion at runtime.
type Identity struct {
	ID   string
	Name string
}

// Validate rejects empty, overlong, or NUL-bearing identities.
func (id Identity) Validate() error {
	if strings.TrimSpace(id.ID) == "" {
		return fmt.Errorf("kernel: workload id required")
	}
	if len(id.ID) > MaxIDLen {
		return fmt.Errorf("kernel: workload id too long")
	}
	if strings.ContainsRune(id.ID, 0) || strings.ContainsRune(id.Name, 0) {
		return fmt.Errorf("kernel: identity must not contain NUL")
	}
	return nil
}

type ctxKey struct{}

// WithContext attaches the workload identity to ctx. Callers must
// pass a Validate()d identity; this is a propagation helper, not a
// minting authority.
func WithContext(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext returns the attached identity and whether one was
// present. Absence is an explicit false, never a zero identity.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}

// Require returns the attached identity or fails closed. Trusted
// Miniapp code calls this at every authenticated boundary instead
// of defaulting to an ambient identity.
func Require(ctx context.Context) (Identity, error) {
	id, ok := FromContext(ctx)
	if !ok {
		return Identity{}, fmt.Errorf("kernel: no workload identity in context")
	}
	if err := id.Validate(); err != nil {
		return Identity{}, err
	}
	return id, nil
}
