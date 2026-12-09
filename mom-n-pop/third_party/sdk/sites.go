package sdk

// Call sites, signals, and sentinel errors (frozen v3 §3.2,
// §6, §10). Shapes only: no execution, no simulation. Each
// function panics when invoked because execution belongs to
// the P3 runtime, not to authoring code — a Miniapp that
// runs against these stubs fails loudly instead of
// pretending to work.

import (
	"errors"
	"time"
)

// Sentinel errors (frozen shapes).
var (
	// ErrExpired reports an expired signal wait or approval.
	ErrExpired = errors.New("sdk: expired")
	// ErrNotFound reports a missing durable record.
	ErrNotFound = errors.New("sdk: not found")
)

// Effect lives in task.go now (bound-Task dispatch, AP1-B1).

// Load/Tx dispatch lives in task.go now (bound-Task hooks, AP1-B).
// LoadAs/TxAs are the typed forms; Load/Tx the dynamic forms.

// Wait/Sleep dispatch lives in run.go now (bound-Run hooks,
// AP1-D-01; Task/Item refused — v3 §2.4 Flow-only).

// Start launches an async Job/Batch/Flow from a Writer transaction.
// The target MUST be an AsyncOperationRef (a sync registration is
// ineligible at compile time). Returns the logical-execution
// locator (opaque string). Dispatches through the Writer's bound
// StarterHook; an unbound Writer panics LOUDLY (no silent no-op —
// an unhosted Start would disconnect the business decision from
// its continuation).
func Start[I any](w Writer, site string, target AsyncOperationRef[I], in I) (string, error) {
	if target == nil {
		panic("sdk: Start requires a target operation")
	}
	wr, ok := w.(*writer)
	if !ok || wr.exec == nil {
		panic("sdk: Start requires an executor-bound Writer (unhosted continuation refused)")
	}
	if site == "" {
		panic("sdk: Start requires a site")
	}
	return wr.exec.StartJob(w, site, target.Name(), in)
}

// Deliver resolves a durable Flow wait from a Writer transaction.
// execRef is the logical-execution locator Start returned (or the
// Run's own Execution() locator); the engine verifies Flow target,
// tenant scope, and signal membership before mutating.
func Deliver[T any](w Writer, execRef string, site string, signal Signal[T], value T) error {
	return deliverKind(w, execRef, site, signal, "", value)
}

// DeliverEvent delivers a repeat-signal event with its stable event
// identity (empty eventID is refused — v3 §10.1 inadmissible).
func DeliverEvent[T any](w Writer, execRef string, site string, signal Signal[T], eventID string, value T) error {
	if eventID == "" {
		panic("sdk: DeliverEvent requires a stable event ID (v3 §10.1)")
	}
	return deliverKind(w, execRef, site, signal, eventID, value)
}

func deliverKind(w Writer, execRef, site string, signal any, eventID string, value any) error {
	wr, ok := w.(*writer)
	if !ok || wr.deliver == nil {
		panic("sdk: Deliver requires a delivery-bound engine Writer")
	}
	if site == "" {
		panic("sdk: Deliver requires a site")
	}
	name, ok := signalNameOf(signal)
	if !ok {
		panic("sdk: Deliver requires a Signal[T]")
	}
	// execRef format "v1:<hex>" (engine-issued by Start); the hook
	// resolves it to (tenant, operation, key) — never parsed here.
	return wr.deliver.DeliverSignal(w, site, execRef, name, eventID, value)
}

// Signal is a declared durable signal.
type Signal[T any] struct {
	Name string
}

// Approval declares a human decision point. I is the input,
// D the decision, V the evidence view. Delivery/
// authorization/replay are engine properties (§10); this
// records the declaration shape admission recognizes.
func Approval[I, D, V any](name string, opts ...any) string {
	if name == "" {
		panic("sdk: approval name required")
	}
	recordSignalDecl(name, true, opts)
	return name
}

// Approval option constructors (shapes for admission lint).
func RequirePermission(p string) any {
	if p == "" {
		panic("sdk: RequirePermission needs a permission")
	}
	return struct{ Permission string }{p}
}

// BindTo binds the decision to its subject + view.
func BindTo(fn any) any {
	if fn == nil {
		panic("sdk: BindTo needs a function")
	}
	return fn
}

// Authorize declares the pure policy function.
func Authorize(fn any) any {
	if fn == nil {
		panic("sdk: Authorize needs a function")
	}
	return fn
}

// Expires sets business expiry.
func Expires(d time.Duration) any { return d }

// NoExpiry documents a deliberately non-expiring signal (explicit
// marker — absent expiry fails closed, so absence and explicitness
// must differ; a nil return would conflate them).
func NoExpiry() any { return noExpiryMarker{} }
