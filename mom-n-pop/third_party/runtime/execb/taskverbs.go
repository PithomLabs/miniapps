package execb

// Task Load/Tx executors (ADR-0018 SG-1, plan AP1-B-01): recorded
// reads + atomic business transactions with step markers, K6
// fencing, lease renewal, and Start binding for Task transactions.
// Handler functions arrive as `any` and are validated + invoked
// reflectively (Temporal precedent: typed handlers, untyped
// engine) — malformed shapes fail LOUDLY with the exact required
// form (fail-closed, never a silent mis-call).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/ids"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/pgxadapt"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// markerSchema is the result-encoding identity for B step markers
// (JSON bytes; versioned for future schema evolution).
const markerSchema = "json/v1"

// loadReader implements sdk.LoadReader (unsealed by design — see
// sdk/refs.go): tx-scoped reads, recorded time, deterministic IDs,
// side-effect-free capability reads (folded into the Load record).
type loadReader struct {
	db     sdk.ReadOnlyDB
	now    time.Time
	idBase []byte // H-domain prefix material (tenant/op/key/site)
	seq    uint64
	host   *Host
}

var _ sdk.LoadReader = (*loadReader)(nil)

func (r *loadReader) DB() sdk.ReadOnlyDB { return r.db }
func (r *loadReader) Now() time.Time     { return r.now }

// NewID derives deterministically from (load identity, sequence):
// crash-retry re-derives IDENTICAL IDs (replay identity, v3 §5.3),
// distinct sites/sequences never collide (framing), distinct
// executions differ (key material). NOT random — randomness would
// diverge across crash retries.
func (r *loadReader) NewID() string {
	r.seq++
	return ids.H("miniapp.loadid.v1", append(append([]byte{}, r.idBase...), ids.Int(int64(r.seq))...))
}

// Read invokes a bound READ-ONLY capability (anything else refused:
// Read is side-effect-free by contract; mutating caps go through
// Effect with full journaling).
func (r *loadReader) Read(cap sdk.CapabilityRef, req any) (any, error) {
	bc, ok := r.host.readCaps[cap.ID]
	if !ok {
		return nil, fmt.Errorf("execb: read capability %q not bound (fail-closed)", cap.ID)
	}
	conn := r.host.conns[cap.ID]
	if conn == nil {
		return nil, fmt.Errorf("execb: read capability %q has no transport", cap.ID)
	}
	return bc.read(r.ctx(), conn, req)
}

// ctx returns a background context for reads (Load carries no
// invocation ctx into readFn today — the tx bounds the work;
// cancellation threading is an AP1-X follow-up).
func (r *loadReader) ctx() context.Context { return context.Background() }

// readCapability is a bound read-only adapter (type-erased).
type readCapability struct {
	decl sdk.CapabilityDeclaration
	read func(ctx context.Context, conn *fx.Conn, req any) (any, error)
}

// BindReadCapability registers a read-only adapter (ReadOnly decl
// enforced — mutating adapters rejected at bind time, not call).
func BindReadCapability[Req, Resp any](h *Host, cap sdk.ReadCapability[Req, Resp], decl sdk.CapabilityDeclaration, conn *fx.Conn) error {
	if h == nil || cap == nil || conn == nil {
		return fmt.Errorf("execb: host, capability, and connection required")
	}
	if err := ValidateDeclaration(decl); err != nil {
		return err
	}
	if decl.Kind != sdk.CapabilityReadOnly {
		return fmt.Errorf("execb: %q is not read-only (fail-closed)", decl.Name)
	}
	id := cap.Ref().ID
	if id == "" {
		return fmt.Errorf("execb: read capability needs an ID")
	}
	if h.readCaps == nil {
		h.readCaps = map[string]readCapability{}
	}
	h.readCaps[id] = readCapability{
		decl: decl,
		read: func(ctx context.Context, c *fx.Conn, req any) (any, error) {
			typed, ok := req.(Req)
			if !ok {
				return nil, fmt.Errorf("execb: request type mismatch for %q", id)
			}
			return cap.Read(ctx, c, typed)
		},
	}
	h.conns[id] = conn
	return nil
}

// validateLoadFn asserts fn == func(sdk.LoadReader) (T, error).
func validateLoadFn(fn any) (reflect.Value, error) {
	fv, ok := validateHandler(fn, "Load", "sdk.LoadReader")
	if !ok {
		return reflect.Value{}, fmt.Errorf("execb: Load fn must be func(sdk.LoadReader) (T, error)")
	}
	if fv.Type().In(0).Kind() != reflect.Interface {
		return reflect.Value{}, fmt.Errorf("execb: Load fn param must be sdk.LoadReader")
	}
	// The param must ACCEPT our *loadReader (structural check —
	// a func taking a DIFFERENT reader type fails loudly here,
	// not with a reflect panic at call time).
	if !reflect.TypeOf(&loadReader{}).Implements(fv.Type().In(0)) {
		return reflect.Value{}, fmt.Errorf("execb: Load fn param must accept sdk.LoadReader")
	}
	return fv, nil
}

// validateTxFn asserts fn == func(sdk.Writer) (T, error).
func validateTxFn(fn any) (reflect.Value, error) {
	fv, ok := validateHandler(fn, "Tx", "sdk.Writer")
	if !ok {
		return reflect.Value{}, fmt.Errorf("execb: Tx fn must be func(sdk.Writer) (T, error)")
	}
	if fv.Type().In(0).Kind() != reflect.Interface {
		return reflect.Value{}, fmt.Errorf("execb: Tx fn param must be sdk.Writer")
	}
	// Writer is sealed (sdk-internal impl); the only satisfiable
	// interface here is sdk.Writer itself (or empty interface —
	// rejected: must name the contract explicitly).
	if fv.Type().In(0) != reflect.TypeOf((*sdk.Writer)(nil)).Elem() {
		return reflect.Value{}, fmt.Errorf("execb: Tx fn param must be sdk.Writer")
	}
	return fv, nil
}

func validateHandler(fn any, verb, want string) (reflect.Value, bool) {
	_ = want
	if fn == nil {
		return reflect.Value{}, false
	}
	fv := reflect.ValueOf(fn)
	if fv.Kind() != reflect.Func || fv.Type().NumIn() != 1 || fv.Type().NumOut() != 2 {
		return reflect.Value{}, false
	}
	errIface := reflect.TypeOf((*error)(nil)).Elem()
	if !fv.Type().Out(1).Implements(errIface) {
		return reflect.Value{}, false
	}
	return fv, true
}

// callValidated invokes a validated handler func (recovers adapter
// panics to errors — a panicking step fails the delivery, never
// the worker).
func callValidated(fv reflect.Value, arg any, what string) (any, error) {
	var out any
	var callErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				callErr = fmt.Errorf("execb: %s panicked: %v", what, r)
			}
		}()
		results := fv.Call([]reflect.Value{reflect.ValueOf(arg)})
		if e, _ := results[1].Interface().(error); e != nil {
			callErr = e
			return
		}
		out = results[0].Interface()
	}()
	return out, callErr
}

// loadVerb executes one Load site: claim → recorded? return :
// read+insert in ONE tx → commit → Complete.
func (h *Host) loadVerb(ctx context.Context, tenant, op, jobKey, site string, recordID *string, fn any) ([]byte, error) {
	fv, err := validateLoadFn(fn)
	if err != nil {
		return nil, err
	}
	key, stepID := StepKey(tenant, op, jobKey, site, recordID)
	claim, err := ClaimStep(ctx, h.k6, h.pool, key, stepID, fx.DefaultLeaseTTL)
	if err != nil {
		return nil, err
	}
	switch claim.Outcome {
	case StepRecorded:
		// F-04: replay compares recorded-vs-current result
		// shape (same deploy-skew semantics as inputs).
		if herr := h.checkMarkerReplay(ctx, stepID, fv); herr != nil {
			return nil, herr
		}
		return claim.Recorded, nil
	case StepHeld:
		return nil, &fx.HeldError{Reason: "step fence held; redrive", Evidence: stepID}
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop, lost := renewWhile(workCtx, h.k6, key, claim.Generation, fx.DefaultLeaseTTL, workCtx, cancel)
	defer func() { stop(); <-lost }()
	tx, err := h.pool.Begin(workCtx)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(workCtx)
		}
	}()
	if err := setupTaskTx(workCtx, tx, h.pol, tenant); err != nil {
		return nil, err
	}
	var now time.Time
	if err := tx.QueryRow(workCtx, `SELECT now()`).Scan(&now); err != nil {
		return nil, err
	}
	reader := &loadReader{db: pgxadapt.New(tx), now: now.UTC(),
		idBase: idBase(tenant, op, jobKey, site), host: h}
	out, err := callValidated(fv, reader, "Load")
	if err != nil {
		return nil, err // definite business error; nothing recorded
	}
	raw, err := marshalBounded(out, h.pol.MaxResultBytes)
	if err != nil {
		return nil, err
	}
	// M-02: converge on a concurrent winner (first-wins) instead
	// of erroring on 23505; the converged bytes still pass the
	// replay schema check (winner may be an older deploy).
	if rec, mine, rerr := recordMarker(workCtx, h.pool, tx, stepID, tenant, op, raw,
		markerSchema, resultShapeOf(out)); rerr != nil {
		return nil, rerr
	} else if !mine {
		if herr := h.checkMarkerReplay(workCtx, stepID, fv); herr != nil {
			return nil, herr
		}
		return rec, nil
	}
	if err := tx.Commit(workCtx); err != nil {
		return nil, err
	}
	committed = true
	// M-02: Complete is best-effort (marker-first converges
	// redelivery with or without it — unified with wait.go).
	_ = CompleteStep(ctx, h.k6, key)
	return raw, nil
}

// txVerb executes one Tx site: claim → recorded? return : business
// fn + marker insert in ONE tx (atomic by construction) → commit →
// Complete. The Writer binds Start iff a commander is configured.
func (h *Host) txVerb(ctx context.Context, tenant, principal, op, jobKey, site string, recordID *string, fn any, approval ...string) ([]byte, error) {
	fv, err := validateTxFn(fn)
	if err != nil {
		return nil, err
	}
	key, stepID := StepKey(tenant, op, jobKey, site, recordID)
	claim, err := ClaimStep(ctx, h.k6, h.pool, key, stepID, fx.DefaultLeaseTTL)
	if err != nil {
		return nil, err
	}
	switch claim.Outcome {
	case StepRecorded:
		// F-04: replay compares recorded-vs-current result
		// shape (same deploy-skew semantics as inputs).
		if herr := h.checkMarkerReplay(ctx, stepID, fv); herr != nil {
			return nil, herr
		}
		return claim.Recorded, nil
	case StepHeld:
		return nil, &fx.HeldError{Reason: "step fence held; redrive", Evidence: stepID}
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop, lost := renewWhile(workCtx, h.k6, key, claim.Generation, fx.DefaultLeaseTTL, workCtx, cancel)
	defer func() { stop(); <-lost }()
	tx, err := h.pool.Begin(workCtx)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(workCtx)
		}
	}()
	if err := setupTaskTx(workCtx, tx, h.pol, tenant); err != nil {
		return nil, err
	}
	var now time.Time
	if err := tx.QueryRow(workCtx, `SELECT now()`).Scan(&now); err != nil {
		return nil, err
	}
	// F-03 apply-time rule (v3 §10.4): a marked applying Tx
	// revalidates the accepted approval in THIS transaction
	// BEFORE fn runs (lock + re-read + compare vs accepted).
	// Drift voids (terminal — nothing recorded, tx rolls
	// back); the fn's own mutation then commits atomically
	// with the check. Replay short-circuits above (recorded =
	// checked at record time — never re-voided on replay).
	if len(approval) > 0 && approval[0] != "" {
		if verr := h.checkApprovalApply(workCtx, tx, tenant, op, jobKey, approval[0], now); verr != nil {
			return nil, verr
		}
	}
	w := sdk.NewWriter(workCtx, pgxadapt.New(tx), now)
	if h.commander != nil {
		sdk.BindExecution(w, h.commander.StartHook(tenant, principal, op, jobKey))
	}
	if h.river != nil {
		sdk.BindDelivery(w, h.DeliverHookFor(tx, h.river, tenant, principal))
	}
	out, err := callValidated(fv, w, "Tx")
	if err != nil {
		return nil, err // definite business error; nothing recorded
	}
	raw, err := marshalBounded(out, h.pol.MaxResultBytes)
	if err != nil {
		return nil, err
	}
	// M-02: converge on a concurrent winner (first-wins) instead
	// of erroring on 23505; the converged bytes still pass the
	// replay schema check (winner may be an older deploy).
	if rec, mine, rerr := recordMarker(workCtx, h.pool, tx, stepID, tenant, op, raw,
		markerSchema, resultShapeOf(out)); rerr != nil {
		return nil, rerr
	} else if !mine {
		if herr := h.checkMarkerReplay(workCtx, stepID, fv); herr != nil {
			return nil, herr
		}
		return rec, nil
	}
	if err := tx.Commit(workCtx); err != nil {
		return nil, err
	}
	committed = true
	// M-02: Complete is best-effort (marker-first converges
	// redelivery with or without it — unified with wait.go).
	_ = CompleteStep(ctx, h.k6, key)
	return raw, nil
}

// checkMarkerReplay enforces the F-04 result rule on replay:
// the recorded result shape must consumer-match the current
// fn OUT type, else hold (deploy skew — align or migrate).
// NULL/unrecorded shapes grandfather (pre-enforcement rows).
func (h *Host) checkMarkerReplay(ctx context.Context, stepID string, fv reflect.Value) error {
	shape, err := readMarkerShape(ctx, h.pool, stepID)
	if err != nil {
		return err
	}
	if shape == nil || *shape == "" {
		return nil
	}
	cur, err := wireschema.Of(fv.Type().Out(0))
	if err != nil {
		return err
	}
	if hold, why := resultShapeHold(shape, cur); hold {
		return &fx.HeldError{Reason: why, Evidence: stepID}
	}
	return nil
}

// checkApprovalApply enforces the v3 §10.4 apply-time rule in
// the applying transaction (F-03): lock the accepted subject
// row, re-run BindTo, compare vs the pinned acceptance. Drift
// (or a vanished subject, or no acceptance at all) voids the
// approval — terminal, nothing applied. The lock is held
// through commit, so the fn's own mutation commits atomically
// with the check (accept→apply linearizes; no window).
func (h *Host) checkApprovalApply(ctx context.Context, tx pgx.Tx, tenant, op, jobKey, signal string, now time.Time) error {
	var subjectID, digest, coordTable, coordKey string
	var revision uint64
	err := tx.QueryRow(ctx, `SELECT subject_id, subject_revision, digest, subject_table, subject_key
FROM miniapp_approval_accepts
WHERE tenant_id = $1 AND flow_key = $2 AND signal = $3`,
		tenant, jobKey, signal).Scan(&subjectID, &revision, &digest, &coordTable, &coordKey)
	if err != nil {
		if isNoRows(err) {
			return &ApprovalVoidError{Reason: fmt.Sprintf(
				"no accepted approval for signal %q (applying Tx without acceptance)", signal)}
		}
		return err
	}
	sig, ok := h.lookupSignal(op, signal)
	if !ok {
		return &ApprovalVoidError{Reason: fmt.Sprintf("signal %q not bound (cannot revalidate)", signal)}
	}
	km, derr := decodeSubjectKey(coordKey)
	if derr != nil {
		return &ApprovalVoidError{Reason: "accepted coordinates undecodable: " + derr.Error()}
	}
	if err := lockSubjectRow(ctx, tx, sdk.ApprovalSubjectRef{Table: coordTable, Key: km}); err != nil {
		if errors.Is(err, ErrSubjectRowMissing) {
			return &ApprovalVoidError{Reason: "approval subject no longer exists"}
		}
		return err
	}
	var input json.RawMessage
	if err := tx.QueryRow(ctx, `SELECT input FROM durable_workflows
WHERE tenant_id = $1 AND id = $2`, tenant, jobKey).Scan(&input); err != nil {
		return fmt.Errorf("execb: approval input unreadable: %w", err)
	}
	got, err := sig.bind(ctx, txQuerier{tx: tx}, now, input)
	if err != nil {
		return &ApprovalVoidError{Reason: "subject revalidation failed: " + err.Error()}
	}
	if got.id != subjectID || got.rev != revision || approvalDigest(got.id, got.rev, got.view) != digest {
		return &ApprovalVoidError{Reason: fmt.Sprintf(
			"subject changed after acceptance (accepted rev %d, now rev %d) — obtain a new approval",
			revision, got.rev)}
	}
	return nil
}

// idBase frames the NewID derivation material (tenant/op/key/site;
// the per-reader sequence appends per call — ids.H framing keeps
// every (site, seq) distinct and every re-execution identical).
func idBase(tenant, op, key, site string) []byte {
	h := ids.H("miniapp.loadid.base.v1", ids.Str(tenant), ids.Str(op), ids.Str(key), ids.Str(site))
	return []byte(h)
}

// marshalBounded serializes a step result (fail-closed on
// unserializable or oversize — never a silent truncate).
func marshalBounded(v any, max int64) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("execb: step result not serializable: %w", err)
	}
	if int64(len(raw)) > max {
		return nil, fmt.Errorf("execb: step result %d bytes exceeds bound %d", len(raw), max)
	}
	return raw, nil
}

// setupTaskTx applies engine setup inside a Task-verb tx:
// statement/lock timeouts + tenant context (O3 order). Bounds
// reuse the Class A profile values (same OLTP shape; B-specific
// tuning deferred with rationale — the values, never the
// mechanism, would change).
func setupTaskTx(ctx context.Context, tx pgx.Tx, pol policy.Profile, tenant string) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`,
		fmt.Sprintf("%dms", pol.ClassAStatementMax.Milliseconds())); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`,
		fmt.Sprintf("%dms", pol.ClassALockMax.Milliseconds())); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
		return err
	}
	return nil
}
