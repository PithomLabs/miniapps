package model

import (
	"context"
	"fmt"
)

// Verification names the Fly Connector trust dimensions that G3b
// dashboard facts must establish before ANY live model call: which
// identity the binding acts as, which connector type, which
// permissions/scopes it holds, and whether the provider supports
// tool calling. Pre-G3b nothing can set these (no verification
// source exists), and the stub refuses regardless — even a fully
// marked record has no transport behind it in P5.
type Verification struct {
	Identity    bool
	Type        bool
	Permissions bool
	Scope       bool
	ToolCalling bool
}

// Missing lists the unverified dimension names (empty = all marked).
func (v Verification) Missing() []string {
	var out []string
	if !v.Identity {
		out = append(out, "identity")
	}
	if !v.Type {
		out = append(out, "type")
	}
	if !v.Permissions {
		out = append(out, "permissions")
	}
	if !v.Scope {
		out = append(out, "scope")
	}
	if !v.ToolCalling {
		out = append(out, "tool-calling")
	}
	return out
}

// ConnectorRefusal is the typed live-use refusal. errors.Is matches
// ErrConnectorLiveRefused (the retry policy keys on that: never
// retry autonomously, surface to the operator). Missing names the
// unverified G3b dimensions; Transport is always false in P5.
type ConnectorRefusal struct {
	Missing   []string
	Transport bool // always false: no live transport exists in P5
}

func (e *ConnectorRefusal) Error() string {
	if len(e.Missing) == 0 {
		return fmt.Sprintf("%s: verified record but no live transport in P5", ErrConnectorLiveRefused)
	}
	return fmt.Sprintf("%s: unverified %v", ErrConnectorLiveRefused, e.Missing)
}

func (e *ConnectorRefusal) Unwrap() error { return ErrConnectorLiveRefused }

// Connector is the Fly Connector binding STUB. It carries routing
// metadata only (endpoint label, model ref) and structurally holds
// NO credentials, tokens, or keys — there is no field for one, no
// transport, and no dial path (this file imports no net packages,
// pinned by test). Complete ALWAYS refuses with *ConnectorRefusal.
// Live legs are OWNER ACTION after G3b; wiring a real transport
// needs a new dependency-policy decision, not a quiet edit here.
type Connector struct {
	Endpoint string
	ModelRef string
	Verified Verification
}

// NewConnector builds the stub (metadata only; nothing is
// contacted, nothing is authenticated — there is nothing TO
// authenticate with).
func NewConnector(endpoint, modelRef string, v Verification) *Connector {
	return &Connector{Endpoint: endpoint, ModelRef: modelRef, Verified: v}
}

var _ Provider = (*Connector)(nil)

// Complete implements Provider by refusing: no verification source
// exists pre-G3b and no transport exists in P5. Returns before any
// I/O (there is no I/O here to reach).
func (c *Connector) Complete(ctx context.Context, req Request) (Response, error) {
	_ = ctx
	_ = req
	return Response{}, &ConnectorRefusal{Missing: c.Verified.Missing()}
}
