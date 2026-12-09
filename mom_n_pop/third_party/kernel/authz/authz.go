// Package authz implements Kernel K3: a typed Miniapp-local
// grant/permission vocabulary and evaluation interfaces for a
// Miniapp's own users and resources.
//
// K3 is a reusable LOCAL authorization contract, not a business
// policy engine: standing policies, thresholds, approval rules,
// and lifecycle semantics live in Miniapp userland tables and are
// EVALUATED THROUGH this vocabulary. Enforcement must occur in
// trusted Miniapp server code and/or its database policy. This is
// not Studio's platform grants and confers no Studio permissions.
package authz

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Permission is one authorization question: may subject perform
// operation on object? All three are opaque Miniapp-defined strings
// (user IDs, resource URNs, verb names). The Kernel attaches no
// business meaning — only exact-match mechanics.
type Permission struct {
	Subject   string
	Object    string
	Operation string
}

// Validate rejects malformed permissions. Empty fields never
// authorize (fail closed at the boundary, not in policy code).
func (p Permission) Validate() error {
	if strings.TrimSpace(p.Subject) == "" {
		return fmt.Errorf("kernel: permission subject required")
	}
	if strings.TrimSpace(p.Object) == "" {
		return fmt.Errorf("kernel: permission object required")
	}
	if strings.TrimSpace(p.Operation) == "" {
		return fmt.Errorf("kernel: permission operation required")
	}
	for _, s := range []string{p.Subject, p.Object, p.Operation} {
		if len(s) > 256 || strings.ContainsRune(s, 0) {
			return fmt.Errorf("kernel: malformed permission field")
		}
	}
	return nil
}

// Policy answers authorization questions. Implementations live in
// userland (static tables, database lookups, standing-policy
// evaluators); the Kernel defines the question and the
// default-deny contract: any error denies, and unknown denies.
type Policy interface {
	// Allows reports whether p is permitted. A non-nil error MUST
	// be treated as deny by every caller.
	Allows(ctx context.Context, p Permission) (bool, error)
}

// ErrDenied reports an explicit boolean denial (the policy
// evaluated and said no). Distinguished from infrastructure
// failures (wrapped, never ErrDenied) so callers audit real
// denials as denials and surface sick stores raw — a store
// outage mislabeled "denied" would hide the outage. Use
// errors.Is; the message is the historical "kernel: denied".
var ErrDenied = fmt.Errorf("kernel: denied")

// Check validates p and evaluates it against pol. It returns nil
// iff explicitly allowed; every other outcome (deny, error,
// malformed) is a non-nil error. Trusted code gates effects on
// Check, never on Allows' boolean alone.
func Check(ctx context.Context, pol Policy, p Permission) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if pol == nil || isNilPolicy(pol) {
		return fmt.Errorf("kernel: denied (no policy)")
	}
	ok, err := pol.Allows(ctx, p)
	if err != nil {
		return fmt.Errorf("kernel: denied: %w", err)
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

// TxPolicy is the transaction-capable K3 extension (ADR-Kernel-0001):
// authorization evaluated INSIDE a caller-held SQL transaction, for
// operations whose check and lifecycle mutation must be atomic
// (durable cancellation). It embeds Policy so one deployment-wide
// policy serves entry checks (connection of its choice) and cancel
// checks (the passed tx). The tx parameter is authoritative: a PG
// implementation MUST evaluate using it (typically SELECT .. FOR
// UPDATE on its persistent grant rows), never another connection or
// a preliminary check; a Memory implementation asserts the tx is nil
// (its documented pairing) and evaluates under the shared bundle
// mutex instead. Revocation MUST be a state transition on a
// persistent grant row, never DELETE — SELECT FOR UPDATE on an
// absent row locks nothing (phantom revoke-vs-check race).
type TxPolicy interface {
	Policy
	// AllowsTx reports whether p is permitted, evaluated in tx.
	// A non-nil error MUST be treated as deny by every caller,
	// exactly like Allows.
	AllowsTx(ctx context.Context, tx pgx.Tx, p Permission) (bool, error)
}

// CheckTx validates p and evaluates it against pol inside tx. It
// mirrors Check exactly (nil iff explicitly allowed; deny, error,
// and malformed are all non-nil errors). Whether tx may be nil is
// the POLICY's decision, not CheckTx's: PG implementations refuse
// nil, Memory implementations refuse non-nil (tx-polarity pairing
// — mis-paired deployments fail loudly instead of authorizing
// outside the transaction).
func CheckTx(ctx context.Context, pol TxPolicy, tx pgx.Tx, p Permission) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if pol == nil || isNilPolicy(pol) {
		return fmt.Errorf("kernel: denied (no policy)")
	}
	ok, err := pol.AllowsTx(ctx, tx, p)
	if err != nil {
		return fmt.Errorf("kernel: denied: %w", err)
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

// isNilPolicy reports typed-nil policies (a non-nil interface
// holding a nil pointer/map/etc — `pol == nil` cannot see it, and
// calling Allows on it panics). Go cannot detect typed-nil without
// reflect; this single-purpose helper is that documented
// exception. Only nilable kinds consult IsNil (structs and other
// value policies are never nil).
func isNilPolicy(pol Policy) bool {
	v := reflect.ValueOf(pol)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map,
		reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

// Grant is one static allow rule for StaticPolicy.
type Grant struct {
	Subject   string
	Object    string
	Operation string
}

// StaticPolicy is an exact-match in-memory policy for tests, CLIs,
// and Miniapps whose authorization is a fixed table. Production
// userland policies with dynamic rules implement Policy directly.
type StaticPolicy struct {
	grants map[Grant]bool
}

// NewStaticPolicy builds a policy allowing exactly grants.
func NewStaticPolicy(grants []Grant) *StaticPolicy {
	m := make(map[Grant]bool, len(grants))
	for _, g := range grants {
		m[g] = true
	}
	return &StaticPolicy{grants: m}
}

// Allows implements Policy by exact match. Unknown anything denies.
func (p *StaticPolicy) Allows(_ context.Context, perm Permission) (bool, error) {
	return p.grants[Grant{Subject: perm.Subject, Object: perm.Object, Operation: perm.Operation}], nil
}

// DenyAll is a Policy that denies everything. Use as the safe
// default while userland policy is unconfigured.
type DenyAll struct{}

// Allows implements Policy.
func (DenyAll) Allows(_ context.Context, _ Permission) (bool, error) {
	return false, nil
}
