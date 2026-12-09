package sdk

// Flow execution context + Wait/Sleep dispatch (AP1-D-01,
// ADR-0019 (a′)). Run carries the Task verbs (Load/Tx/Effect
// via hookCarrier — same dispatch as Task/Item) PLUS the
// Flow-only verbs (Wait/Sleep — refused for Task/Item: v3 §2.4
// "Only Flow may use Wait and Sleep").
//
// Control protocol (replay cursors, wired runtime-side): verbs
// return recorded values with nil error (replay, handler
// continues), or one of two CONTROL signals (never failures —
// handlers propagate them via the mandatory error return; the
// step wrapper converts them):
//
//   - *Park: the wait/sleep is unsatisfied — end the step
//     parking (the turn loop ParkWaits).
//   - *StepDone: a fresh verb execution completed — end the
//     step successfully with Result (the handler NEVER runs
//     past the current step's verb; pure code after it runs
//     in later invocations with recorded values).
//
// Divergence (encountered order ≠ definition order) is a
// *DivergenceError: fail closed BEFORE any new mutation.
// Real errors fail the turn (bounded redrive). Fabricating
// values for unexecuted verbs is impossible by construction:
// every step invocation ends AT its verb.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// RunHooks carries the runtime's Flow-verb implementations.
// TaskHooks (Effect/Load/Tx) is embedded: the same verbs run
// under Run with flow-scoped closures (StepID/EffectID over
// tenant/op/key/site, record nil — same identity shape as B).
// Wait/Sleep hooks return recorded payloads or control
// signals; NIL hooks panic on use (unbound Run).
type RunHooks struct {
	TaskHooks
	// Wait returns the recorded signal payload for a satisfied
	// wait, or *Park when the wait must park. signal is the
	// declared signal name (from Signal[T].Name).
	Wait func(site, signal string) ([]byte, error)
	// Sleep returns nil when the timer is due (recorded
	// completion), or *Park to park until due. Duration
	// mismatch vs the persisted deadline is divergence
	// (the hook reports it — never silently re-arms).
	Sleep func(site string, d time.Duration) error
}

// Park is the wait/sleep control signal: the step must end
// parking (mirrors the durable Park shape). Exactly one of
// SignalChannel/TimerAt is set. NOT a failure — handlers
// propagate it via error return; swallowing it trips the
// replay cursor (out-of-order encounter → divergence).
type Park struct {
	SignalChannel string
	TimerAt       time.Time
}

func (e *Park) Error() string {
	if e.SignalChannel != "" {
		return "sdk: park on signal " + e.SignalChannel
	}
	return fmt.Sprintf("sdk: park until %s", e.TimerAt.UTC().Format(time.RFC3339))
}

// AsPark reports whether err is (or wraps) a *Park.
func AsPark(err error) (*Park, bool) {
	var p *Park
	if errors.As(err, &p) {
		return p, true
	}
	return nil, false
}

// StepDone is the fresh-execution control signal: the current
// step's verb completed — end the step successfully with
// Result (recorded into the step row). NOT a failure — same
// propagation discipline as Park.
type StepDone struct {
	Result []byte
}

func (e *StepDone) Error() string { return "sdk: step verb complete" }

// AsStepDone reports whether err is (or wraps) a *StepDone.
func AsStepDone(err error) (*StepDone, bool) {
	var s *StepDone
	if errors.As(err, &s) {
		return s, true
	}
	return nil, false
}

// TimeoutError reports an expired signal wait (v3 §10.5): the
// wait's armed deadline passed with no consumable delivery.
// Surfaces ONLY on replay (Execute mode records the timeout via
// StepDone and advances; the NEXT invocation replays it here, so
// the handler's timeout path always runs with the cursor past the
// wait — never mid-invocation, which would diverge). Handlers
// distinguish it via AsTimeout and take their timeout path;
// all other Wait errors propagate.
//
// The recorded form is engine-framed (leading \x1f — unframeable
// by business payloads, which are always valid JSON through
// Deliver): handlers never see the frame, only this type.
type TimeoutError struct {
	// Due is the armed deadline that passed (evidence).
	Due time.Time
}

func (e *TimeoutError) Error() string {
	return "sdk: signal wait expired (due " + e.Due.UTC().Format(time.RFC3339Nano) + ")"
}

// AsTimeout reports whether err is (or wraps) a *TimeoutError.
func AsTimeout(err error) (*TimeoutError, bool) {
	var t *TimeoutError
	if errors.As(err, &t) {
		return t, true
	}
	return nil, false
}

// DivergenceError is replay divergence: the handler encountered
// a site/verb out of definition order (v3 §8.1). Fail closed
// BEFORE any new mutation — the verb MUST NOT execute once
// Visit reports this. The facade records it and ends the
// workflow terminal/held (never a redrive loop).
type DivergenceError struct {
	Msg string
}

func (e *DivergenceError) Error() string { return "sdk: replay divergence: " + e.Msg }

// AsDivergence reports whether err is (or wraps) a
// *DivergenceError.
func AsDivergence(err error) (*DivergenceError, bool) {
	var d *DivergenceError
	if errors.As(err, &d) {
		return d, true
	}
	return nil, false
}

// runCtx is the engine Flow context.
type runCtx struct {
	tenant    string
	principal string
	ctx       context.Context
	hooks     RunHooks
}

func (r *runCtx) privateRun() {}

// Context returns the invocation context.
func (r *runCtx) Context() context.Context {
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

// NewRun builds a Run context. The Flow host calls this per
// step invocation; Miniapp unit tests may call it with stub
// hooks.
func NewRun(tenant, principal string, hooks RunHooks) Run {
	return NewRunCtx(context.Background(), tenant, principal, hooks)
}

// NewRunCtx builds a Run context with an invocation context.
func NewRunCtx(ctx context.Context, tenant, principal string, hooks RunHooks) Run {
	if tenant == "" || principal == "" {
		panic("sdk: NewRun requires tenant and principal")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &runCtx{tenant: tenant, principal: principal, ctx: ctx, hooks: hooks}
}

// carrierHooks lets Load/Tx/Effect dispatch through Run (the
// embedded TaskHooks — same verbs, flow-scoped closures).
// Cursor enforcement for those verbs lives in the runtime's
// hook wrappers (flow.go), not in this dispatch.
func (r *runCtx) carrierHooks() TaskHooks { return r.hooks.TaskHooks }

// VisitMode tells a verb how to treat the encounter.
type VisitMode int

const (
	// VisitReplay: behind the current step — short-circuit with
	// the recorded value and CONTINUE the handler.
	VisitReplay VisitMode = iota
	// VisitExecute: at the current step — execute (or park, or
	// complete-from-recorded) and END the step.
	VisitExecute
)

// SiteExpect is one definition-ordered verb site.
type SiteExpect struct {
	Name string
	Verb string // Load, Tx, Effect, Wait, Sleep
}

// ReplayCursor enforces encountered-vs-definition order (v3
// §8.1, ADR-0019). The runtime builds one per step invocation
// and threads it through its hook wrappers (the sdk verbs
// never see it). Sites behind current short-circuit
// (VisitReplay); the site at current executes (VisitExecute);
// anything else is a *DivergenceError (the verb MUST NOT
// execute once Visit reports it).
type ReplayCursor struct {
	sites   []SiteExpect
	current int
	at      int
	stuck   error
}

// NewReplayCursor builds the per-step-invocation cursor.
// sites is definition order (translator-extracted); current
// is the step index this invocation executes.
func NewReplayCursor(sites []SiteExpect, current int) *ReplayCursor {
	return &ReplayCursor{sites: sites, current: current}
}

// Visit records one verb encounter and returns its mode. The
// FIRST error wins (the cursor wedges — later encounters also
// error, so a diverged invocation can never recover into
// executing).
func (c *ReplayCursor) Visit(site, verb string) (VisitMode, error) {
	if c == nil {
		return VisitReplay, &DivergenceError{Msg: "nil replay cursor (unhosted Flow refused)"}
	}
	if c.stuck != nil {
		return VisitReplay, c.stuck
	}
	diverge := func(format string, args ...any) (VisitMode, error) {
		if c.stuck == nil {
			c.stuck = &DivergenceError{Msg: fmt.Sprintf(format, args...)}
		}
		return VisitReplay, c.stuck
	}
	if c.at >= len(c.sites) {
		return diverge("site %q beyond definition (%d sites)", site, len(c.sites))
	}
	exp := c.sites[c.at]
	if exp.Name != site || exp.Verb != verb {
		return diverge("encountered %s %q, definition has %s %q at position %d",
			verb, site, exp.Verb, exp.Name, c.at)
	}
	c.at++
	if c.at-1 < c.current {
		return VisitReplay, nil
	}
	if c.at-1 == c.current {
		return VisitExecute, nil
	}
	return diverge("site %q runs past current step %d", site, c.current)
}

// runOf asserts a bound Run for Flow-only verbs (Task/Item are
// REFUSED: v3 §2.4 "Only Flow may use Wait and Sleep" —
// enforced at dispatch, not just admission).
func runOf(ctx any, verb string) *runCtx {
	rc, ok := ctx.(*runCtx)
	if !ok {
		panic("sdk: " + verb + " requires an executor-bound Run (Flow-only verb refused)")
	}
	return rc
}

// signalNameOf extracts the declared signal name: a string, or
// any struct (including Signal[T]) with a Name string field.
func signalNameOf(v any) (string, bool) {
	if s, ok := v.(string); ok {
		return s, s != ""
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Struct {
		if f := rv.FieldByName("Name"); f.IsValid() && f.Kind() == reflect.String {
			return f.String(), f.String() != ""
		}
	}
	return "", false
}

// Wait blocks durably for a declared signal (runtime dispatch;
// the P3 stub in sites.go now forwards here — signatures
// identical, frozen shapes kept).
func Wait(ctx any, site string, signal any) (any, error) {
	rc := runOf(ctx, "Wait")
	if rc.hooks.Wait == nil {
		panic("sdk: Wait requires an executor-bound Run")
	}
	if site == "" {
		panic("sdk: Wait requires a site")
	}
	name, ok := signalNameOf(signal)
	if !ok {
		panic("sdk: Wait requires a signal name or Signal[T]")
	}
	return rc.hooks.Wait(site, name)
}

// WaitAs is the typed Wait form: the recorded payload decodes
// into T (single unmarshal — no precision loss).
func WaitAs[T any](ctx any, site string, signal any) (T, error) {
	var zero T
	raw, err := Wait(ctx, site, signal)
	if err != nil {
		return zero, err
	}
	rawBytes, ok := raw.([]byte)
	if !ok {
		return zero, fmt.Errorf("sdk: Wait hook must return []byte")
	}
	if uerr := json.Unmarshal(rawBytes, &zero); uerr != nil {
		return zero, uerr
	}
	return zero, nil
}

// Sleep persists a business-delay timer (runtime dispatch;
// the P3 stub in sites.go now forwards here).
func Sleep(ctx any, site string, d time.Duration) error {
	rc := runOf(ctx, "Sleep")
	if rc.hooks.Sleep == nil {
		panic("sdk: Sleep requires an executor-bound Run")
	}
	if site == "" {
		panic("sdk: Sleep requires a site")
	}
	if d < 0 {
		panic("sdk: Sleep requires a non-negative duration")
	}
	return rc.hooks.Sleep(site, d)
}
