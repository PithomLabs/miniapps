package minirun

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// Durable tick/batch cancellation (ADR-Kernel-0001, WU-BC rows
// 6/19 + 11/23 sub-parts): grant check + lifecycle transition + K6
// close move as ONE bundle (single tx on PG, single shared mutex on
// Memory). Entry/item/effect K3 checks stay check-then-act per the
// accepted precedent; ONLY cancellation requires the transactional
// policy, because only cancellation must observe-and-mutate shared
// lifecycle state atomically with its own authorization.
//
// Locking contract (Memory; PG mirrors via row locks, same order):
// the bundle mutex serializes grant-check, Revoke, lifecycle
// transition, and K6 close. Store-internal mutexes nest strictly
// inside it (never reverse) — deadlock-free by construction.
// Audit-first ordering: audits emit BEFORE the state writes they
// evidence, so a failed audit leaves zero state (PG mirrors via tx
// rollback); post-audit writes are infallible in-bounds (every
// writer for the key joins the same mutex).

// Tick-control lifecycle states (the tick linearization point).
const (
	TickControlRunning         = "running"
	TickControlCancelRequested = "cancel_requested"
	TickControlCanceled        = "canceled"
	TickControlCompleted       = "completed"
	TickControlFailed          = "failed"
)

// TickCanceledError reports a tick that reached terminal cancellation:
// requested by an authorized actor, observed, quiesced, and closed.
// The K6 claim carries the same text (Fail reason), so duplicates
// replay cancellation instead of re-executing.
type TickCanceledError struct {
	Tick   string
	Actor  string
	Reason string
}

func (e *TickCanceledError) Error() string {
	return fmt.Sprintf("kernel: tick %q canceled by %s (%s)", e.Tick, e.Actor, e.Reason)
}

// BatchCanceledError reports a batch that reached terminal
// cancellation. Committed item outcomes persist (recorded in the
// report); unstarted items never run.
type BatchCanceledError struct {
	Batch  string
	Actor  string
	Reason string
}

func (e *BatchCanceledError) Error() string {
	// Cursor rows carry no actor/reason (bundle-internal refusals
	// lack provenance — the cancel audit trail has it), so omit
	// empties rather than printing dangling "by  ()".
	if e.Actor == "" && e.Reason == "" {
		return fmt.Sprintf("kernel: batch %q canceled", e.Batch)
	}
	return fmt.Sprintf("kernel: batch %q canceled by %s (%s)", e.Batch, e.Actor, e.Reason)
}

// ErrLifecycleUnavailable reports lifecycle-bundle operations on
// hand-built Stores without one (fail closed — never silently
// non-atomic, never cancel-blind execution).
var ErrLifecycleUnavailable = fmt.Errorf("kernel: lifecycle bundle unavailable (wire Memory/PG lifecycle into Stores)")

// ErrCancelNotRequested reports a settle call for work whose
// lifecycle was never cancel-requested. Settle converges an
// authorized request; it never initiates cancellation.
var ErrCancelNotRequested = fmt.Errorf("kernel: settle requires a recorded cancel request first")

// ErrLifecycleSkew reports a lifecycle/K6 state combination the
// bundles can never produce (e.g. completed control with an
// undecided K6 row): an invariant violation, failed closed loudly
// for investigation rather than guessed through.
var ErrLifecycleSkew = fmt.Errorf("kernel: lifecycle/K6 skew (invariant violation)")

// MaxTickFieldLen bounds tick-control key fields (mirror the K5/K6
// key rules).
const MaxTickFieldLen = 256

// TickControlKey identifies one tick's lifecycle record.
type TickControlKey struct {
	Tenant    string
	Namespace string
	Tick      string
}

// Validate rejects malformed tick-control keys.
func (k TickControlKey) Validate() error {
	for _, f := range []struct {
		name, value string
	}{{"tenant", k.Tenant}, {"namespace", k.Namespace}, {"tick", k.Tick}} {
		if f.value == "" {
			return fmt.Errorf("kernel: tick-control %s required", f.name)
		}
		if len(f.value) > MaxTickFieldLen {
			return fmt.Errorf("kernel: tick-control %s malformed", f.name)
		}
	}
	return nil
}

// TickControl is one tick's durable lifecycle state: the tick
// linearization point. Version fences concurrent transitions
// (single-winner per version — losers observe and stand down).
type TickControl struct {
	State   string
	Version int64
	Actor   string
	Reason  string
}

// Validate rejects malformed tick-control records (unknown state,
// negative version).
func (c TickControl) Validate() error {
	switch c.State {
	case TickControlRunning, TickControlCancelRequested, TickControlCanceled,
		TickControlCompleted, TickControlFailed:
	default:
		return fmt.Errorf("kernel: tick-control status %q invalid", c.State)
	}
	if c.Version < 0 {
		return fmt.Errorf("kernel: tick-control version %d invalid", c.Version)
	}
	return nil
}

// ErrNoTickControl reports a tick with no lifecycle record yet
// (never started, never pre-emptively canceled).
var ErrNoTickControl = fmt.Errorf("kernel: no such tick-control record")

// TickControlStore loads tick lifecycle records. All WRITES go
// through the AtomicLifecycle bundle (atomic with grant check + K6
// close) — there is intentionally no public Save.
type TickControlStore interface {
	Load(ctx context.Context, k TickControlKey) (TickControl, error)
}

// MemoryTickControl is the in-memory tick-control store. Its mutex
// protects the map only; lifecycle bundles additionally hold the
// shared bundle mutex across check+transition (consistent nesting
// order shared→store, never reverse).
type MemoryTickControl struct {
	mu   sync.Mutex
	runs map[TickControlKey]TickControl
}

// NewMemoryTickControl returns an empty tick-control store.
func NewMemoryTickControl() *MemoryTickControl {
	return &MemoryTickControl{runs: map[TickControlKey]TickControl{}}
}

// Load returns the record or ErrNoTickControl.
func (m *MemoryTickControl) Load(_ context.Context, k TickControlKey) (TickControl, error) {
	if err := k.Validate(); err != nil {
		return TickControl{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.runs[k]
	if !ok {
		return TickControl{}, ErrNoTickControl
	}
	return c, nil
}

// ErrTickControlConflict reports a lost lifecycle race: the record
// moved under the caller (another bundle transitioned first).
// Callers reload and follow the observed state (replay terminal,
// redrive live) — never overwrite.
var ErrTickControlConflict = fmt.Errorf("kernel: tick-control version conflict (lost race, reload)")

// transition moves k to state iff its version == expVersion (single
// critical section). Bundle-only: caller MUST hold the shared bundle
// mutex (MemoryLifecycle). Returns the post-call record in all
// cases: (new, nil) on success, (current, ErrTickControlConflict)
// on version mismatch, (zero, ErrNoTickControl) when absent.
// Already-at-target is idempotent success.
func (m *MemoryTickControl) transition(ck TickControlKey, expVersion int64, to, actor, reason string) (TickControl, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.runs[ck]
	if !ok {
		return TickControl{}, ErrNoTickControl
	}
	if cur.Version != expVersion {
		return cur, ErrTickControlConflict
	}
	if cur.State == to {
		return cur, nil
	}
	cur.State, cur.Actor, cur.Reason = to, actor, reason
	cur.Version++
	m.runs[ck] = cur
	return cur, nil
}

// ensure creates a record with the given state (version 1) if
// absent, else returns the existing record unchanged. Bundle-only
// like transition. Used ONLY for never-tracked keys (first claim,
// legacy adoption, pre-emptive cancel) — never to reset.
func (m *MemoryTickControl) ensure(ck TickControlKey, state, actor, reason string) (TickControl, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.runs[ck]; ok {
		return cur, nil
	}
	c := TickControl{State: state, Version: 1, Actor: actor, Reason: reason}
	m.runs[ck] = c
	return c, nil
}

// TickCancelRequest carries one tick cancellation. Actor is the
// authenticated principal supplied by the trusted server boundary
// (ADR decision 9 — never caller-controlled request data).
type TickCancelRequest struct {
	Tenant    string
	Namespace string
	Tick      string
	Actor     string
	Reason    string
}

// Validate rejects malformed requests (empty identity/actor/reason).
func (r TickCancelRequest) Validate() error {
	for _, f := range []struct {
		name, value string
	}{
		{"tenant", r.Tenant}, {"namespace", r.Namespace},
		{"tick", r.Tick}, {"actor", r.Actor}, {"reason", r.Reason},
	} {
		if f.value == "" {
			return fmt.Errorf("kernel: tick cancel %s required", f.name)
		}
		if len(f.value) > MaxTickFieldLen {
			return fmt.Errorf("kernel: tick cancel %s malformed", f.name)
		}
	}
	return nil
}

// BatchCancelRequest carries one batch cancellation (same actor rule
// as TickCancelRequest).
type BatchCancelRequest struct {
	Tenant    string
	Namespace string
	Batch     string
	Actor     string
	Reason    string
}

// Validate rejects malformed requests.
func (r BatchCancelRequest) Validate() error {
	for _, f := range []struct {
		name, value string
	}{
		{"tenant", r.Tenant}, {"namespace", r.Namespace},
		{"batch", r.Batch}, {"actor", r.Actor}, {"reason", r.Reason},
	} {
		if f.value == "" {
			return fmt.Errorf("kernel: batch cancel %s required", f.name)
		}
		if len(f.value) > MaxCursorFieldLen {
			return fmt.Errorf("kernel: batch cancel %s malformed", f.name)
		}
	}
	return nil
}

// TickOutcomeKind selects which terminal pair RecordTickOutcome
// records. Timeout is a distinct kind (not a string-sniffed Fail)
// because it audits tick.timeout rather than tick.failed.
type TickOutcomeKind int

const (
	TickOutcomeCompleted TickOutcomeKind = iota + 1
	TickOutcomeFailed
	TickOutcomeTimeout
)

// TickOutcomeRecord carries one tick completion through the bundle:
// lifecycle transition + K6 decision + terminal audit move together
// (a completed lifecycle with an undecided K6 would strand the
// result bytes — the pair is atomic or nothing persists).
type TickOutcomeRecord struct {
	Key     idempotency.Key
	Ctl     TickControlKey
	Tenant  string
	Actor   string
	Outcome TickOutcomeKind
	Result  []byte
	ErrText string
}

// ItemStepRecord carries one batch item completion through the
// bundle: K6 decision + cursor advance (+folded report) move
// together, so cancel can never strand a committed outcome outside
// the report. Failed carries ErrText; Completed carries nothing
// (item results live in the cursor report, which the caller folds
// before calling — the bundle persists the given cursor verbatim).
type ItemStepRecord struct {
	Cursor CursorKey
	Item   idempotency.Key
	Tenant string
	Actor  string
	// Expected cursor version (optimistic concurrency — mismatch
	// means another driver moved first; caller redrives).
	ExpVersion int64
	// New cursor content (offset advanced, outcome folded, status
	// running/aborted/completed — never cancel states; those move
	// only via CancelBatch/SettleBatchCancel).
	New Cursor
	// Failed selects K6 Fail(ErrText) over K6 Complete.
	Failed  bool
	ErrText string
}

// AtomicLifecycle is the lifecycle atomicity seam (ADR-Kernel-0001):
// cancellation, gated claim/adopt, and completion recording with
// lifecycle+K6 moved together. Memory and PG implementations share
// these exact semantics (conformance-proven); hand-built Stores
// without one fail these paths loudly via ErrLifecycleUnavailable.
//
// Every method is atomic with respect to every other method on the
// same tick/batch: one tx on PG (grant → lifecycle → K6 row order),
// one shared bundle mutex on Memory. Single-winner per race;
// losers observe durable state and stand down with zero writes.
type AtomicLifecycle interface {
	// RequestTickCancel authorizes (TxPolicy, in-bundle) and records
	// running→cancel_requested. Terminal ticks replay; never-started
	// ticks are pre-emptively created canceled with zero K6 state.
	// Settle is separate (SettleTickCancel) so crash-between has a
	// defined redrive recovery.
	RequestTickCancel(ctx context.Context, pol authz.TxPolicy, req TickCancelRequest) error
	// SettleTickCancel completes cancel_requested→canceled + K6
	// close for a quiescent-or-absent holder. No policy: settle
	// converges an already-authorized request (ErrCancelNotRequested
	// when no request exists). Idempotent: already-canceled replays
	// success.
	SettleTickCancel(ctx context.Context, req TickCancelRequest) error
	// CancelBatch is the batch analogue: running (or quiescent
	// aborted, closed directly per §10.2) → cancel_requested.
	// Terminal cursors replay; absent cursors are pre-emptively
	// created canceled with zero K6 reads or writes (item keys are
	// unknowable without a cursor — in-flight first items quiesce
	// via lifecycle gates, their K6 rows going inert-by-gate).
	CancelBatch(ctx context.Context, pol authz.TxPolicy, req BatchCancelRequest) error
	// SettleBatchCancel completes a batch request (same janitorial
	// rule as SettleTickCancel). Item K6 rows are deliberately
	// untouched (unaddressable without item IDs — inert-by-gate,
	// pinned by conformance).
	SettleBatchCancel(ctx context.Context, req BatchCancelRequest) error
	// ClaimTickGated claims a tick K6 key gated on its lifecycle:
	// absent control is created running in-bundle; terminal control
	// replays without touching K6. Returns the standard Claim shape.
	ClaimTickGated(ctx context.Context, key idempotency.Key, ctl TickControlKey, ttl time.Duration) (bool, idempotency.Outcome, error)
	// AdoptTickGated adopts an expired tick claim gated on lifecycle
	// (cancel_requested/canceled refuse with zero K6 writes and zero
	// handler invocation).
	AdoptTickGated(ctx context.Context, key idempotency.Key, ctl TickControlKey, ttl time.Duration) (idempotency.Outcome, error)
	// ClaimItemGated claims a batch item K6 key gated on its cursor
	// (running/aborted proceed; cancel_requested/canceled refuse;
	// completed replays via the existing decided path).
	ClaimItemGated(ctx context.Context, ck CursorKey, item idempotency.Key, ttl time.Duration) (bool, idempotency.Outcome, error)
	// AdoptItemGated adopts an expired item claim gated on its
	// cursor (same refusal rule).
	AdoptItemGated(ctx context.Context, ck CursorKey, item idempotency.Key, ttl time.Duration) (idempotency.Outcome, error)
	// RecordTickOutcome records lifecycle-terminal + K6 decision +
	// terminal audit as one bundle (outcome-selected). Refuses (zero
	// writes) unless the lifecycle is running.
	RecordTickOutcome(ctx context.Context, rec TickOutcomeRecord) error
	// RecordItemStep records one batch item's K6 decision + cursor
	// advance as one bundle. Without atomicity, cancel landing
	// between the two would omit a committed outcome from the
	// report (decided-ahead under cancel); the bundle makes
	// decided-ahead unreachable for new writes (legacy tolerance
	// stays via the decided-skip path). Refuses (zero writes) unless
	// the cursor is running (version-matched); terminal cursors map
	// to redrive outcomes, never overwrites.
	RecordItemStep(ctx context.Context, rec ItemStepRecord) error
}

// MemoryLifecycle is the in-memory AtomicLifecycle: one shared mutex
// serializes grant-check, Revoke (via policies built on Mutex()),
// lifecycle transition, and K6 close. Store-internal mutexes nest
// strictly inside it (never reverse) — deadlock-free by
// construction. Production userland Memory policies MUST share this
// mutex (not a private one) or revoke-vs-cancel is not serialized.
type MemoryLifecycle struct {
	mu sync.Mutex
	s  *Stores
}

// NewMemoryLifecycle wires the bundle to its stores.
func NewMemoryLifecycle(s *Stores) *MemoryLifecycle {
	return &MemoryLifecycle{s: s}
}

// Mutex exposes the shared bundle mutex for reference/test policies
// and production userland Memory policies. Locking rule, stated
// plainly: Revoke/Grant (external mutation) MUST take it (that is
// what serializes revocation against in-bundle checks); AllowsTx
// MUST NOT take it (the bundle holds it across the check — taking
// it there self-deadlocks). Never hold a store mutex while taking
// it — bundle-first order only.
func (l *MemoryLifecycle) Mutex() *sync.Mutex { return &l.mu }

// tickCtlStore returns the tick-control store or fails closed when a
// hand-built Stores lacks one (same rule as a missing bundle: never
// silently non-atomic).
func (l *MemoryLifecycle) tickCtlStore() (*MemoryTickControl, error) {
	m, ok := l.s.TickControls.(*MemoryTickControl)
	if !ok || m == nil {
		return nil, fmt.Errorf("kernel: tick-control store unavailable (wire MemoryTickControl)")
	}
	return m, nil
}

// cursorStore returns the cursor store for gated claim/adopt and
// step recording (Load/Save only — delegating wrappers, e.g. fault
// injection, work here: atomicity holds under the bundle mutex
// regardless of wrapper depth). Nil (or typed-nil Memory) stores
// fail closed.
func (l *MemoryLifecycle) cursorStore() (CursorStore, error) {
	if l.s.Cursors == nil {
		return nil, fmt.Errorf("kernel: batch cursor store unavailable (wire MemoryCursor)")
	}
	if m, ok := l.s.Cursors.(*MemoryCursor); ok && m == nil {
		return nil, fmt.Errorf("kernel: batch cursor store unavailable (wire MemoryCursor)")
	}
	return l.s.Cursors, nil
}

// cancelCursorStore returns the concrete Memory cursor store for
// cancel transitions (transitionCancel/ensureCanceled are
// bundle-internal — no public seam, so wrappers cannot delegate
// them). Fault-injection wrappers fail loudly here (cancel is never
// under test on wrapped stores); production Memory deployments wire
// the concrete store.
func (l *MemoryLifecycle) cancelCursorStore() (*MemoryCursor, error) {
	m, ok := l.s.Cursors.(*MemoryCursor)
	if !ok || m == nil {
		return nil, fmt.Errorf("kernel: batch cancel requires a bundle-capable cursor store (no delegating wrappers)")
	}
	return m, nil
}

// emitLocked appends audit evidence; caller MUST hold l.mu (audit
// sink lock nests inside, consistent order).
func (l *MemoryLifecycle) emitLocked(ctx context.Context, tenant, actor, action string, details map[string]string) error {
	return emit(ctx, l.s, tenant, actor, action, "ok", details)
}

// denyLocked audits an authorization denial and joins it with the
// denial error (denyTick shape). Called ONLY for real denials —
// infra failures surface raw, never mislabeled as denials.
func (l *MemoryLifecycle) denyLocked(ctx context.Context, tenant, actor, action string, details map[string]string, denyErr error) error {
	if aerr := emit(ctx, l.s, tenant, actor, action, "denied", details); aerr != nil {
		return errors.Join(denyErr, aerr)
	}
	return denyErr
}

// RequestTickCancel implements AtomicLifecycle.
func (l *MemoryLifecycle) RequestTickCancel(ctx context.Context, pol authz.TxPolicy, req TickCancelRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if pol == nil {
		return fmt.Errorf("kernel: denied (no policy)")
	}
	key := idempotency.Key{Tenant: req.Tenant, Namespace: req.Namespace, Key: req.Tick}
	ck := TickControlKey{Tenant: req.Tenant, Namespace: req.Namespace, Tick: req.Tick}
	l.mu.Lock()
	defer l.mu.Unlock()
	tcs, err := l.tickCtlStore()
	if err != nil {
		return err
	}
	if err := authz.CheckTx(ctx, pol, nil, TickCancelPermission(req.Actor, req.Tenant, req.Namespace, req.Tick)); err != nil {
		// Real denials audit as denials; infra/malformed failures
		// surface raw (never mislabeled — a sick policy store
		// audited "denied" would hide the outage).
		if !errors.Is(err, authz.ErrDenied) {
			return err
		}
		return l.denyLocked(ctx, req.Tenant, req.Actor, "tick.cancel_denied", map[string]string{"tick": req.Tick, "error": err.Error()}, err)
	}
	ctl, err := tcs.Load(ctx, ck)
	if err != nil {
		if !errors.Is(err, ErrNoTickControl) {
			return err
		}
		// No control row: inspect K6 to distinguish never-started
		// from legacy skew. Only ErrNoClaim means absent; any other
		// lookup failure fails closed (never cancel-blind on a
		// sick store).
		out, lerr := l.s.Idempotency.Lookup(ctx, key)
		switch {
		case lerr == nil && (out.Completed || out.Failed):
			return nil // decided legacy: replay terminal, zero writes
		case lerr == nil:
			// Live legacy claim: adopt into tracking, then request.
			adopted, aerr := tcs.ensure(ck, TickControlRunning, "", "")
			if aerr != nil {
				return aerr
			}
			ctl = adopted
		case errors.Is(lerr, idempotency.ErrNoClaim):
			// Never started: pre-emptive cancel, zero K6 state.
			if err := l.emitLocked(ctx, req.Tenant, req.Actor, "tick.canceled", map[string]string{"tick": req.Tick, "reason": req.Reason, "preemptive": "true"}); err != nil {
				return err
			}
			_, err := tcs.ensure(ck, TickControlCanceled, req.Actor, req.Reason)
			return err
		default:
			return lerr
		}
	}
	switch ctl.State {
	case TickControlCanceled, TickControlCompleted, TickControlFailed:
		return nil // idempotent replay, zero writes
	case TickControlCancelRequested:
		return nil // already requested; settle separately
	}
	// Running: audit-first (failed audit leaves zero state), then
	// the version-conditional transition.
	if err := l.emitLocked(ctx, req.Tenant, req.Actor, "tick.cancel_requested", map[string]string{"tick": req.Tick, "reason": req.Reason}); err != nil {
		return err
	}
	_, err = tcs.transition(ck, ctl.Version, TickControlCancelRequested, req.Actor, req.Reason)
	return err
}

// SettleTickCancel implements AtomicLifecycle: converge a recorded
// request. No policy (janitorial convergence of an authorized
// outcome, never initiation).
func (l *MemoryLifecycle) SettleTickCancel(ctx context.Context, req TickCancelRequest) error {
	if req.Tenant == "" || req.Namespace == "" || req.Tick == "" || req.Actor == "" {
		return fmt.Errorf("kernel: tick settle identity/actor required")
	}
	key := idempotency.Key{Tenant: req.Tenant, Namespace: req.Namespace, Key: req.Tick}
	ck := TickControlKey{Tenant: req.Tenant, Namespace: req.Namespace, Tick: req.Tick}
	l.mu.Lock()
	defer l.mu.Unlock()
	tcs, err := l.tickCtlStore()
	if err != nil {
		return err
	}
	ctl, err := tcs.Load(ctx, ck)
	if err != nil {
		if errors.Is(err, ErrNoTickControl) {
			return ErrCancelNotRequested
		}
		return err
	}
	if ctl.State == TickControlCanceled {
		return nil // idempotent convergence
	}
	if ctl.State != TickControlCancelRequested {
		return ErrCancelNotRequested
	}
	// Close undecided K6 first (audit names the closure), then
	// transition. K6 Fail after this Lookup cannot fail: every K6
	// writer for the key joins this same mutex.
	out, lerr := l.s.Idempotency.Lookup(ctx, key)
	closeK6 := lerr == nil && !out.Completed && !out.Failed
	if lerr != nil && !errors.Is(lerr, idempotency.ErrNoClaim) {
		return lerr
	}
	// The canceled outcome cites the RECORDED requester/reason (the
	// authorizing cancel), not the settler: req.Actor goes in the
	// audit actor field (who settled), ctl carries the decision.
	if err := l.emitLocked(ctx, req.Tenant, req.Actor, "tick.canceled", map[string]string{"tick": req.Tick, "reason": ctl.Reason, "requested_by": ctl.Actor}); err != nil {
		return err
	}
	if closeK6 {
		if err := l.s.Idempotency.Fail(ctx, key, (&TickCanceledError{Tick: req.Tick, Actor: ctl.Actor, Reason: ctl.Reason}).Error()); err != nil {
			return err
		}
	}
	_, err = tcs.transition(ck, ctl.Version, TickControlCanceled, ctl.Actor, ctl.Reason)
	return err
}

// CancelBatch implements AtomicLifecycle.
func (l *MemoryLifecycle) CancelBatch(ctx context.Context, pol authz.TxPolicy, req BatchCancelRequest) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if pol == nil {
		return fmt.Errorf("kernel: denied (no policy)")
	}
	ck := CursorKey{Tenant: req.Tenant, Namespace: req.Namespace, Batch: req.Batch}
	l.mu.Lock()
	defer l.mu.Unlock()
	cs, err := l.cancelCursorStore()
	if err != nil {
		return err
	}
	if err := authz.CheckTx(ctx, pol, nil, BatchCancelPermission(req.Actor, req.Tenant, req.Namespace, req.Batch)); err != nil {
		// Real denials audit as denials; infra/malformed failures
		// surface raw (same rule as the tick path).
		if !errors.Is(err, authz.ErrDenied) {
			return err
		}
		return l.denyLocked(ctx, req.Tenant, req.Actor, "batch.cancel_denied", map[string]string{"batch": req.Batch, "error": err.Error()}, err)
	}
	cur, err := cs.Load(ctx, ck)
	if err != nil {
		if !errors.Is(err, ErrNoCursor) {
			return err
		}
		// No cursor row: pre-emptive cancel. Zero K6 reads AND zero
		// K6 writes: item keys are unknowable without a cursor, and
		// any in-flight first item quiesces via lifecycle gates
		// (its save refuses; its K6 row, if any, goes inert —
		// unadoptable and uncompletable under a canceled cursor).
		if err := l.emitLocked(ctx, req.Tenant, req.Actor, "batch.canceled", map[string]string{"batch": req.Batch, "reason": req.Reason, "preemptive": "true"}); err != nil {
			return err
		}
		_, err := cs.ensureCanceled(ck)
		return err
	}
	switch cur.Status {
	case CursorCanceled, CursorCompleted:
		return nil // idempotent replay, zero writes
	case CursorCancelRequested:
		return nil // already requested; settle separately
	case CursorAborted:
		// Quiescent-direct close per §10.2: aborted is written only
		// by exiting paths. A racing live holder (second driver)
		// stands down via lifecycle gates regardless — the gate,
		// not quiescence timing, carries correctness.
		if err := l.emitLocked(ctx, req.Tenant, req.Actor, "batch.canceled", map[string]string{"batch": req.Batch, "reason": req.Reason, "direct": "true"}); err != nil {
			return err
		}
		_, err := cs.transitionCancel(ck, cur.Version, CursorCanceled)
		return err
	default:
		// Running: record the request. Settle is separate.
		if err := l.emitLocked(ctx, req.Tenant, req.Actor, "batch.cancel_requested", map[string]string{"batch": req.Batch, "reason": req.Reason}); err != nil {
			return err
		}
		_, err := cs.transitionCancel(ck, cur.Version, CursorCancelRequested)
		return err
	}
}

// SettleBatchCancel implements AtomicLifecycle: complete a recorded
// request. No policy (janitorial convergence). Item K6 rows are
// deliberately untouched: cursor rows carry no item IDs, so
// in-flight items are unaddressable — instead they go inert by gate
// (adopt/complete/record all refuse under a canceled cursor),
// which the conformance suite pins.
func (l *MemoryLifecycle) SettleBatchCancel(ctx context.Context, req BatchCancelRequest) error {
	if req.Tenant == "" || req.Namespace == "" || req.Batch == "" || req.Actor == "" {
		return fmt.Errorf("kernel: batch settle identity/actor required")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cs, err := l.cancelCursorStore()
	if err != nil {
		return err
	}
	cur, err := cs.Load(ctx, CursorKey{Tenant: req.Tenant, Namespace: req.Namespace, Batch: req.Batch})
	if err != nil {
		if errors.Is(err, ErrNoCursor) {
			return ErrCancelNotRequested
		}
		return err
	}
	if cur.Status == CursorCanceled {
		return nil // idempotent convergence
	}
	if cur.Status != CursorCancelRequested {
		return ErrCancelNotRequested
	}
	ck := CursorKey{Tenant: req.Tenant, Namespace: req.Namespace, Batch: req.Batch}
	if err := l.emitLocked(ctx, req.Tenant, req.Actor, "batch.canceled", map[string]string{"batch": req.Batch, "reason": req.Reason}); err != nil {
		return err
	}
	_, err = cs.transitionCancel(ck, cur.Version, CursorCanceled)
	return err
}

// ClaimTickGated implements AtomicLifecycle: first-claim gated on
// tick lifecycle. Absent control + absent K6 creates running and
// claims; absent + decided K6 replays without creating anything;
// canceled/requested refuses with the recorded provenance and zero
// K6 writes; completed/failed replays via K6 truth (undecided there
// is skew — fail closed, bundles never produce it).
func (l *MemoryLifecycle) ClaimTickGated(ctx context.Context, key idempotency.Key, ctl TickControlKey, ttl time.Duration) (bool, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := key.Validate(); err != nil {
		return false, zero, err
	}
	if err := ctl.Validate(); err != nil {
		return false, zero, err
	}
	if ttl <= 0 {
		return false, zero, fmt.Errorf("kernel: tick claim ttl must be positive")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	tcs, err := l.tickCtlStore()
	if err != nil {
		return false, zero, err
	}
	cur, err := tcs.Load(ctx, ctl)
	if err != nil {
		if !errors.Is(err, ErrNoTickControl) {
			return false, zero, err
		}
		out, lerr := l.s.Idempotency.Lookup(ctx, key)
		switch {
		case lerr == nil && (out.Completed || out.Failed):
			return false, out, nil // decided legacy: replay, zero writes
		case lerr == nil:
			if _, err := tcs.ensure(ctl, TickControlRunning, "", ""); err != nil {
				return false, zero, err
			}
		case errors.Is(lerr, idempotency.ErrNoClaim):
			if _, err := tcs.ensure(ctl, TickControlRunning, "", ""); err != nil {
				return false, zero, err
			}
		default:
			return false, zero, lerr
		}
		return l.s.Idempotency.Claim(ctx, key, ttl)
	}
	switch cur.State {
	case TickControlCancelRequested, TickControlCanceled:
		return false, zero, &TickCanceledError{Tick: ctl.Tick, Actor: cur.Actor, Reason: cur.Reason}
	case TickControlCompleted, TickControlFailed:
		out, lerr := l.s.Idempotency.Lookup(ctx, key)
		if lerr != nil || (!out.Completed && !out.Failed) {
			return false, zero, ErrLifecycleSkew
		}
		return false, out, nil
	default:
		return l.s.Idempotency.Claim(ctx, key, ttl)
	}
}

// AdoptTickGated implements AtomicLifecycle: adopt gated on
// lifecycle. Cancel states refuse before any K6 touch (zero writes,
// zero handler invocation downstream); completed/failed replay via
// K6 truth (Adopt's own already-decided shape); running proceeds to
// Adopt, which keeps its existing expiry/held semantics.
func (l *MemoryLifecycle) AdoptTickGated(ctx context.Context, key idempotency.Key, ctl TickControlKey, ttl time.Duration) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := key.Validate(); err != nil {
		return zero, err
	}
	if err := ctl.Validate(); err != nil {
		return zero, err
	}
	if ttl <= 0 {
		return zero, fmt.Errorf("kernel: tick adopt ttl must be positive")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	tcs, err := l.tickCtlStore()
	if err != nil {
		return zero, err
	}
	cur, err := tcs.Load(ctx, ctl)
	if err != nil {
		if !errors.Is(err, ErrNoTickControl) {
			return zero, err
		}
		out, lerr := l.s.Idempotency.Lookup(ctx, key)
		switch {
		case lerr == nil && (out.Completed || out.Failed):
			return out, idempotency.ErrAlreadyDecided
		case lerr == nil:
			if _, err := tcs.ensure(ctl, TickControlRunning, "", ""); err != nil {
				return zero, err
			}
		case errors.Is(lerr, idempotency.ErrNoClaim):
			return zero, idempotency.ErrNoClaim
		default:
			return zero, lerr
		}
		return l.s.Idempotency.Adopt(ctx, key, ttl)
	}
	switch cur.State {
	case TickControlCancelRequested, TickControlCanceled:
		return zero, &TickCanceledError{Tick: ctl.Tick, Actor: cur.Actor, Reason: cur.Reason}
	case TickControlCompleted, TickControlFailed:
		out, lerr := l.s.Idempotency.Lookup(ctx, key)
		if lerr != nil || (!out.Completed && !out.Failed) {
			return zero, ErrLifecycleSkew
		}
		return out, idempotency.ErrAlreadyDecided
	default:
		return l.s.Idempotency.Adopt(ctx, key, ttl)
	}
}

// ClaimItemGated implements AtomicLifecycle: item claim gated on its
// cursor. Absent cursor proceeds ungated (first-item fast path —
// the cursor is created by first save; a racing pre-emptive cancel
// wins cleanly: our K6 claim goes inert-by-gate and our first save
// refuses terminal). Running/aborted proceed; cancel states refuse
// with zero K6 writes; completed replays via K6 truth.
func (l *MemoryLifecycle) ClaimItemGated(ctx context.Context, ck CursorKey, item idempotency.Key, ttl time.Duration) (bool, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := ck.Validate(); err != nil {
		return false, zero, err
	}
	if err := item.Validate(); err != nil {
		return false, zero, err
	}
	if ttl <= 0 {
		return false, zero, fmt.Errorf("kernel: item claim ttl must be positive")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cs, err := l.cursorStore()
	if err != nil {
		return false, zero, err
	}
	cur, err := cs.Load(ctx, ck)
	if err != nil {
		if !errors.Is(err, ErrNoCursor) {
			return false, zero, err
		}
		return l.s.Idempotency.Claim(ctx, item, ttl)
	}
	switch cur.Status {
	case CursorCancelRequested, CursorCanceled:
		return false, zero, &BatchCanceledError{Batch: ck.Batch}
	case CursorCompleted:
		out, lerr := l.s.Idempotency.Lookup(ctx, item)
		if lerr != nil || (!out.Completed && !out.Failed) {
			return false, zero, ErrLifecycleSkew
		}
		return false, out, nil
	default:
		return l.s.Idempotency.Claim(ctx, item, ttl)
	}
}

// AdoptItemGated implements AtomicLifecycle: item adopt gated on its
// cursor (same refusal rule as ClaimItemGated; Adopt error shapes
// preserved for existing callers).
func (l *MemoryLifecycle) AdoptItemGated(ctx context.Context, ck CursorKey, item idempotency.Key, ttl time.Duration) (idempotency.Outcome, error) {
	var zero idempotency.Outcome
	if err := ck.Validate(); err != nil {
		return zero, err
	}
	if err := item.Validate(); err != nil {
		return zero, err
	}
	if ttl <= 0 {
		return zero, fmt.Errorf("kernel: item adopt ttl must be positive")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cs, err := l.cursorStore()
	if err != nil {
		return zero, err
	}
	cur, err := cs.Load(ctx, ck)
	if err != nil {
		if !errors.Is(err, ErrNoCursor) {
			return zero, err
		}
		return l.s.Idempotency.Adopt(ctx, item, ttl)
	}
	switch cur.Status {
	case CursorCancelRequested, CursorCanceled:
		return zero, &BatchCanceledError{Batch: ck.Batch}
	case CursorCompleted:
		out, lerr := l.s.Idempotency.Lookup(ctx, item)
		if lerr != nil {
			if errors.Is(lerr, idempotency.ErrNoClaim) {
				return zero, ErrLifecycleSkew
			}
			return zero, lerr
		}
		if !out.Completed && !out.Failed {
			return zero, ErrLifecycleSkew
		}
		return out, idempotency.ErrAlreadyDecided
	default:
		return l.s.Idempotency.Adopt(ctx, item, ttl)
	}
}

// RecordTickOutcome implements AtomicLifecycle: lifecycle-terminal +
// K6 decision + terminal audit as one bundle. Refuses (zero writes)
// unless the lifecycle is running: canceled/requested returns the
// recorded cancellation (caller settles), completed/failed returns
// ErrFenced (lost race — same vocabulary K6 races already use).
func (l *MemoryLifecycle) RecordTickOutcome(ctx context.Context, rec TickOutcomeRecord) error {
	if err := rec.Key.Validate(); err != nil {
		return err
	}
	if err := rec.Ctl.Validate(); err != nil {
		return err
	}
	if rec.Tenant == "" || rec.Actor == "" {
		return fmt.Errorf("kernel: tick outcome tenant/actor required")
	}
	switch rec.Outcome {
	case TickOutcomeCompleted, TickOutcomeFailed, TickOutcomeTimeout:
	default:
		return fmt.Errorf("kernel: tick outcome kind invalid")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	tcs, err := l.tickCtlStore()
	if err != nil {
		return err
	}
	ctl, err := tcs.Load(ctx, rec.Ctl)
	if err != nil {
		// No control row at record time means nobody gated this
		// run's claim (all claims go through the bundle): fail
		// closed, never record blind.
		return ErrLifecycleSkew
	}
	switch ctl.State {
	case TickControlCancelRequested, TickControlCanceled:
		return &TickCanceledError{Tick: rec.Ctl.Tick, Actor: ctl.Actor, Reason: ctl.Reason}
	case TickControlCompleted, TickControlFailed:
		return idempotency.ErrFenced
	}
	var action, state string
	switch rec.Outcome {
	case TickOutcomeCompleted:
		action, state = "tick.completed", TickControlCompleted
	case TickOutcomeTimeout:
		action, state = "tick.timeout", TickControlFailed
	default:
		action, state = "tick.failed", TickControlFailed
	}
	details := map[string]string{"tick": rec.Ctl.Tick}
	// Failed/timeout ALWAYS carry the error key (even empty) —
	// the pre-bundle runWinner shape, preserved exactly.
	if rec.Outcome != TickOutcomeCompleted {
		details["error"] = rec.ErrText
	}
	if err := l.emitLocked(ctx, rec.Tenant, rec.Actor, action, details); err != nil {
		return err
	}
	if _, err := tcs.transition(rec.Ctl, ctl.Version, state, rec.Actor, ""); err != nil {
		return err
	}
	if rec.Outcome == TickOutcomeCompleted {
		return l.s.Idempotency.Complete(ctx, rec.Key, rec.Result)
	}
	return l.s.Idempotency.Fail(ctx, rec.Key, rec.ErrText)
}

// RecordItemStep implements AtomicLifecycle: K6 decision + cursor
// advance as one bundle. Refuses (zero writes) unless the cursor is
// running at the expected version: version mismatch → ErrStaleCursor
// (another driver moved; caller redrives), terminal cursor → the
// terminal outcome (caller converges without writing).
func (l *MemoryLifecycle) RecordItemStep(ctx context.Context, rec ItemStepRecord) error {
	if err := rec.Cursor.Validate(); err != nil {
		return err
	}
	if err := rec.Item.Validate(); err != nil {
		return err
	}
	if rec.Tenant == "" || rec.Actor == "" {
		return fmt.Errorf("kernel: item step tenant/actor required")
	}
	if err := rec.New.Validate(); err != nil {
		return err
	}
	if rec.New.Status == CursorCancelRequested || rec.New.Status == CursorCanceled {
		return fmt.Errorf("kernel: item step cannot write cancel states (use the cancel bundle)")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cs, err := l.cursorStore()
	if err != nil {
		return err
	}
	cur, err := cs.Load(ctx, rec.Cursor)
	if err != nil {
		if !errors.Is(err, ErrNoCursor) {
			return err
		}
		// Absent cursor: only the first save (version 0) may
		// create it; anything else is skew (completed batch with
		// no cursor row is unproducible through bundles).
		if rec.ExpVersion != 0 {
			return ErrLifecycleSkew
		}
		if rec.Failed {
			if err := l.s.Idempotency.Fail(ctx, rec.Item, rec.ErrText); err != nil {
				return err
			}
		} else {
			if err := l.s.Idempotency.Complete(ctx, rec.Item, []byte("{}")); err != nil {
				return err
			}
		}
		sv := rec.New
		sv.Version = 0
		return cs.Save(ctx, rec.Cursor, sv)
	}
	switch cur.Status {
	case CursorCancelRequested, CursorCanceled:
		// Canceled underneath us: refuse everything (a K6 outcome
		// that already landed persists via decided-ahead tolerance
		// — never rewritten here).
		return &BatchCanceledError{Batch: rec.Cursor.Batch}
	case CursorCompleted:
		// Another driver finished: redrive observes terminal.
		return ErrTerminalCursor
	}
	if cur.Version != rec.ExpVersion {
		return ErrStaleCursor
	}
	// K6 decision first, then cursor advance, all under the bundle
	// mutex: no interleaving can strand a half-step (and PG mirrors
	// this order inside one tx).
	if rec.Failed {
		if err := l.s.Idempotency.Fail(ctx, rec.Item, rec.ErrText); err != nil {
			return err
		}
	} else {
		if err := l.s.Idempotency.Complete(ctx, rec.Item, []byte("{}")); err != nil {
			return err
		}
	}
	// Delegate to Save (not a direct map write): its version match
	// and no-cancel-writes rule are exactly what this step needs,
	// re-checked under the nested cursor lock.
	sv := rec.New
	sv.Version = cur.Version
	return cs.Save(ctx, rec.Cursor, sv)
}

// lifecycleOf returns the lifecycle bundle or fails closed on
// hand-built Stores (never silently non-atomic, never cancel-blind).
func lifecycleOf(s *Stores) (AtomicLifecycle, error) {
	if s == nil || s.Lifecycle == nil {
		return nil, ErrLifecycleUnavailable
	}
	return s.Lifecycle, nil
}

// gatedTickControlOf returns the tick-control store for lifecycle
// reads (recovery, renewal observation). Writes go through the
// bundle only.
func gatedTickControlOf(s *Stores) (TickControlStore, error) {
	if s == nil || s.TickControls == nil {
		return nil, ErrLifecycleUnavailable
	}
	return s.TickControls, nil
}

// txPolicyOf returns the transactional policy or fails closed when
// Stores.Authz cannot do in-tx authorization (plain Policy,
// including StaticPolicy, is refused — never downgraded).
func txPolicyOf(s *Stores) (authz.TxPolicy, error) {
	if s == nil || s.Authz == nil {
		return nil, fmt.Errorf("kernel: denied (no policy)")
	}
	pol, ok := s.Authz.(authz.TxPolicy)
	if !ok {
		return nil, fmt.Errorf("kernel: denied (cancel requires a transactional policy)")
	}
	return pol, nil
}

// RequestTickCancel authorizes and records tick cancellation; see
// AtomicLifecycle.RequestTickCancel for semantics (denials are
// audited inside the bundle as tick.cancel_denied).
func RequestTickCancel(ctx context.Context, s *Stores, tenant, namespace, tickID, actor, reason string) error {
	lc, err := lifecycleOf(s)
	if err != nil {
		return err
	}
	pol, err := txPolicyOf(s)
	if err != nil {
		return err
	}
	req := TickCancelRequest{Tenant: tenant, Namespace: namespace, Tick: tickID, Actor: actor, Reason: reason}
	return lc.RequestTickCancel(ctx, pol, req)
}

// SettleTickCancel converges a recorded tick cancel request.
// No policy (janitorial convergence — see AtomicLifecycle).
func SettleTickCancel(ctx context.Context, s *Stores, tenant, namespace, tickID, actor, reason string) error {
	lc, err := lifecycleOf(s)
	if err != nil {
		return err
	}
	return lc.SettleTickCancel(ctx, TickCancelRequest{Tenant: tenant, Namespace: namespace, Tick: tickID, Actor: actor, Reason: reason})
}

// CancelBatch authorizes and records batch cancellation; see
// AtomicLifecycle.CancelBatch for semantics (denials are audited
// inside the bundle as batch.cancel_denied).
func CancelBatch(ctx context.Context, s *Stores, tenant, namespace, batchKey, actor, reason string) error {
	lc, err := lifecycleOf(s)
	if err != nil {
		return err
	}
	pol, err := txPolicyOf(s)
	if err != nil {
		return err
	}
	req := BatchCancelRequest{Tenant: tenant, Namespace: namespace, Batch: batchKey, Actor: actor, Reason: reason}
	return lc.CancelBatch(ctx, pol, req)
}

// SettleBatchCancel converges a recorded batch cancel request.
// No policy (janitorial convergence — see AtomicLifecycle).
func SettleBatchCancel(ctx context.Context, s *Stores, tenant, namespace, batchKey, actor, reason string) error {
	lc, err := lifecycleOf(s)
	if err != nil {
		return err
	}
	return lc.SettleBatchCancel(ctx, BatchCancelRequest{Tenant: tenant, Namespace: namespace, Batch: batchKey, Actor: actor, Reason: reason})
}
