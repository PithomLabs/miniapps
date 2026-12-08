package sdk

// Engine-constructed Class A contexts (plan AP1-A-01, v3 §5/§5.1).
// Design note (sealed-constructor bridge): the Reader/Writer
// interfaces are sealed by unexported markers, so ONLY this package
// can implement them — but the executor lives in ANOTHER module
// (runtime/) and must construct them. Constructors here take the
// narrow stdlib-only Queryer interfaces below (never pgx: this
// module stays dependency-free and sandbox-vendored); the runtime
// adapts pgx.Tx onto Queryer. Application code CAN call these
// constructors (needed for Miniapp unit tests), but that confers
// no privilege: the executor always builds fresh contexts and
// never accepts caller-supplied ones — a hand-built context only
// fools the caller's own handler in its own process.
// ReadOnlyDB exposes queries only (compiler bars writes; the
// PostgreSQL READ ONLY transaction is the backstop). TransactionDB
// adds Exec. Both are satisfied structurally by the runtime's
// pgx adapter (exact method sets verified in runtime tests).

import (
	"context"
	"time"
)

// Rows streams one result set. Satisfied by pgx.Rows (Next, Scan,
// Close, Err — exact signatures).
type Rows interface {
	Close()
	Err() error
	Next() bool
	Scan(dest ...any) error
}

// Row is a single-row result. Satisfied by pgx.Row.
type Row interface {
	Scan(dest ...any) error
}

// Queryer issues read queries. Satisfied by the runtime adapter
// (pgx.Tx.Query returns pgx.Rows, so a converting adapter is
// required — see runtime/execa/adapter.go).
type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) Row
}

// ReadOnlyDB is the query-only surface handed to Query handlers.
type ReadOnlyDB interface {
	Queryer
}

// TransactionDB is the read-write surface handed to Command
// handlers and Tx callbacks. Exec reports rows affected.
type TransactionDB interface {
	Queryer
	Exec(ctx context.Context, sql string, args ...any) (int64, error)
}

// reader is the engine Query context.
type reader struct {
	db  ReadOnlyDB
	now time.Time
	ctx context.Context
}

// DB returns the read-only transaction surface.
func (r *reader) DB() ReadOnlyDB { return r.db }

// Now returns authoritative transaction time (captured once per
// transaction by the executor — stable within the invocation).
func (r *reader) Now() time.Time { return r.now }

// Context returns the invocation context (Background if unbound).
func (r *reader) Context() context.Context {
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

func (r *reader) privateReader() {}

// NewReader builds a Query context. The executor calls this with
// its tx adapter + invocation ctx; Miniapp unit tests may call it
// with fakes (nil ctx becomes Background).
func NewReader(ctx context.Context, db ReadOnlyDB, now time.Time) Reader {
	if db == nil {
		panic("sdk: NewReader requires a database handle")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &reader{db: db, now: now.UTC(), ctx: ctx}
}

// writer is the engine Command context.
type writer struct {
	db      TransactionDB
	now     time.Time
	ctx     context.Context
	exec    StarterHook // non-nil iff bound by BindExecution
	deliver DeliverHook // non-nil iff bound by BindDelivery
}

// DB returns the open write transaction (only — never a pool).
func (w *writer) DB() TransactionDB { return w.db }

// Now returns authoritative transaction time (captured once per
// transaction by the executor).
func (w *writer) Now() time.Time { return w.now }

// Context returns the invocation context (Background if unbound).
func (w *writer) Context() context.Context {
	if w.ctx == nil {
		return context.Background()
	}
	return w.ctx
}

func (w *writer) privateWriter() {}

// NewWriter builds a Command context (see NewReader).
func NewWriter(ctx context.Context, db TransactionDB, now time.Time) Writer {
	if db == nil {
		panic("sdk: NewWriter requires a database handle")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &writer{db: db, now: now.UTC(), ctx: ctx}
}

// StarterHook is implemented by the runtime executor and bound to
// each Command Writer it creates (BindExecution). It carries the
// tenant, caller attribution, callee registry, and River client
// that Start needs and handlers must never see. No global hook
// registry exists: binding is per-Writer, so unhosted contexts
// (unit-test fakes) fail loudly instead of misrouting.
type StarterHook interface {
	StartJob(w Writer, site string, targetName string, in any) (string, error)
}

// BindExecution binds a runtime hook to a Command Writer. The
// executor calls this immediately after NewWriter; Miniapp unit
// tests leave Writers unbound (Start then panics by design).
func BindExecution(w Writer, hook StarterHook) {
	wr, ok := w.(*writer)
	if !ok || hook == nil {
		panic("sdk: BindExecution requires an engine Writer and hook")
	}
	wr.exec = hook
}
