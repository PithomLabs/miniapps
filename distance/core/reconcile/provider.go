package reconcile

import (
	"context"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// Query identifies one provider lookup: the full operation identity
// plus the exact params (for attestation binding).
type Query struct {
	Tenant    string
	Namespace string
	Op        string
	Key       string // stable provider idempotency key (full identity)
	Params    map[string]string
}

// Transcript is the adapter's classification of one verbatim provider
// response. Applied=true means the provider confirms it applied the
// operation under the key (resolution: done, no re-execution).
// TerminalFailure=true means the provider terminally refused it
// (resolution: failed, no retry). Otherwise Type carries the K6
// evidence classification and the reconciler evaluates what it
// authorizes.
type Transcript struct {
	Raw             string // verbatim provider bytes (required — no hearsay)
	Applied         bool
	TerminalFailure bool
	Ref             string // provider-side reference when applied/failed
	Type            idempotency.EvidenceType
	Attestation     *idempotency.OwnerAttestation
}

// Provider queries one backend for UNKNOWN operations. Adapters are
// userland: they declare key support and classify verbatim responses;
// the Kernel vocabulary (enforced below) decides what each class
// authorizes. P4 uses FakeProvider; live adapters arrive with their
// own contract tests in later phases.
type Provider interface {
	Name() string
	Capabilities() idempotency.IdempotencyKeys
	Query(ctx context.Context, q Query) (Transcript, error)
}
