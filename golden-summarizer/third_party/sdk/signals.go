package sdk

// Signal declarations + delivery dispatch (v3 §10, AP1-D-03).
// Declarations (NewSignal/Approval + markers) record into a
// process-global registry keyed by signal name (names are
// globally unique-or-identical — duplicate names with different
// content panic fail-closed, like duplicate op names per app).
// The registry exists so host binds (BindSignal/BindApproval)
// can MIRROR-CHECK operator values against declared ones —
// without it, a host could silently bind the wrong mode,
// permission, expiry, or (security-critical) authorizer.
// WithSignals attaches declared names to a Flow registration
// (resolved lazily at host bind — fail-closed on undeclared).
//
// Delivery runs through DeliverHook bound to Writers (Commands
// and flow Tx callbacks alike — both txs are lock-capable,
// verified (P-3)): the delivery validation (permission, policy,
// approval revalidation, expiry, one-shot/repeat identity)
// executes INSIDE the caller tx (InsertSignalTx + resume enqueue
// commit atomically — no lost wakeup by construction).

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"time"
)

// SignalDecl is the parsed declaration every signal/approval carries.
type SignalDecl struct {
	Name       string
	IsApproval bool
	Mode       DeliveryMode
	Permission string
	HasAuth    bool
	AuthName   string // authorizer func name (mirror-check identity)
	HasBinder  bool   // approvals only
	BinderName string
	Expiry     time.Duration
	HasExpiry  bool
	NoExpiry   bool
}

var signalRegistry = struct {
	sync.Mutex
	decls map[string]SignalDecl
}{decls: map[string]SignalDecl{}}

// recordSignalDecl parses + records one declaration (fail-closed
// on duplicates-with-differences and on missing expiry disposition).
func recordSignalDecl(name string, isApproval bool, opts []any) {
	d := SignalDecl{Name: name, IsApproval: isApproval}
	var sawMode, sawExp bool
	for _, o := range opts {
		switch t := o.(type) {
		case struct{ mode DeliveryMode }:
			d.Mode = t.mode
			sawMode = true
		case struct{ Permission string }:
			d.Permission = t.Permission
		case time.Duration:
			d.Expiry = t
			d.HasExpiry = true
			sawExp = true
		case noExpiryMarker:
			d.NoExpiry = true
			sawExp = true
		default:
			// Authorize/BindTo carry raw funcs — distinguished by
			// arity via reflection (Authorize: 3 in (reader,
			// principal, payload); BindTo: 2 in (reader, input)).
			if isFunc(o) {
				n := funcNameOf(o)
				nin := funcNumIn(o)
				if nin == 3 {
					d.HasAuth = true
					d.AuthName = n
				} else if nin == 2 {
					d.HasBinder = true
					d.BinderName = n
				} else {
					panic(fmt.Sprintf("sdk: signal %q func opt with %d inputs (Authorize takes 3, BindTo takes 2)", name, nin))
				}
				continue
			}
			panic(fmt.Sprintf("sdk: signal %q unknown option %T", name, o))
		}
	}
	if !isApproval && !sawMode {
		panic(fmt.Sprintf("sdk: signal %q needs Once() or Repeat() (v3 §10.1)", name))
	}
	if isApproval {
		d.Mode = DeliveryOnce // v3 §10.4: approvals are always one-shot (not a silent default — the defined semantic)
	}
	if !sawExp {
		panic(fmt.Sprintf("sdk: signal %q needs Expires(d) or NoExpiry() (no silent default, v3 §10.1)", name))
	}
	if d.NoExpiry && d.HasExpiry {
		panic(fmt.Sprintf("sdk: signal %q sets both Expires and NoExpiry", name))
	}
	if isApproval && !d.HasBinder {
		panic(fmt.Sprintf("sdk: approval %q needs BindTo (v3 §10.4)", name))
	}
	signalRegistry.Lock()
	defer signalRegistry.Unlock()
	if prev, dup := signalRegistry.decls[name]; dup {
		if prev != d {
			panic(fmt.Sprintf("sdk: signal %q redeclared with different content", name))
		}
		return
	}
	signalRegistry.decls[name] = d
}

// noExpiryMarker is the explicit NoExpiry record (NOT nil — absent
// expiry must fail closed, so absence and explicitness differ).
type noExpiryMarker struct{}

// SignalDeclOf resolves a declared signal (fail-closed on undeclared).
func SignalDeclOf(name string) (SignalDecl, error) {
	signalRegistry.Lock()
	defer signalRegistry.Unlock()
	d, ok := signalRegistry.decls[name]
	if !ok {
		return SignalDecl{}, fmt.Errorf("sdk: signal %q not declared", name)
	}
	return d, nil
}

// isFunc reports func values (for Authorize/BindTo opts).
func isFunc(v any) bool {
	return v != nil && reflect.ValueOf(v).Kind() == reflect.Func
}

// FuncNameOf names a func value (qualified path — stable per build;
// inlining misattributes deterministically (same build ⇒ same name),
// so equality remains sound for host-bind mirror-checks).
func FuncNameOf(v any) string {
	return funcNameOf(v)
}

// funcNameOf names a func value (qualified path — stable per build;
// inlining misattributes deterministically (same build ⇒ same name),
// so equality remains sound for mirror-checks).
func funcNameOf(v any) string {
	pc := reflect.ValueOf(v).Pointer()
	if fn := runtime.FuncForPC(pc); fn != nil {
		return fn.Name()
	}
	return "unknown-func"
}

// funcNumIn counts a func's inputs (Authorize=3, BindTo=2).
func funcNumIn(v any) int {
	return reflect.ValueOf(v).Type().NumIn()
}

// SignalAuthorizer is the pure policy function (v3 §10.2): reader +
// principal (string, engine-authenticated) + typed payload. Arity 3
// is load-bearing (the registry distinguishes Authorize from BindTo
// by arity — see recordSignalDecl).
type SignalAuthorizer[T any] func(SignalPolicyReader, string, T) error

// ApprovalBinder resolves the approval subject + view (v3 §10.4).
// Arity 2 (reader + input) distinguishes it from Authorize.
type ApprovalBinder[I, View any] func(ApprovalReader, I) (ApprovalSubject[View], error)

// TxQuerier is the runtime's tx-scoped query surface (implemented
// over pgx.Tx; read-only by interface — no Exec).
type TxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) Row
}

// querierDB adapts a TxQuerier to ReadOnlyDB (sdk-owned; the raw
// SQL (including FOR SHARE) passes through — the tx underneath
// is lock-capable by construction (verified, P-3)). Binder
// locking reads are permitted but redundant: the engine holds
// the subject row itself (binder-declared coordinates, F-03),
// so serialization never depends on Miniapp locking discipline.
type querierDB struct {
	q TxQuerier
}

func (d querierDB) Query(ctx context.Context, sql string, args ...any) (Rows, error) {
	return d.q.Query(ctx, sql, args...)
}
func (d querierDB) QueryRow(ctx context.Context, sql string, args ...any) Row {
	return d.q.QueryRow(ctx, sql, args...)
}

// signalPolicyReaderImpl is the engine Authorize context.
type signalPolicyReaderImpl struct {
	now time.Time
	db  ReadOnlyDB
}

func (r *signalPolicyReaderImpl) privateSignalPolicyReader() {}
func (r *signalPolicyReaderImpl) Now() time.Time             { return r.now }
func (r *signalPolicyReaderImpl) DB() ReadOnlyDB             { return r.db }

// NewSignalPolicyReader builds the Authorize context (engine-only:
// tx-consistent reads + authoritative time, no writes/effects).
func NewSignalPolicyReader(now time.Time, q TxQuerier) SignalPolicyReader {
	if q == nil {
		panic("sdk: NewSignalPolicyReader requires a querier")
	}
	return &signalPolicyReaderImpl{now: now, db: querierDB{q: q}}
}

// approvalReaderImpl is the engine BindTo context.
type approvalReaderImpl struct {
	now time.Time
	db  ReadOnlyDB
}

func (r *approvalReaderImpl) privateApprovalReader() {}
func (r *approvalReaderImpl) Now() time.Time         { return r.now }
func (r *approvalReaderImpl) DB() ReadOnlyDB         { return r.db }

// NewApprovalReader builds the BindTo context (engine-only:
// query-only over the lock-capable delivery/entry transaction).
func NewApprovalReader(now time.Time, q TxQuerier) ApprovalReader {
	if q == nil {
		panic("sdk: NewApprovalReader requires a querier")
	}
	return &approvalReaderImpl{now: now, db: querierDB{q: q}}
}

// DeliverHook is implemented by the runtime executor and bound to
// Writers that support delivery (Commands + flow Tx callbacks).
// Runs INSIDE the caller tx (lock-capable): validation + signal
// insert + resume enqueue commit atomically.
type DeliverHook interface {
	DeliverSignal(w Writer, site, targetName, signalName, eventID string, value any) error
}

// BindDelivery binds delivery to a Writer (engine-only).
func BindDelivery(w Writer, hook DeliverHook) {
	wr, ok := w.(*writer)
	if !ok || hook == nil {
		panic("sdk: BindDelivery requires an engine Writer and hook")
	}
	wr.deliver = hook
}
