package sdk

import (
	"context"
	"encoding/json"
	"fmt"
)

// Task + Item execution contexts + verb dispatch (AP1-B1 Effect,
// AP1-B Load/Tx, AP1-C Item). Same sealed-constructor bridge as
// Writer/Start: the runtime builds Task/Item values carrying its
// hooks; unbound contexts panic loudly on use (never a silent
// no-op). Run dispatch arrives with AP1-D.

// TaskHooks carries the runtime's Task-verb implementations. Nil
// hooks panic on use (unbound Task). Load/Tx hooks return result
// BYTES (recorded-or-fresh JSON); the typed wrappers decode.
type TaskHooks struct {
	Effect func(site string, cap CapabilityRef, in any) (any, error)
	Load   func(site string, fn any) ([]byte, error)
	Tx     func(site string, fn any) ([]byte, error)
	// TxApproval runs fn in one atomic business transaction that
	// applies approval signal's accepted decision (v3 §10.4:
	// the engine revalidates the subject revision in-tx before
	// fn runs; drift voids the approval). Flow-scoped: bound
	// only in flow Run contexts (jobs/items leave it nil and
	// TxApproval panics there — fail loud at authoring).
	TxApproval func(site, signal string, fn any) ([]byte, error)
}

// taskCtx is the engine Task context.
type taskCtx struct {
	tenant    string
	principal string
	ctx       context.Context
	hooks     TaskHooks
}

func (t *taskCtx) privateTask() {}

// Context returns the invocation context.
func (t *taskCtx) Context() context.Context {
	if t.ctx == nil {
		return context.Background()
	}
	return t.ctx
}

// NewTask builds a Task context. The executor calls this per Job
// execution; Miniapp unit tests may call it with stub hooks.
func NewTask(tenant, principal string, hooks TaskHooks) Task {
	return NewTaskCtx(context.Background(), tenant, principal, hooks)
}

// NewTaskCtx builds a Task context with an invocation context.
func NewTaskCtx(ctx context.Context, tenant, principal string, hooks TaskHooks) Task {
	if tenant == "" || principal == "" {
		panic("sdk: NewTask requires tenant and principal")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &taskCtx{tenant: tenant, principal: principal, ctx: ctx, hooks: hooks}
}

// TenantOf returns the Task's trusted tenant (runtime-set; empty
// for foreign Tasks, which fail closed at dispatch anyway).
func TenantOf(t Task) string {
	if tc, ok := t.(*taskCtx); ok {
		return tc.tenant
	}
	return ""
}

// itemCtx is the engine Batch-item context (AP1-C). Item handlers
// receive the record as a parameter; the context carries tenant/
// principal/hooks exactly like Task (same verbs, item-scoped
// closures: StepID/EffectID include the Record.ID).
type itemCtx struct {
	tenant    string
	principal string
	recordID  string
	ctx       context.Context
	hooks     TaskHooks
}

func (c *itemCtx) privateItem() {}

// Context returns the invocation context.
func (c *itemCtx) Context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

// NewItem builds an Item context. The Batch driver calls this per
// item execution; Miniapp unit tests may call it with stub hooks.
func NewItem(tenant, principal, recordID string, hooks TaskHooks) Item {
	return NewItemCtx(context.Background(), tenant, principal, recordID, hooks)
}

// NewItemCtx builds an Item context with an invocation context.
func NewItemCtx(ctx context.Context, tenant, principal, recordID string, hooks TaskHooks) Item {
	if tenant == "" || principal == "" || recordID == "" {
		panic("sdk: NewItem requires tenant, principal, and record ID")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &itemCtx{tenant: tenant, principal: principal, recordID: recordID, ctx: ctx, hooks: hooks}
}

// RecordOf returns the Item's Record.ID (runtime-set; empty for
// foreign Items, which fail closed at dispatch anyway).
func RecordOf(c Item) string {
	if ic, ok := c.(*itemCtx); ok {
		return ic.recordID
	}
	return ""
}

// hookCarrier abstracts Task/Item verb dispatch: the SAME verbs
// (Load/Tx/Effect) run under both contexts; only the hook
// closures differ (Job- vs item-scoped identity).
type hookCarrier interface{ carrierHooks() TaskHooks }

func (t *taskCtx) carrierHooks() TaskHooks { return t.hooks }
func (c *itemCtx) carrierHooks() TaskHooks { return c.hooks }

func hooksOf(ctx any, verb string) TaskHooks {
	hc, ok := ctx.(hookCarrier)
	if !ok {
		panic("sdk: " + verb + " requires an executor-bound Task or Item (unhosted work refused)")
	}
	return hc.carrierHooks()
}

// BusinessError marks a definite business/validation failure from
// a Task handler (v3 §19 taxonomy, made mechanical): the worker
// maps it to terminal (no retry — retrying a deterministic bug
// burns attempts). UNWRAPPED handler errors map to transient
// River redelivery (the safe default: never loses work on infra
// blips; worst case burns bounded attempts on bugs, visibly).
// Handlers MUST wrap deterministic failures; admission lint for
// unwrapped handler errors is an AP1-X follow-up.
type BusinessError struct {
	Err error
}

func (e *BusinessError) Error() string { return "task business error: " + e.Err.Error() }
func (e *BusinessError) Unwrap() error { return e.Err }

// PrincipalOf returns the Task's executing principal.
func PrincipalOf(t Task) string {
	if tc, ok := t.(*taskCtx); ok {
		return tc.principal
	}
	return ""
}

// Effect invokes one journaled provider effect from a Task. Only
// *taskCtx dispatches (Item/Run dispatch lands with AP1-C/D;
// anything else panics — an unhosted Effect would disconnect the
// business decision from its journal record).
func Effect(ctx any, site string, cap CapabilityRef, in any) (any, error) {
	h := hooksOf(ctx, "Effect")
	if h.Effect == nil {
		panic("sdk: Effect requires an executor-bound Task or Item (unhosted effect refused)")
	}
	if site == "" {
		panic("sdk: Effect requires a site")
	}
	return h.Effect(site, cap, in)
}

// Load performs a recorded read at a stable site (dynamic form;
// see LoadAs for the typed form). fn must be
// func(LoadReader) (T, error) — validated reflectively by the
// runtime hook (fail-closed with the exact required shape).
func Load(ctx any, site string, fn any) (any, error) {
	h := hooksOf(ctx, "Load")
	if h.Load == nil {
		panic("sdk: Load requires an executor-bound Task or Item")
	}
	if site == "" {
		panic("sdk: Load requires a site")
	}
	return h.Load(site, fn)
}

// LoadAs is the typed Load form: fn returns T, recorded bytes
// decode into T (single unmarshal — no precision loss).
func LoadAs[T any](ctx any, site string, fn func(LoadReader) (T, error)) (T, error) {
	var zero T
	raw, err := Load(ctx, site, fn)
	if err != nil {
		return zero, err
	}
	rawBytes, ok := raw.([]byte)
	if !ok {
		return zero, fmt.Errorf("sdk: Load hook must return []byte")
	}
	if uerr := json.Unmarshal(rawBytes, &zero); uerr != nil {
		return zero, uerr
	}
	return zero, nil
}

// Tx runs fn in one atomic business transaction with a recorded
// result (dynamic form; see TxAs). fn must be
// func(Writer) (T, error) — validated reflectively (fail-closed).
func Tx(ctx any, site string, fn any) (any, error) {
	h := hooksOf(ctx, "Tx")
	if h.Tx == nil {
		panic("sdk: Tx requires an executor-bound Task or Item")
	}
	if site == "" {
		panic("sdk: Tx requires a site")
	}
	return h.Tx(site, fn)
}

// TxApproval runs fn in one atomic business transaction that
// applies one approval's accepted decision (v3 §10.4
// apply-time rule). The engine revalidates the subject
// (lock + re-read + compare vs accepted) in the SAME
// transaction before fn runs; drift voids the approval
// (terminal, with evidence — the flow must obtain a new
// approval). The site must carry the translator-emitted
// approval mark for signal (mirror-checked); the flow must
// mark at least one applying Tx per consumed approval
// (admission refuses unmarked approval flows).
func TxApproval(ctx any, site, signal string, fn any) (any, error) {
	h := hooksOf(ctx, "TxApproval")
	if h.TxApproval == nil {
		panic("sdk: TxApproval requires a flow Run context (approvals apply in flows only)")
	}
	if site == "" {
		panic("sdk: TxApproval requires a site")
	}
	if signal == "" {
		panic("sdk: TxApproval requires the approval signal name")
	}
	return h.TxApproval(site, signal, fn)
}

// TxApprovalAs is the typed TxApproval form.
func TxApprovalAs[T any](ctx any, site, signal string, fn func(Writer) (T, error)) (T, error) {
	var zero T
	raw, err := TxApproval(ctx, site, signal, fn)
	if err != nil {
		return zero, err
	}
	rawBytes, ok := raw.([]byte)
	if !ok {
		return zero, fmt.Errorf("sdk: TxApproval hook must return []byte")
	}
	if uerr := json.Unmarshal(rawBytes, &zero); uerr != nil {
		return zero, uerr
	}
	return zero, nil
}

// TxAs is the typed Tx form.
func TxAs[T any](ctx any, site string, fn func(Writer) (T, error)) (T, error) {
	var zero T
	raw, err := Tx(ctx, site, fn)
	if err != nil {
		return zero, err
	}
	rawBytes, ok := raw.([]byte)
	if !ok {
		return zero, fmt.Errorf("sdk: Tx hook must return []byte")
	}
	if uerr := json.Unmarshal(rawBytes, &zero); uerr != nil {
		return zero, uerr
	}
	return zero, nil
}
