package execb

// Signal + approval delivery engine (AP1-D-03, v3 §10/§20.2).
// Validation runs INSIDE the caller tx (Commands and flow Tx
// callbacks alike (P-3 verified)): permission, policy, approval
// revalidation (ENGINE-held subject FOR SHARE on binder-declared
// coordinates + compare-and-accept — the §20.2 linearization
// point; binder locking reads are redundant defense-in-depth,
// never the mechanism), expiry, one-shot/repeat identity, then
// signal insert + resume enqueue commit atomically (no lost
// wakeup by construction — the resume job exists iff the
// signal does).
//
// Identity discipline (mirrors intake convergence exactly):
//   - Only ACCEPTS are recorded (with value hash). Rejections
//     record nothing (each redelivery revalidates fresh — state
//     may have changed (shown now, restored grant, ...)).
//   - Same identity + same hash → converge (return recorded
//     accept; no second signal row, no second resume).
//   - Same identity + different hash → loud conflict (repeat)
//     or already-consumed (one-shot scope hit), never silent.
// One-shot scope identity is the fixed event "once"; repeat
// identities are sender event IDs (empty refused — v3 §10.1
// inadmissible). Repeat order is accepted-commit order (id
// order — ParkWait consumes lowest-id first); provider sequence
// is unavailable to the engine (§10.1 declares no accessor —
// documented reading, see ap1-dsig).
//
// Policy versions (v3 §10.7, split across slices): D-03 records
// the authorizer identity at first sight (wait marker) and
// REJECTS deliveries under a mismatched bound policy (never
// silently evaluates old pendings under new semantics —
// fail-closed; D-04 upgrades the reject to hold+route once the
// routing registry exists to resolve it). Admit derives the
// policy fingerprint (Authorize canonical text) into the
// contract — see admit signal derivation.
//
// Rejection evidence: in-tx audit INSERTs (evidence-grade
// narrative — stronger durability than R25's best-effort, same
// non-load-bearing role (nothing reads them back)).

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
)

// Delivery outcomes (control types — business outcomes, not failures).
type (
	// DeliveryRejected reports a terminal validation refusal (revalidate
	// on redelivery — rejections record nothing).
	DeliveryRejected struct{ Reason string }
	// DeliveryHeld reports a transient hold (policy mismatch — retry
	// after alignment; D-04's registry routes these).
	DeliveryHeld struct{ Reason string }
	// DeliveryConflict reports same-identity/different-value (repeat)
	// or already-consumed (one-shot scope hit).
	DeliveryConflict struct{ Reason string }
	// ApprovalVoidError reports a stale approval at apply time:
	// the subject moved after acceptance, so the accepted
	// decision authorizes nothing (terminal — the flow must
	// obtain a new approval; redriving the same decision is
	// futile, never retried).
	ApprovalVoidError struct{ Reason string }
	// ApprovalInadmissibleError reports an approval that cannot
	// meet the serialization contract (no lockable subject
	// row — terminal at wait-park; a deterministic Miniapp
	// bug, never self-healing).
	ApprovalInadmissibleError struct{ Reason string }
)

func (e *DeliveryRejected) Error() string { return "execb: delivery rejected: " + e.Reason }
func (e *DeliveryHeld) Error() string     { return "execb: delivery held: " + e.Reason }
func (e *DeliveryConflict) Error() string { return "execb: delivery conflict: " + e.Reason }
func (e *ApprovalVoidError) Error() string {
	return "execb: approval void (stale subject): " + e.Reason
}
func (e *ApprovalInadmissibleError) Error() string {
	return "execb: approval inadmissible: " + e.Reason
}

// SignalBinding is the host-side signal declaration mirror (values
// MUST equal the sdk-registered decl — BindSignal enforces).
type SignalBinding[T any] struct {
	Name       string
	Mode       sdk.DeliveryMode
	Permission string
	Authorize  sdk.SignalAuthorizer[T]
	Expiry     time.Duration
	NoExpiry   bool
}

// ApprovalBinding is the host-side approval mirror.
type ApprovalBinding[I, D, V any] struct {
	Name       string
	Permission string
	Binder     sdk.ApprovalBinder[I, V]
	Authorize  sdk.SignalAuthorizer[D]
	Expiry     time.Duration
	NoExpiry   bool
}

// boundSignal is the type-erased signal binding.
type boundSignal struct {
	decl      sdk.SignalDecl
	authorize func(ctx context.Context, q sdk.TxQuerier, now time.Time, principal string, value json.RawMessage) error
	bind      func(ctx context.Context, q sdk.TxQuerier, now time.Time, input json.RawMessage) (boundSubject, error)
}

// lookupSignal reads one bound signal under flowsMu (NF-03:
// worker/delivery paths overlap bind-time registration —
// registration has no freeze point — so unguarded reads race
// binds). The returned binding is immutable after insert
// (safe to use past the unlock). Never call while holding
// flowsMu (Go RWMutex self-deadlocks); bind paths under a
// held write lock use direct map access instead.
func (h *Host) lookupSignal(op, name string) (*boundSignal, bool) {
	h.flowsMu.RLock()
	defer h.flowsMu.RUnlock()
	sig, ok := h.signals[op][name]
	return sig, ok
}

// boundSubject is one BindTo resolution: shown identity +
// revision + canonical view bytes + engine lock coordinates
// (the subject row the engine serializes against).
type boundSubject struct {
	id   string
	rev  uint64
	view []byte
	lock sdk.ApprovalSubjectRef
}

// BindSignal registers a general signal (mirror-checked against the
// sdk declaration: mode/permission/expiry/authorizer-identity MUST
// match — fail closed on operator drift (a wrong authorizer is an
// access-control bypass risk, so this check is load-bearing)).
func BindSignal[T any](h *Host, op string, b SignalBinding[T]) error {
	if h == nil || op == "" {
		return fmt.Errorf("execb: host and operation required")
	}
	// Pure preamble (no registry, no flowsMu): declaration +
	// mirror checks run BEFORE the registry section so the
	// write lock never spans the sdk registry lock.
	decl, err := sdk.SignalDeclOf(b.Name)
	if err != nil {
		return fmt.Errorf("execb: %w", err)
	}
	if decl.IsApproval {
		return fmt.Errorf("execb: %q is an approval (BindApproval, not BindSignal)", b.Name)
	}
	if err := checkSignalMirror(b.Name, decl, b.Mode, b.Permission, b.Expiry, b.NoExpiry, b.Authorize); err != nil {
		return err
	}
	// Registry section (NF-03: one flowsMu write lock covers
	// the flow reads AND the signals insert — direct map
	// access only, no helpers (self-deadlock rule). Reject
	// before insert: failed binds register nothing.
	h.flowsMu.Lock()
	defer h.flowsMu.Unlock()
	versions, ok := h.flowVersions[op]
	if !ok {
		return fmt.Errorf("execb: signal %q bound to unbound flow %q", b.Name, op)
	}
	subscribed := false
	for _, bf := range versions {
		if bf.signals[b.Name] {
			subscribed = true
			break
		}
	}
	if !subscribed {
		return fmt.Errorf("execb: signal %q not subscribed by flow %q (add WithSignals)", b.Name, op)
	}
	if h.signals == nil {
		h.signals = map[string]map[string]*boundSignal{}
	}
	if h.signals[op] == nil {
		h.signals[op] = map[string]*boundSignal{}
	}
	auth := b.Authorize
	h.signals[op][b.Name] = &boundSignal{decl: decl,
		authorize: func(ctx context.Context, q sdk.TxQuerier, now time.Time, principal string, value json.RawMessage) error {
			if auth == nil {
				return nil
			}
			var typed T
			if err := json.Unmarshal(value, &typed); err != nil {
				return fmt.Errorf("execb: signal %q value undecodable: %w", b.Name, err)
			}
			return auth(sdk.NewSignalPolicyReader(now, q), principal, typed)
		}}
	return nil
}

// BindApproval registers an approval signal (same mirror discipline
// + binder presence enforced).
func BindApproval[I, D, V any](h *Host, op string, b ApprovalBinding[I, D, V]) error {
	if h == nil || op == "" {
		return fmt.Errorf("execb: host and operation required")
	}
	// Pure preamble (no registry, no flowsMu): declaration +
	// mirror + binder checks run BEFORE the registry section
	// so the write lock never spans the sdk registry lock.
	decl, err := sdk.SignalDeclOf(b.Name)
	if err != nil {
		return fmt.Errorf("execb: %w", err)
	}
	if !decl.IsApproval {
		return fmt.Errorf("execb: %q is a signal (BindSignal, not BindApproval)", b.Name)
	}
	if err := checkSignalMirror(b.Name, decl, sdk.DeliveryOnce, b.Permission, b.Expiry, b.NoExpiry, b.Authorize); err != nil {
		return err
	}
	if b.Binder == nil {
		return fmt.Errorf("execb: approval %q without Binder", b.Name)
	}
	// Registry section (NF-03: one flowsMu write lock covers
	// the flow reads, the forced-mark check, AND the signals
	// insert — direct map access only, no helpers
	// (self-deadlock rule). Atomicity is load-bearing: a
	// concurrent BindFlow must see either the pre-approval or
	// the post-approval registry, never a checked-but-
	// uninserted middle (that gap admitted NF-03 pairs).
	h.flowsMu.Lock()
	defer h.flowsMu.Unlock()
	versions, ok := h.flowVersions[op]
	if !ok {
		return fmt.Errorf("execb: approval %q bound to unbound flow %q", b.Name, op)
	}
	subscribed := false
	for _, bf := range versions {
		if bf.signals[b.Name] {
			subscribed = true
			break
		}
	}
	if !subscribed {
		return fmt.Errorf("execb: approval %q not subscribed by flow %q (add WithSignals)", b.Name, op)
	}
	// F-03 forced-mark admission (v3 §10.4 apply-time rule):
	// every bound flow version consuming this approval must
	// mark ≥1 applying Tx AFTER the approval's Wait site.
	// Unmarked flows could apply stale decisions through a
	// plain Tx with no engine check — inadmissible. Same-flow
	// only (the accept record binds to this execution; cross-
	// flow application cannot be attributed — inadmissible).
	for ver, bf := range versions {
		if err := requireApplyingTx(op, ver, bf, b.Name); err != nil {
			return err
		}
	}
	if h.signals == nil {
		h.signals = map[string]map[string]*boundSignal{}
	}
	if h.signals[op] == nil {
		h.signals[op] = map[string]*boundSignal{}
	}
	auth, binder := b.Authorize, b.Binder
	h.signals[op][b.Name] = &boundSignal{decl: decl,
		authorize: func(ctx context.Context, q sdk.TxQuerier, now time.Time, principal string, value json.RawMessage) error {
			if auth == nil {
				return nil
			}
			var typed D
			if err := json.Unmarshal(value, &typed); err != nil {
				return fmt.Errorf("execb: approval %q decision undecodable: %w", b.Name, err)
			}
			return auth(sdk.NewSignalPolicyReader(now, q), principal, typed)
		},
		bind: func(ctx context.Context, q sdk.TxQuerier, now time.Time, input json.RawMessage) (boundSubject, error) {
			var typed I
			if err := json.Unmarshal(input, &typed); err != nil {
				return boundSubject{}, fmt.Errorf("execb: approval %q input undecodable: %w", b.Name, err)
			}
			sub, err := binder(sdk.NewApprovalReader(now, q), typed)
			if err != nil {
				return boundSubject{}, err
			}
			view, err := json.Marshal(sub.View)
			if err != nil {
				return boundSubject{}, fmt.Errorf("execb: approval %q view unserializable: %w", b.Name, err)
			}
			return boundSubject{id: sub.ID, rev: sub.Revision, view: view, lock: sub.Lock}, nil
		}}
	return nil
}

// requireApplyingTx enforces the F-03 mark: version ver of op
// must carry a Tx site marked for signal positioned after the
// signal's Wait site (manifest order — the applying Tx runs
// after consumption, never before).
func requireApplyingTx(op string, ver int, bf boundFlow, signal string) error {
	waitAt := -1
	for i, s := range bf.manifest.Sites {
		if s.Verb == "Wait" && s.Signal == signal {
			waitAt = i
			break
		}
	}
	if waitAt < 0 {
		return fmt.Errorf("execb: approval %q: flow %q v%d never waits for it (bind the Wait first)",
			signal, op, ver)
	}
	for i, s := range bf.manifest.Sites {
		if s.Verb == "Tx" && s.Approval == signal && i > waitAt {
			return nil
		}
	}
	return fmt.Errorf("execb: approval %q: flow %q v%d has no applying Tx marked for it "+
		"(mark the applying Tx with TxApproval after the wait — unmarked flows cannot apply approvals)",
		signal, op, ver)
}

// checkSignalMirror enforces host-bind ≡ sdk-decl (values + authorizer
// identity by func name — stable per build; renames fail loud).
func checkSignalMirror[T any](name string, decl sdk.SignalDecl, mode sdk.DeliveryMode, perm string, exp time.Duration, noexp bool, auth sdk.SignalAuthorizer[T]) error {
	if decl.Mode != mode {
		return fmt.Errorf("execb: signal %q mode mismatch (declared %d, bound %d)", name, decl.Mode, mode)
	}
	if decl.Permission != perm {
		return fmt.Errorf("execb: signal %q permission mismatch (declared %q, bound %q)", name, decl.Permission, perm)
	}
	if decl.Expiry != exp || decl.NoExpiry != noexp {
		return fmt.Errorf("execb: signal %q expiry mismatch (declared %v/%v, bound %v/%v)",
			name, decl.Expiry, decl.NoExpiry, exp, noexp)
	}
	if !decl.NoExpiry && decl.Expiry <= 0 {
		return fmt.Errorf("execb: signal %q Expires must be positive (got %v)", name, decl.Expiry)
	}
	if (auth == nil) != !decl.HasAuth {
		return fmt.Errorf("execb: signal %q authorizer presence mismatch", name)
	}
	// Func identity via shared helper (same build ⇒ comparable names).
	if auth != nil && decl.HasAuth {
		if got := sdk.FuncNameOf(auth); got != decl.AuthName {
			return fmt.Errorf("execb: signal %q authorizer mismatch (declared %s, bound %s)", name, decl.AuthName, got)
		}
	}
	return nil
}

// txQuerier adapts pgx.Tx to sdk.TxQuerier (read-only by interface).
type txQuerier struct {
	tx pgx.Tx
}

func (q txQuerier) Query(ctx context.Context, sql string, args ...any) (sdk.Rows, error) {
	rows, err := q.tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (q txQuerier) QueryRow(ctx context.Context, sql string, args ...any) sdk.Row {
	return q.tx.QueryRow(ctx, sql, args...)
}

// BindGrants installs the K3 policy delivery permission checks
// evaluate against (in-tx, row-locked — the revocation
// linearization peer). Required before any guarded delivery.
func (h *Host) BindGrants(g *fx.GrantStore) {
	h.grants = g
}

// DeliverHookFor builds the sdk.DeliverHook over one caller tx
// (tenant + principal from the trusted invocation; river client
// for the atomic resume enqueue). All validation reads run in
// tx (consistent snapshot; the tx holds the approval subject
// row FOR SHARE via binder-declared coordinates — engine-held,
// not Miniapp-held).
func (h *Host) DeliverHookFor(tx pgx.Tx, client *river.Client[pgx.Tx], tenant, principal string) sdk.DeliverHook {
	return &deliverHook{host: h, tx: tx, client: client, tenant: tenant, principal: principal}
}

type deliverHook struct {
	host      *Host
	tx        pgx.Tx
	client    *river.Client[pgx.Tx]
	tenant    string
	principal string
}

func (d *deliverHook) DeliverSignal(w sdk.Writer, site, execRef, signalName, eventID string, value any) error {
	_ = w
	_ = site
	ctx := context.Background()
	// Resolve the execution (engine-issued refs only — opaque by
	// construction, resolved via the Start-written row, never parsed).
	var tenant, op, key string
	err := d.tx.QueryRow(ctx, `SELECT tenant_id, operation, logical_key FROM miniapp_exec_refs
WHERE exec_ref = $1`, execRef).Scan(&tenant, &op, &key)
	if err != nil {
		return &DeliveryRejected{Reason: "unknown execution ref"}
	}
	if tenant != d.tenant {
		return &DeliveryRejected{Reason: "execution belongs to another tenant"}
	}
	// Flow + signal binding (WithSignals membership enforced —
	// signals cannot float across flows).
	if _, ok := d.host.latestFlow(op); !ok {
		return &DeliveryRejected{Reason: "unknown flow operation"}
	}
	sig, ok := d.host.lookupSignal(op, signalName)
	if !ok {
		return &DeliveryRejected{Reason: "signal not bound to flow"}
	}
	// Target workflow must exist and be non-terminal (T1's
	// insert would orphan into terminal rows silently — the
	// engine refuses loudly instead (deterministic, no burn)).
	var status string
	err = d.tx.QueryRow(ctx, `SELECT status FROM durable_workflows
WHERE tenant_id = $1 AND id = $2`, d.tenant, key).Scan(&status)
	if err != nil {
		return &DeliveryRejected{Reason: "unknown workflow (flow never ran?)"}
	}
	if tdurable.Status(status).Terminal() {
		return &DeliveryRejected{Reason: "workflow terminal (no delivery to completed/failed/canceled)"}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return &DeliveryRejected{Reason: "value unserializable"}
	}
	// Authoritative tx time (single read, used for expiry + readers).
	var now time.Time
	if err := d.tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	return d.deliverTx(ctx, op, key, sig, eventID, raw, now.UTC())
}
