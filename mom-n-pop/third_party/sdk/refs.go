package sdk

import "time"

// Operation references, triggers, capability declarations,
// source and signal shapes (frozen v3 §3, §10–13). Shapes +
// fail-fast validation only: the runtime (AP1-A and later)
// gives them behavior. Sealing follows the existing private*
// marker convention so application code cannot manufacture
// privileged references.

// OperationRef is the engine-created, input-typed handle for one
// registered operation. It is not an execution and carries no
// caller authority. Only this package constructs implementations.
type OperationRef[I any] interface {
	Name() string
	privateOperationRef()
}

// SyncOperationRef marks Query/Command registrations. Start
// accepts AsyncOperationRef only, so a sync registration is
// ineligible at compile time.
type SyncOperationRef[I any] interface {
	OperationRef[I]
	privateSyncRef()
}

// AsyncOperationRef marks Job/Batch/Flow registrations.
type AsyncOperationRef[I any] interface {
	OperationRef[I]
	privateAsyncRef()
}

// syncRef and asyncRef are distinct concrete types so the
// sync/async split holds at runtime too (comma-ok assertions
// in tests), not just in the type system.
type syncRef[I any] struct{ name string }

func (r syncRef[I]) Name() string         { return r.name }
func (r syncRef[I]) privateOperationRef() {}
func (r syncRef[I]) privateSyncRef()      {}

type asyncRef[I any] struct{ name string }

func (r asyncRef[I]) Name() string         { return r.name }
func (r asyncRef[I]) privateOperationRef() {}
func (r asyncRef[I]) privateAsyncRef()     {}

// SchemaID identifies a request/response/input schema version.
// Opaque string; meaning attaches in the derived contract.
type SchemaID string

// EffectID is one logical external mutation identity (hex).
type EffectID string

// Outcome is the internal effect-outcome protocol (v3 §11.5).
// Business handlers never observe OutcomeUnknown.
type Outcome uint8

const (
	OutcomeUnspecified Outcome = iota
	OutcomeApplied
	OutcomeNotApplied
	OutcomeUnknown
)

// CapabilityKind classifies provider capabilities (v3 §11).
type CapabilityKind uint8

const (
	CapabilityKindUnspecified CapabilityKind = iota
	CapabilityReadOnly
	CapabilityMutatingEffect
)

// IdempotencyMode declares provider key behavior (v3 §11.1).
type IdempotencyMode uint8

const (
	IdempotencyUnspecified IdempotencyMode = iota // admission rejects
	NoProviderIdempotency
	ProviderHonorsEffectID
	IdempotencyNotApplicable // required for CapabilityReadOnly
)

// RetentionKind distinguishes finite/never-expiring/N-A retention.
type RetentionKind uint8

const (
	RetentionUnspecified RetentionKind = iota // admission rejects for ProviderHonorsEffectID
	RetentionFinite
	RetentionNeverExpires
	RetentionNotApplicable // required with NoProviderIdempotency or ReadOnly
)

// IdempotencyRetention pairs the kind with its window (positive
// only for RetentionFinite).
type IdempotencyRetention struct {
	Kind   RetentionKind
	Window int64 // nanoseconds; positive only for RetentionFinite
}

// ProviderIdempotency is the full idempotency declaration.
type ProviderIdempotency struct {
	Mode      IdempotencyMode
	Scope     string // non-empty key scope for ProviderHonorsEffectID
	Retention IdempotencyRetention
}

// LimitState distinguishes finite/absent/unspecified provider limits.
type LimitState uint8

const (
	LimitUnspecified     LimitState = iota // adapter asserts nothing
	LimitFinite                            // values positive
	LimitNoProviderLimit                   // evidence-backed provider contract
)

// CountLimit bounds concurrency (Value positive iff LimitFinite).
type CountLimit struct {
	State LimitState
	Value uint64
}

// RateLimit bounds request rate (both positive iff LimitFinite).
type RateLimit struct {
	State    LimitState
	Requests uint64
	PerNanos int64
}

// Limits scopes quota identity + bounds (v3 §11.3). Scope is
// engine-derived from trusted connection metadata, never input.
type Limits struct {
	Scope          string
	MaxConcurrency CountLimit
	Rate           RateLimit
}

// CapabilityDeclaration is the static provider contract (v3 §11).
type CapabilityDeclaration struct {
	Name         string
	Kind         CapabilityKind
	RequestType  SchemaID
	ResponseType SchemaID
	Limits       Limits
	Idempotency  ProviderIdempotency
}

// Connection is the engine-constructed, tenant-bound provider
// transport (v3 §11.2). DELIBERATELY UNSEALED (AP1-B1): unlike
// contexts, Connection is never passed INTO engine APIs —
// adapters only RECEIVE it — so an unexported seal would block
// the runtime's own transport without closing any injection
// point (verified: no engine API takes a Connection from app
// code). Construction stays engine-side (runtime/fx.NewConn).
type Connection interface {
	Do(ctx any, req ProviderRequest) (ProviderResponse, error)
}

// ProviderRequest is a constrained outbound call: relative path,
// bounded body, no caller credential headers (rejected).
type ProviderRequest struct {
	Method string
	Path   string // relative to the configured origin; absolute rejected
	Query  map[string]string
	Header map[string]string // authorization/credential headers rejected
	Body   []byte            // bounded by connection policy
}

// ProviderResponse is a bounded provider reply.
type ProviderResponse struct {
	StatusCode int
	Header     map[string]string
	Body       []byte
}

// Capability is a typed mutating provider adapter (v3 §11).
// Call issues one attempt; Reconcile resolves ambiguity with
// evidence; Classify maps errors to outcomes (NotApplied only
// with proof of non-application, else Unknown).
type Capability[Request, Response any] interface {
	// Ref names the declared capability (CapabilityRef stays a
	// struct — embedding it here is illegal Go; the v3
	// interface-embedding sketch is illustrative only).
	Ref() CapabilityRef
	Call(ctx any, conn Connection, req Request, id EffectID) (Response, error)
	Reconcile(ctx any, conn Connection, req Request, id EffectID) (Response, Outcome, error)
	Classify(err error) Outcome
}

// ReadCapability is a side-effect-free provider read adapter,
// invocable only inside Load (v3 §5.3).
type ReadCapability[Request, Response any] interface {
	Ref() CapabilityRef
	Read(ctx any, conn Connection, req Request) (Response, error)
}

// Record is one source record with stable identity (v3 §12).
type Record[T any] struct {
	ID    string
	Value T
}

// Cursor is an opaque bounded versioned source cursor.
type Cursor []byte

// Page is one source listing page.
type Page[T any] struct {
	Records []Record[T]
	Next    Cursor
	Done    bool
}

// SourceConnectionDeclaration constrains one source connection.
type SourceConnectionDeclaration struct {
	Name   string
	Scopes []string
	Limits Limits
}

// SourceConnectionRef names a declared source connection.
type SourceConnectionRef interface {
	Name() string
	Declaration() SourceConnectionDeclaration
}

// SourceDeclaration is the static source contract (v3 §12.1),
// including the stable-snapshot guarantee statement.
type SourceDeclaration struct {
	Name              string
	Schema            SchemaID
	Connections       []SourceConnectionRef
	RecordIdentity    SchemaID
	CursorFormat      SchemaID
	SnapshotSemantics string // must identify the stable-snapshot guarantee
}

// SourceContext resolves declared connections for the trusted
// tenant at execution time (v3 §12). Sealed; engine-built.
type SourceContext interface {
	Connection(SourceConnectionRef) (Connection, error)
	BatchLogicalKey() string
	privateSourceContext()
}

// Source lists stable record pages (v3 §12).
type Source[Q, T any] interface {
	Name() string
	Declaration() SourceDeclaration
	Read(ctx any, sc SourceContext, q Q, cursor Cursor) (Page[T], error)
}

// sourceLike is the non-generic Source shape: every Source[Q,T]
// satisfies it structurally. Registration uses it to find (and
// admit) the Batch source argument without reflection.
type sourceLike interface {
	Name() string
	Declaration() SourceDeclaration
}

// admitSource enforces v3 §12.1 declaration completeness +
// the stable-snapshot statement (snapshot admission). Empty
// identity/schema/cursor/guarantee fields fail closed: a source
// that cannot NAME its snapshot guarantee cannot be trusted to
// reproduce it after a crash.
func admitSource(op string, d SourceDeclaration) {
	if d.Name == "" {
		panic("sdk: Batch " + op + " source needs a stable name (v3 §12.1)")
	}
	if d.Schema == "" {
		panic("sdk: Batch " + op + " source needs a schema identity (v3 §12.1)")
	}
	if d.RecordIdentity == "" {
		panic("sdk: Batch " + op + " source needs record identity semantics (v3 §12.1)")
	}
	if d.CursorFormat == "" {
		panic("sdk: Batch " + op + " source needs a cursor format version (v3 §12.1)")
	}
	if d.SnapshotSemantics == "" {
		panic("sdk: Batch " + op + " source must state its stable-snapshot guarantee (v3 §12.1)")
	}
	for _, c := range d.Connections {
		if c == nil || c.Name() == "" {
			panic("sdk: Batch " + op + " source declares an unnamed connection (v3 §12.1)")
		}
	}
}

// DeliveryMode selects one-shot vs repeat signal semantics.
type DeliveryMode uint8

const (
	DeliveryUnspecified DeliveryMode = iota
	DeliveryOnce
	DeliveryRepeat
)

// Once marks a one-shot signal declaration.
func Once() any { return struct{ mode DeliveryMode }{DeliveryOnce} }

// Repeat marks a repeatable signal declaration.
func Repeat() any { return struct{ mode DeliveryMode }{DeliveryRepeat} }

// NewSignal declares a typed general signal (v3 §10). Returns the
// name for admission recognition (mirrors Approval).
func NewSignal[T any](name string, opts ...any) string {
	if name == "" {
		panic("sdk: signal name required")
	}
	recordSignalDecl(name, false, opts)
	return name
}

// ApprovalSubjectRef names the subject's database row for
// engine-held serialization (v3 §10.4 row lock). Table is an
// optionally schema-qualified identifier; Key maps PK columns
// to values (every mutation of subject state MUST UPDATE this
// row — draft rows serve create-patterns). REQUIRED: a binder
// that omits it (or names an unlockable row) is inadmissible
// (wait-park fails terminally; delivery rejects).
type ApprovalSubjectRef struct {
	Table string
	Key   map[string]any
}

// ApprovalSubject binds an approval to its exact shown subject.
type ApprovalSubject[View any] struct {
	ID       string
	Revision uint64
	View     View
	Lock     ApprovalSubjectRef
}

// LoadReader is the sealed Load callback context (v3 §5.3):
// read-only DB, recorded Now/NewID, no retention past return.
// LoadReader is the Load callback context: tx-scoped read handle,
// recorded time/IDs, side-effect-free capability reads.
// DELIBERATELY UNSEALED (AP1-B, same rule as Connection): the
// runtime implements it, and no engine API takes one from app
// code (verified) — a seal would block the runtime for nothing.
// Re-seal + bridge if an injection point ever appears.
type LoadReader interface {
	DB() ReadOnlyDB
	Read(cap CapabilityRef, req any) (any, error)
	Now() time.Time // authoritative DB time (recorded)
	NewID() string
}

// SignalPolicyReader is the sealed Authorize context (v3 §10.2):
// transaction-consistent reads only.
type SignalPolicyReader interface {
	DB() ReadOnlyDB
	Now() time.Time
	privateSignalPolicyReader()
}

// ApprovalReader is the sealed BindTo context (v3 §10.4):
// query-only over a lock-capable delivery transaction.
type ApprovalReader interface {
	DB() ReadOnlyDB
	Now() time.Time
	privateApprovalReader()
}

// Trigger attaches ingress to exactly one async operation (v3
// §3.4/§13). Builders record declarations; the runtime wires
// tenant binding, authentication, and event identity.
type Trigger struct {
	ID   string
	Kind string // "schedule" | "webhook"
}

type triggersMarker struct {
	trigs []Trigger
}

// WithTriggers attaches triggers to a Job/Batch/Flow registration.
func WithTriggers(trigs ...Trigger) any { return triggersMarker{trigs} }

// OnSchedule declares a schedule trigger (occurrence identity +
// input mapping are recorded on the trigger at runtime wiring).
func OnSchedule(id string) Trigger {
	if id == "" {
		panic("sdk: schedule trigger id required")
	}
	return Trigger{ID: id, Kind: "schedule"}
}

// OnWebhook declares a webhook trigger (verification + decode
// are bound at runtime wiring).
func OnWebhook(id string) Trigger {
	if id == "" {
		panic("sdk: webhook trigger id required")
	}
	return Trigger{ID: id, Kind: "webhook"}
}
