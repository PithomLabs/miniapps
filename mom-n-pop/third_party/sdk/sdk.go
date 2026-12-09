// Package sdk is the Miniapp API v3 authoring surface (plan2
// V2P2-06, frozen interface_consolidated_v3.md §3). Generated
// Miniapps import it to declare operations (Query/Command/Job/
// Batch/Flow), capabilities, sites, and approvals.
//
// Two behaviors live here, nothing more:
//  1. Registration mechanics: New/Query/... record operations
//     on the App with fail-fast validation mirroring §3.3
//     (missing Permission, misplaced Unkeyed, non-positive
//     async Version, Class A provider access all panic —
//     defense in depth behind admit/ static checks).
//  2. Compile-compatible shapes: Spec, contexts, sites,
//     signals, and sentinel errors, so generated code type
//     checks today and runs on the P3 execution runtime.
//     Execution itself (engines, replay, delivery) is NOT
//     here — no simulated behavior, no fake runs.
//
// Local-first consumption: Miniapps require this module and
// replace it with the Studio checkout (see templates/class-a;
// a `studio miniapp scaffold` command composing this is
// tracked future UX, not invented here).
package sdk

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// CapabilityRef identifies one provider capability (opaque to
// the framework; meaning attaches in userland).
type CapabilityRef struct {
	// ID names the capability (dotted object.operation form).
	ID string
}

// Aggregate keys cross-operation sameness.
type Aggregate struct {
	Type string
	ID   string
}

// Spec declares one operation (frozen §3.1). I is the input type.
type Spec[I any] struct {
	// Permission required to invoke (non-empty).
	Permission string
	// LogicalKey derives business sameness (retries/redrives).
	// Required except Unkeyed Queries.
	LogicalKey func(I) string
	// KeyedBy records aggregate membership (optional).
	KeyedBy func(I) Aggregate
	// Uses lists provider capabilities (async only).
	Uses []CapabilityRef
	// Version routes async compatibility (positive for async).
	Version int
}

// Reader serves Query handlers (read-only).
type Reader interface {
	DB() ReadOnlyDB
	Now() time.Time
	// Context returns the invocation context (deadline/
	// cancellation). Handlers pass it to DB calls — the ONLY
	// cancellation source in handler code (v3 contexts carry
	// no other ctx; using Background would escape the bound
	// except for the statement_timeout backstop).
	Context() context.Context
	privateReader()
}

// Writer serves Command handlers (single atomic transaction).
type Writer interface {
	DB() TransactionDB
	Now() time.Time
	// Context returns the invocation context (see Reader).
	Context() context.Context
	privateWriter()
}

// Task serves Job handlers (attempt context).
type Task interface {
	// Context returns the invocation context (deadline/
	// cancellation for handler-side waits — verb internals
	// manage their own bounded contexts).
	Context() context.Context
	privateTask()
}

// Item serves Batch item handlers (record + cursor context).
type Item interface {
	// Context returns the invocation context (deadline/
	// cancellation for handler-side waits — verb internals
	// manage their own bounded contexts).
	Context() context.Context
	privateItem()
}

// Run serves Flow handlers (durable replay context).
type Run interface {
	// Context returns the invocation context (deadline/
	// cancellation for handler-side waits — verb internals
	// manage their own bounded contexts).
	Context() context.Context
	privateRun()
}

// OpKind classifies registrations.
type OpKind string

// Operation kinds (Class in parentheses).
const (
	OpQuery   OpKind = "Query"   // A
	OpCommand OpKind = "Command" // A
	OpJob     OpKind = "Job"     // B
	OpBatch   OpKind = "Batch"   // C
	OpFlow    OpKind = "Flow"    // D
)

// Registration records one declared operation.
type Registration struct {
	Kind       OpKind
	Name       string
	Permission string
	Version    int
	Keyed      bool
	Unkeyed    bool
	Uses       []CapabilityRef
	// Signals lists WithSignals subscriptions (Flow-only —
	// the delivery-membership allowlist the host enforces).
	Signals []string
}

// App collects registrations (inspectable for tests/tools).
type App struct {
	mu   sync.Mutex
	name string
	ops  []Registration
}

// New creates an application shell.
func New(name string) *App {
	if name == "" {
		panic("sdk: app name required")
	}
	return &App{name: name}
}

// Name reports the application name.
func (a *App) Name() string { return a.name }

// Operations returns a copy of registrations in declaration order.
func (a *App) Operations() []Registration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Registration{}, a.ops...)
}

func (a *App) add(r Registration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.ops {
		if e.Name == r.Name {
			panic(fmt.Sprintf("sdk: duplicate operation %q", r.Name))
		}
	}
	a.ops = append(a.ops, r)
}

func checkPermission(perm string) {
	if perm == "" {
		panic("sdk: Permission required")
	}
	if len(perm) > 256 || strings.ContainsAny(perm, " \t\n\r") {
		panic(fmt.Sprintf("sdk: malformed Permission %q", perm))
	}
}

// unkeyedMarker tags Unkeyed() options.
type unkeyedMarker struct{}

// Unkeyed marks a read-only Query with no identity needs.
func Unkeyed() any { return unkeyedMarker{} }

// signalsMarker tags WithSignals options.
type signalsMarker struct {
	names []string
}

// WithSignals attaches signal subscriptions to a Flow (the
// delivery-membership allowlist: only listed signals may be
// bound and delivered to this flow — enforced at host bind).
func WithSignals(names ...string) any { return signalsMarker{names} }

// Query declares a read-only operation.
func Query[I, O any](app *App, name string, spec Spec[I], optsAndHandler ...any) SyncOperationRef[I] {
	return syncRef[I]{register(app, OpQuery, name, spec, optsAndHandler)}
}

// Command declares a mutating operation.
func Command[I, O any](app *App, name string, spec Spec[I], optsAndHandler ...any) SyncOperationRef[I] {
	return syncRef[I]{register(app, OpCommand, name, spec, optsAndHandler)}
}

// Job declares a durable one-shot operation.
func Job[I any](app *App, name string, spec Spec[I], optsAndHandler ...any) AsyncOperationRef[I] {
	return asyncRef[I]{register(app, OpJob, name, spec, optsAndHandler)}
}

// Batch declares a cursor-driven batch operation.
func Batch[I any](app *App, name string, spec Spec[I], optsAndHandler ...any) AsyncOperationRef[I] {
	return asyncRef[I]{register(app, OpBatch, name, spec, optsAndHandler)}
}

// Flow declares a durable workflow.
func Flow[I, O any](app *App, name string, spec Spec[I], optsAndHandler ...any) AsyncOperationRef[I] {
	return asyncRef[I]{register(app, OpFlow, name, spec, optsAndHandler)}
}

func register[I any](app *App, kind OpKind, name string, spec Spec[I], rest []any) string {
	if app == nil {
		panic("sdk: app required")
	}
	if name == "" {
		panic("sdk: operation name required")
	}
	checkPermission(spec.Permission)
	unkeyed := false
	var signals []string
	for _, o := range rest {
		if _, ok := o.(unkeyedMarker); ok {
			unkeyed = true
		}
		if m, ok := o.(signalsMarker); ok {
			signals = append(signals, m.names...)
		}
	}
	if unkeyed && kind != OpQuery {
		panic(fmt.Sprintf("sdk: Unkeyed() on non-Query %q", name))
	}
	if len(signals) > 0 && kind != OpFlow {
		panic(fmt.Sprintf("sdk: WithSignals on non-Flow %q (signals target Flows only)", name))
	}
	if kind == OpQuery && !unkeyed && spec.LogicalKey == nil {
		panic(fmt.Sprintf("sdk: Query %q needs LogicalKey or Unkeyed()", name))
	}
	if (kind == OpCommand || kind == OpJob || kind == OpBatch || kind == OpFlow) && spec.LogicalKey == nil {
		panic(fmt.Sprintf("sdk: %s %q needs LogicalKey", kind, name))
	}
	if (kind == OpJob || kind == OpBatch || kind == OpFlow) && spec.Version < 1 {
		panic(fmt.Sprintf("sdk: async %s %q needs Version >= 1", kind, name))
	}
	if (kind == OpQuery || kind == OpCommand) && len(spec.Uses) > 0 {
		panic(fmt.Sprintf("sdk: Class A %s %q must not declare provider capabilities", kind, name))
	}
	if kind == OpQuery && spec.KeyedBy != nil {
		panic(fmt.Sprintf("sdk: Query %q must not set KeyedBy (read-only, v3 §4.6)", name))
	}
	// Batch takes a source argument (v3 §12.1; admit R9 checks
	// presence statically). sourceLike matches every Source[Q,T]
	// structurally (Name + Declaration); the host binding carries
	// the typed source, like handlers.
	if kind == OpBatch {
		var src sourceLike
		for _, o := range rest {
			if s, ok := o.(sourceLike); ok {
				src = s
				break
			}
		}
		if src == nil {
			panic(fmt.Sprintf("sdk: Batch %q needs a source argument (v3 §12.1)", name))
		}
		admitSource(name, src.Declaration())
	}
	app.add(Registration{
		Kind: kind, Name: name, Permission: spec.Permission,
		Version: spec.Version, Keyed: spec.LogicalKey != nil,
		Unkeyed: unkeyed, Uses: append([]CapabilityRef{}, spec.Uses...),
		Signals: signals,
	})
	return name
}

// Site names a stable call site.
func Site(name string) string {
	if name == "" {
		panic("sdk: site name required")
	}
	return name
}

// SiteFor derives a dynamic site from a fixed prefix + a stable
// occurrence key (v3 §6.1 — Batch record loops, trigger fan-out;
// Flow handlers use literals (straight-line subset — the
// translator rejects dynamic sites there)). Canonical encoding
// (prefix + \x1f + key — unambiguous, stable across processes);
// rejects empty prefix/keys fail-closed. The KEY MUST derive
// from immutable input/record identity (never time, randomness,
// execution ID, generation, map order, mutable state, or attempt
// count) — the constructor cannot verify provenance (it receives
// a string), so stability is a CALLER contract, enforced by
// review + the runtime's fail-closed record checks.
func SiteFor(prefix, occurrenceKey string) string {
	if prefix == "" {
		panic("sdk: SiteFor prefix required")
	}
	if occurrenceKey == "" {
		panic("sdk: SiteFor occurrence key required (derive from immutable input identity)")
	}
	return prefix + "\x1f" + occurrenceKey
}
