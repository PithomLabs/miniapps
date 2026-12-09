// Package identity: implementation. Propagates K1-anchored identity
// across ingress and workers; see doc.go for the contract.
package identity

import (
	"context"
	"errors"
	"fmt"
)

// Identity is the ambient execution identity: who (principal, on
// whose behalf), where (tenant), what worker, which execution.
// Delegation is explicit (Delegated + DelegatedBy); absence of an
// identity is distinct from any zero identity.
type Identity struct {
	Tenant      string
	Principal   string
	Workload    string
	ExecutionID string
	Delegated   bool
	DelegatedBy string
}

// Validate enforces structural rules (tenant always required;
// delegation requires a recorded delegator).
func (id Identity) Validate() error {
	if id.Tenant == "" {
		return errors.New("identity: tenant required")
	}
	if id.Delegated && id.DelegatedBy == "" {
		return errors.New("identity: delegated requires delegator")
	}
	return nil
}

type ctxKey string

const idKey ctxKey = "t1-identity"

// WithIdentity attaches id to ctx (no validation — validate at
// trust boundaries with Validate, not on every hop).
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, idKey, id)
}

// FromContext returns the ambient identity (false when absent).
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(idKey).(Identity)
	return id, ok
}

// Carrier keys for map propagation (queue payloads, headers).
const (
	CarrierTenant      = "t1_tenant"
	CarrierPrincipal   = "t1_principal"
	CarrierWorkload    = "t1_workload"
	CarrierExecutionID = "t1_execution_id"
	CarrierDelegatedBy = "t1_delegated_by"
)

// Inject copies the ambient identity into carrier (no-op when
// absent or carrier is nil).
func Inject(ctx context.Context, carrier map[string]string) {
	if carrier == nil {
		return
	}
	id, ok := FromContext(ctx)
	if !ok {
		return
	}
	carrier[CarrierTenant] = id.Tenant
	carrier[CarrierPrincipal] = id.Principal
	carrier[CarrierWorkload] = id.Workload
	carrier[CarrierExecutionID] = id.ExecutionID
	if id.Delegated {
		carrier[CarrierDelegatedBy] = id.DelegatedBy
	}
}

// Extract returns a context carrying the carrier's identity
// (background ctx when the carrier holds none).
func Extract(carrier map[string]string) context.Context {
	t, ok := carrier[CarrierTenant]
	if !ok || t == "" {
		return context.Background()
	}
	id := Identity{
		Tenant:      t,
		Principal:   carrier[CarrierPrincipal],
		Workload:    carrier[CarrierWorkload],
		ExecutionID: carrier[CarrierExecutionID],
	}
	if by, ok := carrier[CarrierDelegatedBy]; ok && by != "" {
		id.Delegated = true
		id.DelegatedBy = by
	}
	return WithIdentity(context.Background(), id)
}

// RequireTenant returns the ambient tenant or fails (use at trust
// boundaries before tenant-scoped work).
func RequireTenant(ctx context.Context) (string, error) {
	id, ok := FromContext(ctx)
	if !ok || id.Tenant == "" {
		return "", errors.New("identity: no ambient tenant")
	}
	return id.Tenant, nil
}

// Delegate derives a child context acting as principal: tenant and
// execution chain are preserved, the previous principal becomes
// the recorded delegator. Fails without a parent identity.
func Delegate(ctx context.Context, principal string) (context.Context, error) {
	id, ok := FromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("identity: cannot delegate without parent identity")
	}
	if err := id.Validate(); err != nil {
		return nil, err
	}
	id.Delegated = true
	id.DelegatedBy = id.Principal
	id.Principal = principal
	return WithIdentity(ctx, id), nil
}
