package sdk

import "errors"

// Engine-built SourceContext (v3 §12, AP1-C-01). The interface is
// sealed (only this package implements it); the runtime injects
// connection resolution (declaredness + tenant binding enforced
// runtime-side, where the host registry lives).

// SourceConnResolver resolves one declared connection for the
// trusted executing tenant. Implemented by the runtime Batch
// driver (per-run closure over the host registry + batch
// declaration).
type SourceConnResolver interface {
	ResolveSourceConn(ref SourceConnectionRef) (Connection, error)
}

// errNilConnRef refuses nil connection refs before resolution.
var errNilConnRef = errors.New("sdk: nil connection ref refused")

// sourceCtxImpl is the engine SourceContext value.
type sourceCtxImpl struct {
	tenant   string
	batchKey string
	resolver SourceConnResolver
}

func (s *sourceCtxImpl) privateSourceContext() {}

// BatchLogicalKey returns the trusted engine batch identity.
func (s *sourceCtxImpl) BatchLogicalKey() string { return s.batchKey }

// Connection resolves a declared source connection (delegates to
// the runtime resolver — the sdk never sees credentials).
func (s *sourceCtxImpl) Connection(ref SourceConnectionRef) (Connection, error) {
	if ref == nil {
		return nil, errNilConnRef
	}
	return s.resolver.ResolveSourceConn(ref)
}

// NewSourceContext builds the per-run SourceContext. tenant and
// batchKey are trusted engine identities (never payload data);
// resolver carries the runtime's tenant-bound registry.
func NewSourceContext(tenant, batchKey string, resolver SourceConnResolver) SourceContext {
	if tenant == "" || batchKey == "" {
		panic("sdk: NewSourceContext requires tenant and batch key")
	}
	if resolver == nil {
		panic("sdk: NewSourceContext requires a resolver")
	}
	return &sourceCtxImpl{tenant: tenant, batchKey: batchKey, resolver: resolver}
}
