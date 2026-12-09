package execb

// Class D Flow host (plan AP1-D-01, ADR-0019 (a′)): verified-
// straight-line handlers executed as durable Definitions with
// replay cursors. Mechanism recap (full rationale in ADR-0019):
//
//   - The translator (flowtranslate) verifies the subset and
//     extracts the ordered site manifest (checked in; CI
//     byte-reproducible). BindFlow re-verifies the manifest
//     fingerprint (tamper-evident against hand-edits).
//   - Each verb-site becomes one durable step; each step's Run
//     re-invokes THE handler under a replay cursor. Verbs
//     behind the current step short-circuit (recorded);
//     the verb AT the step executes-or-parks and ENDS the
//     invocation (control signals *Park/*StepDone via the
//     mandatory error return — the handler NEVER runs past
//     its step, so unexecuted verbs are never fabricated).
//   - Load/Tx/Effect short-circuit via the PROVEN SG-1 marker/
//     journal machinery (same code as B/C — recordID nil;
//     op-name uniqueness carries the key space).
//   - Wait short-circuits via recorded step payloads (the wait
//     state IS the record; ParkWait arrived-path + RTD6
//     recovery cover satisfaction); Sleep via a sleep marker
//     (duration/due — re-park uses the STORED due, and
//     duration mismatch is divergence, v3 §8.2).
//   - Encountered-vs-definition mismatch is *DivergenceError:
//     fail closed BEFORE any new mutation (verbs never
//     execute once Visit reports it; the cursor wedges).
//   - Pre-checks (marker/Prior reads before invoking) enforce:
//     behind-pointer sites recorded (else CORRUPTION —
//     decided-without-record, the SG-1 analog), current
//     verb recorded ⇒ fast-path complete (no invoke).
//   - A synthetic return step runs the postlude with all verbs
//     recorded and records the workflow output.
//   - Divergence → workflow FAILED + audit record via
//     supervisory CAS (never a redrive loop — deterministic
//     mismatch burns nothing); version skew → runtime HOLD
//     (existing mechanics; the facade ACKs held work).
//
// What this file does NOT do (later D slices): D Start/intake
// + River worker (D-01, next), Tx window proofs (D-02),
// signals/approvals/Deliver (D-03), D triggers + routing
// registry (D-04).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/flowtranslate"
	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/ids"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/tenantctx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	tdurable "github.com/PithomLabs/miniapp-studio/t1/durable"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
)

// FlowBinding[I, O] is the host-side Flow wiring: the verified
// manifest + the handler value. I is the Start input
// (LogicalKey derives from it); O is the workflow output
// (JSON-encoded by the return step, bounded like verb results).
type FlowBinding[I, O any] struct {
	Ref      sdk.AsyncOperationRef[I]
	Spec     sdk.Spec[I]
	Manifest flowtranslate.Manifest
	Handler  func(sdk.Run, I) (O, error)
}

// boundFlow is the type-erased Flow binding.
type boundFlow struct {
	spec     anySpec
	manifest flowtranslate.Manifest
	decode   func(json.RawMessage) (any, error)
	encode   func(any) ([]byte, error)
	handle   func(run sdk.Run, in any) (any, error)
	sites    []sdk.SiteExpect
	pins     map[string]flowtranslate.Site // site name → pins
	signals  map[string]bool               // WithSignals allowlist (delivery membership)
}

// BindFlow registers a Flow operation + its verified manifest.
// Admission: registry + permission + LogicalKey + positive
// Version re-verified; the manifest fingerprint recomputed
// (hand-edited manifests fail closed — re-run the translator);
// the manifest flow name must match the operation. Multi-version
// hosts bind each version separately (one sdk.App per version —
// the registry holds one version per op name); turns resolve the
// flowVersion returns one bound version (boundFlow contents are
// immutable after insert — safe to share).
func (h *Host) flowVersion(op string, ver int) (boundFlow, bool) {
	h.flowsMu.RLock()
	defer h.flowsMu.RUnlock()
	b, ok := h.flowVersions[op][ver]
	return b, ok
}

// flowSnapshot copies op's version map (ranges stay outside the
// lock — iteration over a live map would race binds).
func (h *Host) flowSnapshot(op string) map[int]boundFlow {
	h.flowsMu.RLock()
	defer h.flowsMu.RUnlock()
	out := make(map[int]boundFlow, len(h.flowVersions[op]))
	for v, b := range h.flowVersions[op] {
		out[v] = b
	}
	return out
}

// intake-pinned binding per step (see DefinitionFor). Bind all
// versions BEFORE DefinitionFor (later binds are refused).
func BindFlow[I, O any](h *Host, app *sdk.App, op FlowBinding[I, O]) error {
	if h == nil {
		return fmt.Errorf("execb: host required")
	}
	if op.Ref == nil || op.Handler == nil {
		return fmt.Errorf("execb: ref and handler required")
	}
	name := op.Ref.Name()
	found := false
	var subscribed []string
	for _, r := range app.Operations() {
		if r.Name == name {
			found = true
			if r.Kind != sdk.OpFlow {
				return fmt.Errorf("execb: %q is %s, not Flow", name, r.Kind)
			}
			if r.Permission != op.Spec.Permission {
				return fmt.Errorf("execb: permission mismatch for %q", name)
			}
			if r.Version != op.Spec.Version {
				return fmt.Errorf("execb: version mismatch for %q (registry %d, bind %d — bind the same Spec literal)",
					name, r.Version, op.Spec.Version)
			}
			subscribed = r.Signals
		}
	}
	if !found {
		return fmt.Errorf("execb: unregistered Flow %q", name)
	}
	if op.Spec.LogicalKey == nil {
		return fmt.Errorf("execb: Flow %q without LogicalKey", name)
	}
	if op.Spec.Version < 1 {
		return fmt.Errorf("execb: Flow %q needs Version >= 1 (v3 §14.1 immutable pin)", name)
	}
	if op.Manifest.Flow != name {
		return fmt.Errorf("execb: Flow %q manifest names %q", name, op.Manifest.Flow)
	}
	if op.Manifest.Subset != flowtranslate.SubsetVersion {
		return fmt.Errorf("execb: Flow %q manifest subset %q (want %q — re-run the translator)",
			name, op.Manifest.Subset, flowtranslate.SubsetVersion)
	}
	if want := flowtranslate.FingerprintOf(op.Manifest.Flow, op.Manifest.Handler, op.Manifest.Sites); want != op.Manifest.Fingerprint {
		return fmt.Errorf("execb: Flow %q manifest fingerprint mismatch (hand-edited? re-run the translator)", name)
	}
	hf := op.Handler
	sites := make([]sdk.SiteExpect, 0, len(op.Manifest.Sites))
	pins := map[string]flowtranslate.Site{}
	allowed := map[string]bool{}
	for _, n := range subscribed {
		allowed[n] = true
	}
	for _, s := range op.Manifest.Sites {
		// D-04: "return" is the reserved return-marker site
		// (verb markers would collide with output truth).
		if s.Name == returnSiteName {
			return fmt.Errorf("execb: Flow %q uses reserved site name %q", name, returnSiteName)
		}
		sites = append(sites, sdk.SiteExpect{Name: s.Name, Verb: s.Verb})
		pins[s.Name] = s
		// D-03: every pinned Wait channel must be subscribed
		// (runtime mirror of the translator's decl-resolution —
		// catches hand-built manifests; undeclared waits have no
		// validated delivery path and would strand).
		if s.Verb == "Wait" && !allowed[s.Signal] {
			return fmt.Errorf("execb: Flow %q waits on unsubscribed signal %q (add WithSignals)", name, s.Signal)
		}
	}
	ver := op.Spec.Version
	// Map phase (flowsMu write: defined-check + lineage scan +
	// insert are one atomic bind — concurrent binds of sibling
	// versions linearize here).
	h.flowsMu.Lock()
	defer h.flowsMu.Unlock()
	if h.definedFlows[name] {
		return fmt.Errorf("execb: Flow %q already defined (bind all versions before DefinitionFor)", name)
	}
	if h.flowVersions == nil {
		h.flowVersions = map[string]map[int]boundFlow{}
	}
	if h.flowVersions[name] == nil {
		h.flowVersions[name] = map[int]boundFlow{}
	}
	if prev, dup := h.flowVersions[name][ver]; dup {
		// Same version re-bound: identical fingerprint =
		// idempotent (harmless rewiring); changed fingerprint =
		// deploy bug (versions are immutable — §20.7).
		if prev.manifest.Fingerprint != op.Manifest.Fingerprint {
			return fmt.Errorf("execb: Flow %q version %d re-bound with a changed manifest (versions are immutable — bump the version)", name, ver)
		}
	}
	// Site-name positional lineage (§20.7 structural rule): site
	// names at each index must be IDENTICAL across all bound
	// versions of one op (records align by name; renames/
	// insertions silently shifting positions are breaking —
	// they need a NEW op, not a new version). Lengths may
	// differ (append-only evolution; pads cover completion —
	// see padStep).
	for otherVer, other := range h.flowVersions[name] {
		if otherVer == ver {
			continue
		}
		n := len(sites)
		if len(other.sites) < n {
			n = len(other.sites)
		}
		for i := 0; i < n; i++ {
			if sites[i].Name != other.sites[i].Name {
				return fmt.Errorf("execb: Flow %q v%d site %d is %q, v%d has %q (site names are positional-stable across versions — renames need a new op)",
					name, ver, i, sites[i].Name, otherVer, other.sites[i].Name)
			}
		}
	}
	bf := boundFlow{
		spec: anySpec{permission: op.Spec.Permission, version: op.Spec.Version,
			keyOf: eraseKey[I](name, op.Spec.LogicalKey), uses: op.Spec.Uses},
		manifest: op.Manifest,
		decode: func(raw json.RawMessage) (any, error) {
			var v I
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, err
			}
			return v, nil
		},
		encode: func(v any) ([]byte, error) {
			typed, ok := v.(O)
			if !ok {
				return nil, fmt.Errorf("execb: output type mismatch for %q", name)
			}
			raw, err := json.Marshal(typed)
			if err != nil {
				return nil, err
			}
			if int64(len(raw)) > h.pol.MaxResultBytes {
				return nil, fmt.Errorf("execb: flow output %d bytes exceeds bound", len(raw))
			}
			return raw, nil
		},
		handle: func(run sdk.Run, in any) (any, error) {
			typed, ok := in.(I)
			if !ok {
				return nil, fmt.Errorf("execb: input type mismatch for %q", name)
			}
			return hf(run, typed)
		},
		sites:   sites,
		pins:    pins,
		signals: allowed,
	}
	// NF-03 reciprocal admission (order-independent forced
	// mark): every approval ALREADY bound for op must see an
	// applying Tx in THIS version (same predicate the
	// approval path enforces — whichever bind completes the
	// pair validates it). Under the held write lock (direct
	// map access — no helpers here). Rejection precedes the
	// insert: failed binds register nothing.
	for sigName, sig := range h.signals[name] {
		if sig == nil || !sig.decl.IsApproval {
			continue
		}
		if err := requireApplyingTx(name, ver, bf, sigName); err != nil {
			return err
		}
	}
	h.flowVersions[name][ver] = bf
	return nil
}

// BindFlowRuntime attaches the durable engine (runtime + the SAME
// store handle — the facade reads ListSteps/GetWorkflow and
// transitions divergence/failure through it; no second store,
// no second engine). Mirrors BindCommander.
func (h *Host) BindFlowRuntime(rt *tdurable.Runtime, store FlowStore, au audit.Sink) {
	h.flowrt = rt
	h.flowstore = store
	h.flowaudit = au
}

// FlowRuntime is the narrow durable-runtime surface the facade
// drives (interface keeps the facade testable; *tdurable.Runtime
// satisfies it — asserted below).
type FlowRuntime interface {
	Register(d tdurable.Definition) error
	Resume(ctx context.Context, tenant, id string) error
	Create(ctx context.Context, tenant, kind, id string, input []byte) error
}

// FlowStore is the narrow durable-store surface the facade uses
// (reads + supervisory transitions; turns stay runtime-owned).
type FlowStore interface {
	GetWorkflow(ctx context.Context, tenant, id string) (tdurable.Workflow, error)
	ListSteps(ctx context.Context, tenant, id string) ([]tdurable.StepRecord, error)
	CompareAndSwapStatus(ctx context.Context, tenant, id string, fence int64, from []tdurable.Status, to tdurable.Status) error
}

var (
	_ FlowRuntime = (*tdurable.Runtime)(nil)
	_ FlowStore   = (*tdurable.PGStore)(nil)
)

// flowRuntime wraps the durable engine with the facade's outcome
// mapping (divergence/corruption → FAILED + audit; effect-failed →
// HELD + audit (operator redrives via OP); business-error → FAILED;
// fx-Held → BusyError(JobSnooze) so T1's worker snoozes instead of
// burning attempts (leases pace; restore resumes)). It satisfies
// BOTH the facade seam (FlowRuntime) and T1's delivery seam
// (t1river.DurableRuntime) — T1's ResumeWorker drives turns through
// the SAME mapping (D1 composition: River delivers, durable
// executes, the facade maps — exactly once, in exactly one place).
type flowRuntime struct {
	rt   *tdurable.Runtime
	host *Host
}

var (
	_ FlowRuntime            = (*flowRuntime)(nil)
	_ t1river.DurableRuntime = (*flowRuntime)(nil)
)

func (w *flowRuntime) Register(d tdurable.Definition) error { return w.rt.Register(d) }
func (w *flowRuntime) Create(ctx context.Context, tenant, kind, id string, input []byte) error {
	return w.rt.Create(ctx, tenant, kind, id, input)
}
func (w *flowRuntime) DueWakeups(ctx context.Context, now time.Time, limit int) ([]tdurable.Workflow, error) {
	return w.rt.DueWakeups(ctx, now, limit)
}
func (w *flowRuntime) StuckWorkflows(ctx context.Context, olderThan time.Time, limit int) ([]tdurable.Workflow, error) {
	return w.rt.StuckWorkflows(ctx, olderThan, limit)
}

func (w *flowRuntime) Resume(ctx context.Context, tenant, id string) error {
	err := w.rt.Resume(ctx, tenant, id)
	if err == nil {
		return nil
	}
	h := w.host
	if d, ok := sdk.AsDivergence(err); ok {
		return h.recordTerminal(ctx, tenant, id, "divergence", d.Msg)
	}
	var held *flowHeld
	if errors.As(err, &held) {
		return h.recordHeld(ctx, tenant, id, held.reason, held.detail)
	}
	var biz *sdk.BusinessError
	if errors.As(err, &biz) {
		return h.recordTerminal(ctx, tenant, id, "business-error", biz.Err.Error())
	}
	var void *ApprovalVoidError
	if errors.As(err, &void) {
		return h.recordTerminal(ctx, tenant, id, "approval-void", void.Reason)
	}
	var ina *ApprovalInadmissibleError
	if errors.As(err, &ina) {
		return h.recordTerminal(ctx, tenant, id, "approval-inadmissible", ina.Reason)
	}
	var dm *flowDefMismatch
	if errors.As(err, &dm) {
		return h.recordTerminal(ctx, tenant, id, "def-fingerprint", dm.Error())
	}
	if _, ok := sdk.AsTimeout(err); ok {
		// Unhandled timeout: the handler saw the replayed
		// TimeoutError and returned it (no timeout path).
		// Replay is deterministic (same TimeoutError forever)
		// so retrying would burn: terminal FAILED, loud.
		return h.recordTerminal(ctx, tenant, id, "unhandled-timeout", err.Error())
	}
	var fhe *fx.HeldError
	if errors.As(err, &fhe) {
		// Held (live lease or revocation): timed recheck without
		// attempt burn. Shaped as BusyError so T1's worker (which
		// only snoozes Busy) parks it past the lease; restore
		// resumes on recheck. The audit trail (denial evidence,
		// hold reasons) keeps the states distinguishable —
		// the shape is transport, never the record.
		return &tdurable.BusyError{RetryAfter: JobSnooze}
	}
	return err
}

// FacadeProtocolVersion stamps T1 definitions + rows (D-04):
// T1's version check guards FACADE-PROTOCOL skew across
// processes (its documented purpose — duplicate defs fail,
// skewed rows hold). FLOW versions route ENTIRELY in the
// facade via the intake pin (multi-version registry below) —
// T1 never sees them, so one def serves all bound versions
// and frozen T1 needs no change. NEVER derive this from a
// flow version (that reintroduces T1-level flow holds and
// breaks multi-version routing).
const FacadeProtocolVersion = "facade/1"

// DefinitionFor builds the durable Definition for a bound flow:
// one RESOLVING step per longest-version site + one resolving
// return slot. Each closure resolves the PINNED binding per
// step from the intake pin (multi-version routing — D-04):
// idx < len(pinned) runs the pinned verb; idx == len runs the
// pinned return; idx > len pads (framed no-op — mixed-length
// completion, see padStep). T1 drives positionally; the facade
// maps position ⟷ pinned meaning per step (D1 composition).
// Call AFTER binding all versions (later binds are refused —
// the def length freezes at define time; re-registering would
// fork T1 positional truth).
func (h *Host) DefinitionFor(op string) (tdurable.Definition, error) {
	h.flowsMu.Lock()
	defer h.flowsMu.Unlock()
	versions, ok := h.flowVersions[op]
	if !ok || len(versions) == 0 {
		return tdurable.Definition{}, fmt.Errorf("execb: no flow bound for %q", op)
	}
	if h.flowrt == nil || h.flowstore == nil {
		return tdurable.Definition{}, fmt.Errorf("execb: flow runtime not bound (BindFlowRuntime first)")
	}
	// Longest bound version lends the step NAMES (positional
	// lineage guarantees the shared prefix names every pinned
	// version; records align by construction).
	longest := longestFlow(versions)
	steps := make([]tdurable.Step, 0, len(longest.sites)+1)
	for i, s := range longest.sites {
		idx := i
		steps = append(steps, tdurable.Step{Name: s.Name, Run: func(sctx tdurable.StepCtx) (tdurable.StepOut, error) {
			return h.runResolvedStep(sctx, op, idx)
		}})
	}
	steps = append(steps, tdurable.Step{Name: "return", Run: func(sctx tdurable.StepCtx) (tdurable.StepOut, error) {
		return h.runResolvedStep(sctx, op, len(longest.sites))
	}})
	if h.definedFlows == nil {
		h.definedFlows = map[string]bool{}
	}
	h.definedFlows[op] = true
	return tdurable.Define(op, FacadeProtocolVersion, 0, steps...)
}

// longestFlow returns the longest bound version (ties → highest
// version number — deterministic).
func longestFlow(versions map[int]boundFlow) boundFlow {
	var best boundFlow
	bestVer, bestLen := -1, -1
	for v, b := range versions {
		if len(b.sites) > bestLen || (len(b.sites) == bestLen && v > bestVer) {
			best, bestVer, bestLen = b, v, len(b.sites)
		}
	}
	return best
}

// runResolvedStep resolves the pinned binding and dispatches by
// pinned length (verb / return / pad — see DefinitionFor).
func (h *Host) runResolvedStep(sctx tdurable.StepCtx, op string, idx int) (tdurable.StepOut, error) {
	b, err := h.resolvePinned(sctx.Ctx, op, sctx.Tenant, sctx.WorkflowID)
	if err != nil {
		return tdurable.StepOut{}, err
	}
	switch {
	case idx < len(b.sites):
		return h.runFlowStep(sctx, op, b, idx, b.sites[idx])
	case idx == len(b.sites):
		return h.runFlowReturn(sctx, op, b)
	default:
		return h.padStep(sctx, op, b, idx)
	}
}

// padFrame marks padding records (mixed-length completion):
// unframeable by business results (markers/payloads never start
// with \x1f), recognizable by adoption guards (pads prove a
// region ran contentless — see AdoptVersion).
const padFrame = "\x1fpad"

// padStep completes a def slot past the pinned version's length
// (short pinned version under a longer def — the pinned return
// already ran; these slots advance the pointer to completion
// WITHOUT executing anything). Framed, so adoption guards can
// prove the region contentless (never silently reinterpreted).
func (h *Host) padStep(sctx tdurable.StepCtx, op string, b boundFlow, idx int) (tdurable.StepOut, error) {
	_ = sctx
	_ = op
	_ = b
	_ = idx
	return tdurable.StepOut{Result: []byte(padFrame)}, nil
}

// flowDefMismatch reports a same-version definition-fingerprint
// divergence (v3 §20.7 — the deployed code changed under an
// immutable version). Terminal, loud, never retried: retrying
// cannot fix a deploy bug (operator restores the code or bumps
// the version + adopts; see AdoptVersion).
type flowDefMismatch struct {
	op       string
	version  int
	recorded string
	bound    string
}

func (e *flowDefMismatch) Error() string {
	return fmt.Sprintf("execb: flow %q v%d definition changed under an immutable version (recorded %.12s, bound %.12s)",
		e.op, e.version, e.recorded, e.bound)
}

// latestFlow returns the highest bound version (deterministic).
func (h *Host) latestFlow(op string) (boundFlow, bool) {
	versions := h.flowSnapshot(op)
	if len(versions) == 0 {
		return boundFlow{}, false
	}
	var best boundFlow
	bestVer := -1
	for v, b := range versions {
		if v > bestVer {
			best, bestVer = b, v
		}
	}
	return best, true
}

// subscribedUnion is the delivery-membership union across bound
// versions (old versions' signals stay deliverable after newer
// versions drop them — per-version Wait pins still gate parking,
// so the union widens nothing unsound).
func (h *Host) subscribedUnion(op string) map[string]bool {
	out := map[string]bool{}
	for _, b := range h.flowSnapshot(op) {
		for s := range b.signals {
			out[s] = true
		}
	}
	return out
}

// resolvePinned resolves the intake-pinned binding for one step
// (multi-version routing — the ONLY version authority in the
// facade; T1 sees only FacadeProtocolVersion). Missing version →
// BusyError (self-healing backoff — another deploy may serve;
// never routes to latest, never records a hold that would block
// a serving deploy). Definition-fingerprint mismatch →
// flowDefMismatch (terminal — deploy bug, §20.7). Empty recorded
// fingerprint (pre-D-04 starts) auto-pins conditionally
// (first-writer-wins; losers re-read and enforce).
func (h *Host) resolvePinned(ctx context.Context, op, tenant, id string) (boundFlow, error) {
	var pin int
	var recorded string
	err := h.pool.QueryRow(ctx, `SELECT callee_version, callee_def_fp FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		tenant, op, id).Scan(&pin, &recorded)
	if err != nil {
		return boundFlow{}, fmt.Errorf("execb: flow %q has no intake (Start-only ingress): %w", op, err)
	}
	b, ok := h.flowVersion(op, pin)
	if !ok {
		return boundFlow{}, &tdurable.BusyError{RetryAfter: VersionHoldSnooze}
	}
	want := b.manifest.Fingerprint
	if recorded == "" {
		tag, err := h.pool.Exec(ctx, `UPDATE miniapp_job_intake SET callee_def_fp = $1
WHERE tenant_id = $2 AND operation = $3 AND logical_key = $4 AND callee_def_fp = ''`,
			want, tenant, op, id)
		if err != nil {
			return boundFlow{}, err
		}
		if tag.RowsAffected() == 1 {
			return b, nil // pinned on first sight
		}
		// Lost the pin race: re-read and enforce.
		if err := h.pool.QueryRow(ctx, `SELECT callee_def_fp FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
			tenant, op, id).Scan(&recorded); err != nil {
			return boundFlow{}, err
		}
	}
	if recorded != want {
		return boundFlow{}, &flowDefMismatch{op: op, version: pin, recorded: recorded, bound: want}
	}
	return b, nil
}

// flowStepCtx carries per-step-invocation wiring.
type flowStepCtx struct {
	ctx    context.Context
	op     string
	b      boundFlow
	idx    int
	site   sdk.SiteExpect
	tenant string
	key    string
	perm   authz.Permission
	input  any
	prior  map[string][]byte
	cursor *sdk.ReplayCursor
}

// installTurnIdentity builds the trusted turn ctx: T1 row
// authority for the tenant (sctx.Tenant), intake-resolved
// principal. Ambient mismatch fails closed (confused deputy)
// — the step errors instead of running under a wrong tenant.
func installTurnIdentity(sctx tdurable.StepCtx, principal string) (context.Context, error) {
	if _, verr := tenantctx.VerifyInstall(sctx.Ctx, sctx.Tenant); verr != nil {
		return nil, verr
	}
	return tenantctx.Install(sctx.Ctx, sctx.Tenant, principal), nil
}

// runFlowStep executes one verb step: pre-checks, then handler
// re-invocation under the replay cursor.
func (h *Host) runFlowStep(sctx tdurable.StepCtx, op string, b boundFlow, idx int, site sdk.SiteExpect) (tdurable.StepOut, error) {
	fc, out, done, err := h.prepareStep(sctx, op, b, idx)
	if err != nil || done {
		return out, err
	}
	turnCtx, terr := installTurnIdentity(sctx, fc.perm.Subject)
	if terr != nil {
		return tdurable.StepOut{}, fmt.Errorf("execb: flow %q step %q identity refused: %w", op, site.Name, terr)
	}
	fc.ctx = turnCtx
	run := sdk.NewRunCtx(turnCtx, fc.tenant, fc.perm.Subject, h.flowHooks(fc))
	_, herr := b.handle(run, fc.input)
	if herr != nil {
		return h.mapStepError(sctx, fc, herr)
	}
	// Clean handler return inside a VERB step: the current verb
	// neither executed, parked, nor errored. With all-behind
	// recorded this means the verb short-circuited WITHOUT the
	// cursor ending the step — impossible by construction
	// (Execute mode always ends the step) — so this is runtime/
	// translator skew. Fail loud, never guess.
	return tdurable.StepOut{}, fmt.Errorf("execb: flow %q step %q returned cleanly without executing (translator/runtime skew)", op, site.Name)
}

// prepareStep loads invocation state + runs pre-checks. done=true
// returns out directly (fast-path complete); err fails the step.
func (h *Host) prepareStep(sctx tdurable.StepCtx, op string, b boundFlow, idx int) (*flowStepCtx, tdurable.StepOut, bool, error) {
	// Invocation identity: tenant + key from the workflow row
	// (input carries the key? No — the key derives from input;
	// but the ROW is authoritative post-create. The facade
	// stashes tenant/key/principal at Create (flowmeta table?
	// NO new authority — derive: tenant from row; key by
	// re-deriving from the recorded input bytes!).
	wf, err := h.flowstore.GetWorkflow(sctx.Ctx, sctx.Tenant, sctx.WorkflowID)
	if err != nil {
		return nil, tdurable.StepOut{}, false, err
	}
	in, err := b.decode(wf.Input)
	if err != nil {
		return nil, tdurable.StepOut{}, false, fmt.Errorf("execb: flow %q input undecodable: %w", op, err)
	}
	// Key from the ROW (durable ID == intake key by worker
	// construction) — NEVER re-derived from input: detached
	// starts namespace the execution key away from the callee
	// LogicalKey, so re-derivation mismatches intake (and would
	// fork marker identity across redeliveries).
	key := sctx.WorkflowID
	// Principal from intake (initiated_by — same table B/C use;
	// Start-gated so always present; multi-instance safe because
	// read, never stashed).
	var principal string
	err = h.pool.QueryRow(sctx.Ctx, `SELECT initiated_by FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		sctx.Tenant, op, key).Scan(&principal)
	if err != nil {
		return nil, tdurable.StepOut{}, false, fmt.Errorf("execb: flow %q has no intake (Start-only ingress): %w", op, err)
	}
	perm := authz.Permission{Subject: principal, Object: "op:" + op, Operation: b.spec.permission}
	// Prior: recorded step results by site (fresh read per step —
	// later steps in one turn see earlier completions).
	steps, err := h.flowstore.ListSteps(sctx.Ctx, sctx.Tenant, sctx.WorkflowID)
	if err != nil {
		return nil, tdurable.StepOut{}, false, err
	}
	prior := map[string][]byte{}
	for _, r := range steps {
		if r.Status == "completed" {
			prior[r.Name] = r.Result
		}
	}
	fc := &flowStepCtx{ctx: sctx.Ctx, op: op, b: b, idx: idx, tenant: sctx.Tenant, key: key,
		perm: perm, input: in, prior: prior, cursor: sdk.NewReplayCursor(b.sites, idx)}
	// Pre-checks (BEFORE invoking): behind-pointer sites recorded
	// (else CORRUPTION); current verb recorded ⇒ fast-path.
	for j := 0; j < idx; j++ {
		rec, err := h.siteRecorded(sctx.Ctx, fc, b.sites[j])
		if err != nil {
			return nil, tdurable.StepOut{}, false, err
		}
		if !rec {
			return nil, tdurable.StepOut{}, false, h.corrupt(op, key, b.sites[j].Name, "pointer advanced past unrecorded site")
		}
	}
	rec, raw, err := h.currentRecorded(sctx.Ctx, fc, b.sites[idx])
	if err != nil {
		return nil, tdurable.StepOut{}, false, err
	}
	if rec {
		// Fast path: current verb already recorded (crash
		// between marker-commit and Checkpoint) — complete
		// WITHOUT invoking (no re-execution, no park).
		return nil, tdurable.StepOut{Result: raw}, true, nil
	}
	return fc, tdurable.StepOut{}, false, nil
}

// siteRecorded reports whether a behind-pointer site has its
// record (verb-appropriate truth: markers for Load/Tx/Effect,
// step payload for Wait/Sleep).
func (h *Host) siteRecorded(ctx context.Context, fc *flowStepCtx, s sdk.SiteExpect) (bool, error) {
	switch s.Verb {
	case "Load", "Tx":
		stepID := flowStepID(fc.tenant, fc.op, fc.key, s.Name)
		_, found, err := readMarker(ctx, h.pool, stepID)
		return found, err
	case "Effect":
		// Effects journal (K5), they don't mark: behind-pointer
		// ⟹ the hook returned success ⟹ fx recorded ⟹ journal
		// CONFIRMED (anything else is journal loss/corruption).
		// fx returns errors (never results) for failed/unknown/
		// held outcomes, so a completed Effect step is always
		// CONFIRMED — exactly.
		return h.effectConfirmed(ctx, fc, s.Name)
	case "Wait", "Sleep":
		_, found := fc.prior[s.Name]
		return found, nil
	}
	return false, fmt.Errorf("execb: unknown verb %q", s.Verb)
}

// currentRecorded fast-paths a recorded current verb. Load/Tx/
// Effect: marker bytes. Wait: a Prior record at the current
// pointer is CORRUPTION (Checkpoint writes record+pointer
// atomically — record-without-advance is impossible via the
// runtime). Sleep: same (completion record), EXCEPT the sleep
// marker (duration/due) is NOT completion — it only arms
// re-parks (handled inside the Sleep hook, not here).
func (h *Host) currentRecorded(ctx context.Context, fc *flowStepCtx, s sdk.SiteExpect) (bool, []byte, error) {
	switch s.Verb {
	case "Load", "Tx":
		stepID := flowStepID(fc.tenant, fc.op, fc.key, s.Name)
		raw, found, err := readMarker(ctx, h.pool, stepID)
		return found, raw, err
	case "Effect":
		// No fast path: re-invoke unconditionally. A CONFIRMED
		// journal replays recorded (no re-fire); anything else
		// reconciles/holds through existing fx machinery. The
		// hook + Execute mode converge without a pre-read.
		return false, nil, nil
	case "Wait", "Sleep":
		if _, found := fc.prior[s.Name]; found {
			return false, nil, h.corrupt(fc.op, fc.key, s.Name, "completion record without pointer advance")
		}
		return false, nil, nil
	}
	return false, nil, fmt.Errorf("execb: unknown verb %q", s.Verb)
}

// effectConfirmed reports whether an Effect site's journal is
// CONFIRMED (read-only Lookup — no claims, no mutations).
func (h *Host) effectConfirmed(ctx context.Context, fc *flowStepCtx, site string) (bool, error) {
	eid := ids.EffectID(fc.tenant, fc.op, fc.key, site, nil)
	eff, err := h.fx.Stores.Journal.Lookup(ctx, journal.Key{
		Tenant: fc.tenant, Namespace: fc.op, Key: eid})
	if err != nil {
		if errors.Is(err, journal.ErrNoEffect) {
			return false, nil
		}
		return false, err
	}
	return eff.State == journal.StateConfirmed, nil
}

// flowStepID derives the marker StepID for a flow verb site
// (record nil — flows are key-scoped like Jobs; op-name
// uniqueness carries the key space — see package header).
func flowStepID(tenant, op, key, site string) string {
	_, stepID := StepKey(tenant, op, key, site, nil)
	return stepID
}

// flowHooks builds the Run hooks for one step invocation (cursor
// enforcement woven in — see package header for the protocol).
func (h *Host) flowHooks(fc *flowStepCtx) sdk.RunHooks {
	principal := fc.perm.Subject
	b := fc.b
	cursor := fc.cursor
	tenant, op, key := fc.tenant, fc.op, fc.key
	perm := fc.perm
	return sdk.RunHooks{
		TaskHooks: sdk.TaskHooks{
			Effect: func(site string, ref sdk.CapabilityRef, rin any) (any, error) {
				mode, err := cursor.Visit(site, "Effect")
				if err != nil {
					return nil, err
				}
				if pin, ok := b.pins[site]; !ok || pin.Cap == "" || pin.Cap != ref.ID {
					return nil, &sdk.DivergenceError{Msg: fmt.Sprintf("site %q capability %q != pinned %q", site, ref.ID, pin.Cap)}
				}
				out, herr := h.effect(fc.ctx, op, tenant, principal, perm,
					boundHandler{spec: b.spec}, key, nil, site, ref, rin)
				if herr != nil {
					return nil, herr
				}
				if mode == sdk.VisitExecute {
					raw, _ := json.Marshal(out)
					return nil, &sdk.StepDone{Result: raw}
				}
				return out, nil
			},
			Load: func(site string, fn any) ([]byte, error) {
				mode, err := cursor.Visit(site, "Load")
				if err != nil {
					return nil, err
				}
				raw, herr := h.loadVerb(fc.ctx, tenant, op, key, site, nil, fn)
				if herr != nil {
					return nil, herr
				}
				if mode == sdk.VisitExecute {
					return nil, &sdk.StepDone{Result: raw}
				}
				return raw, nil
			},
			Tx: func(site string, fn any) ([]byte, error) {
				mode, err := cursor.Visit(site, "Tx")
				if err != nil {
					return nil, err
				}
				raw, herr := h.txVerb(fc.ctx, tenant, principal, op, key, site, nil, fn)
				if herr != nil {
					return nil, herr
				}
				if mode == sdk.VisitExecute {
					return nil, &sdk.StepDone{Result: raw}
				}
				return raw, nil
			},
			TxApproval: func(site, signal string, fn any) ([]byte, error) {
				mode, err := cursor.Visit(site, "Tx")
				if err != nil {
					return nil, err
				}
				// Mirror-check: runtime signal vs the
				// translator pin (translator/runtime skew
				// is divergence — same discipline as
				// Effect cap pins, never silent).
				if pin, ok := b.pins[site]; !ok || pin.Approval == "" || pin.Approval != signal {
					return nil, &sdk.DivergenceError{Msg: fmt.Sprintf("site %q approval mark %q != runtime %q",
						site, pin.Approval, signal)}
				}
				raw, herr := h.txVerb(fc.ctx, tenant, principal, op, key, site, nil, fn, signal)
				if herr != nil {
					return nil, herr
				}
				if mode == sdk.VisitExecute {
					return nil, &sdk.StepDone{Result: raw}
				}
				return raw, nil
			},
		},
		Wait: func(site, signal string) ([]byte, error) {
			mode, err := cursor.Visit(site, "Wait")
			if err != nil {
				return nil, err
			}
			if pin, ok := b.pins[site]; !ok || pin.Signal == "" || pin.Signal != signal {
				return nil, &sdk.DivergenceError{Msg: fmt.Sprintf("site %q signal %q != pinned %q", site, signal, pin.Signal)}
			}
			if payload, ok := fc.prior[site]; ok {
				// Pads never replay as waits (mixed-length
				// completion records under positional names —
				// a pad here means adoption confusion or
				// tamper: fail closed, never serve as payload).
				if isPadRecord(payload) {
					return nil, h.corrupt(op, key, site, "pad record replayed as wait (adoption anomaly)")
				}
				if mode == sdk.VisitExecute {
					// Fast-path re-record (crash between
					// record and Checkpoint) — opaque bytes
					// (payload OR timeout frame alike).
					return nil, &sdk.StepDone{Result: payload}
				}
				// Replay: timeout frames surface as TimeoutError
				// (the handler's timeout path runs with the
				// cursor past the wait — always sound).
				if isTimeoutRecord(payload) {
					due, derr := parseTimeoutRecord(payload)
					if derr != nil {
						return nil, h.corrupt(op, key, site, "unreadable timeout record")
					}
					return nil, &sdk.TimeoutError{Due: due}
				}
				return payload, nil
			}
			if mode == sdk.VisitReplay {
				return nil, h.corrupt(op, key, site, "pointer advanced past unrecorded wait")
			}
			// D-04: expiry decision BEFORE parking (T1 parks
			// are channel-XOR-timer — signal waits carry no
			// T1 timer, so the facade decides timeout vs park
			// here, linearized against deliveries via the
			// signal lock; the sweep supplies the wake).
			timedOut, due, terr := h.waitTimeoutCheck(fc, signal)
			if terr != nil {
				return nil, terr
			}
			if timedOut {
				// Record the timeout WITHOUT surfacing it:
				// the handler observes it on replay (cursor
				// past the wait — mid-invocation surfacing
				// would diverge).
				return nil, &sdk.StepDone{Result: timeoutRecord(due)}
			}
			// D-03: arm wait-entry state (expiry/binding/policy)
			// BEFORE parking (park ⟹ armed — wait.go).
			if perr := h.waitPark(fc, site, signal); perr != nil {
				return nil, perr
			}
			return nil, &sdk.Park{SignalChannel: signal}
		},
		Sleep: func(site string, d time.Duration) error {
			mode, err := cursor.Visit(site, "Sleep")
			if err != nil {
				return err
			}
			if payload, ok := fc.prior[site]; ok {
				if mode == sdk.VisitExecute {
					return &sdk.StepDone{Result: payload}
				}
				return nil
			}
			if mode == sdk.VisitReplay {
				return h.corrupt(op, key, site, "pointer advanced past unrecorded sleep")
			}
			return h.sleepPark(fc, site, d)
		},
	}
}

// mapStepError converts handler outcomes: control signals to
// StepOut, divergence to recorded failure, real errors up.
func (h *Host) mapStepError(sctx tdurable.StepCtx, fc *flowStepCtx, herr error) (tdurable.StepOut, error) {
	if p, ok := sdk.AsPark(herr); ok {
		if p.SignalChannel != "" {
			return tdurable.StepOut{Park: &tdurable.Park{SignalChannel: p.SignalChannel}}, nil
		}
		return tdurable.StepOut{Park: &tdurable.Park{TimerAt: p.TimerAt}}, nil
	}
	if sd, ok := sdk.AsStepDone(herr); ok {
		return tdurable.StepOut{Result: sd.Result}, nil
	}
	if _, ok := sdk.AsDivergence(herr); ok {
		// Divergence/corruption: the step returns the typed
		// error; DriveFlow records FAILED + audit (never a
		// redrive loop — deterministic mismatch burns nothing).
		return tdurable.StepOut{}, herr
	}
	var failed *fx.FailedError
	if errors.As(herr, &failed) {
		// Terminal definite failure: HELD (not failed) — the
		// journal is terminal-stable and the operator redrives
		// via AP1-OP with evidence (B taxonomy, D shape: B has
		// no workflow row to hold; D does).
		return tdurable.StepOut{}, &flowHeld{reason: "effect-failed", detail: failed.Evidence}
	}
	var biz *sdk.BusinessError
	if errors.As(herr, &biz) {
		// Deterministic business bug: terminal FAILED (same
		// taxonomy as B/C — no burn on deterministic failure).
		return tdurable.StepOut{}, herr
	}
	var void *ApprovalVoidError
	if errors.As(herr, &void) {
		// Stale approval at apply: terminal FAILED via the
		// Resume mapper (void approvals never redrive).
		return tdurable.StepOut{}, herr
	}
	var ina *ApprovalInadmissibleError
	if errors.As(herr, &ina) {
		// Unserializable approval: terminal FAILED via the
		// Resume mapper (deterministic config bug).
		return tdurable.StepOut{}, herr
	}
	return tdurable.StepOut{}, herr
}

// flowHeld marks HELD outcomes (operator-redrivable, never
// auto-retried — the River job completes; OP Redrive resumes).
type flowHeld struct {
	reason string
	detail string
}

func (e *flowHeld) Error() string { return "execb: flow held: " + e.reason }

// corrupt builds the corruption error (decided-without-record —
// the SG-1 analog for flows; the facade records it terminal,
// proof-gated like divergence).
func (h *Host) corrupt(op, key, site, why string) error {
	return &sdk.DivergenceError{Msg: fmt.Sprintf("flow %q key %q site %q: CORRUPTION: %s", op, key, site, why)}
}

// sleepPark implements Sleep parking with the sleep marker
// (duration/due): first park writes it; re-parks reuse the
// STORED due (no wall-clock recomputation); duration mismatch
// is divergence (v3 §8.2).
func (h *Host) sleepPark(fc *flowStepCtx, site string, d time.Duration) error {
	stepID := flowStepID(fc.tenant, fc.op, fc.key, site)
	ctx := fc.ctx
	raw, found, err := readMarker(ctx, h.pool, stepID)
	if err != nil {
		return err
	}
	if found {
		var m struct {
			DurationNanos int64  `json:"duration_ns"`
			Due           string `json:"due"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return h.corrupt(fc.op, fc.key, site, "unreadable sleep marker")
		}
		if m.DurationNanos != int64(d) {
			return &sdk.DivergenceError{Msg: fmt.Sprintf("site %q sleep duration changed (%v vs recorded %v)", site, d, time.Duration(m.DurationNanos))}
		}
		due, err := time.Parse(time.RFC3339Nano, m.Due)
		if err != nil {
			return h.corrupt(fc.op, fc.key, site, "unreadable sleep due")
		}
		return &sdk.Park{TimerAt: due}
	}
	// First park: claim the sleep marker (fenced, marker-first —
	// same protocol as Load; concurrent first-parks converge by
	// PK), then park on the computed due.
	key, _ := StepKey(fc.tenant, fc.op, fc.key, site, nil)
	claim, err := ClaimStep(ctx, h.k6, h.pool, key, stepID, fx.DefaultLeaseTTL)
	if err != nil {
		return err
	}
	switch claim.Outcome {
	case StepRecorded:
		// Lost a race: re-read (recursion depth 1 — the
		// marker now exists).
		return h.sleepPark(fc, site, d)
	case StepHeld:
		return &fx.HeldError{Reason: "sleep marker fence held; redrive", Evidence: stepID}
	}
	due := time.Now().UTC().Add(d)
	raw, _ = json.Marshal(struct {
		DurationNanos int64  `json:"duration_ns"`
		Due           string `json:"due"`
	}{int64(d), due.Format(time.RFC3339Nano)})
	if _, err := h.pool.Exec(ctx, `INSERT INTO miniapp_step_markers
(step_id, tenant, operation, result, schema_id) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING`, stepID, fc.tenant, fc.op, raw, markerSchema); err != nil {
		return err
	}
	CompleteStep(ctx, h.k6, key)
	return &sdk.Park{TimerAt: due}
}

// runFlowReturn executes the synthetic return step: all verbs
// replay (pre-checked recorded), the postlude runs, the clean
// return encodes the workflow output.
// returnSiteName is the reserved return-marker site (verb
// sites may not use it — enforced at BindFlow + translator).
const returnSiteName = "return"

func (h *Host) runFlowReturn(sctx tdurable.StepCtx, op string, b boundFlow) (tdurable.StepOut, error) {
	wf, err := h.flowstore.GetWorkflow(sctx.Ctx, sctx.Tenant, sctx.WorkflowID)
	if err != nil {
		return tdurable.StepOut{}, err
	}
	in, err := b.decode(wf.Input)
	if err != nil {
		return tdurable.StepOut{}, fmt.Errorf("execb: flow %q input undecodable: %w", op, err)
	}
	key := sctx.WorkflowID // row authority (see prepareStep)
	// Return-marker first (D-04): the postlude runs ONCE, ever.
	// A present marker short-circuits (crash between marker and
	// Checkpoint; post-adoption pads under a newer pin — the new
	// postlude must NOT run when the old one already did).
	// Marker truth also survives T1 record-name aliasing (mixed-
	// length defs record the return under positional names) —
	// OutputFor reads the marker, never the T1 record.
	retID := flowStepID(sctx.Tenant, op, key, returnSiteName)
	if raw, found, err := readMarker(sctx.Ctx, h.pool, retID); err != nil {
		return tdurable.StepOut{}, err
	} else if found {
		return tdurable.StepOut{Result: raw}, nil
	}
	var principal string
	err = h.pool.QueryRow(sctx.Ctx, `SELECT initiated_by FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		sctx.Tenant, op, key).Scan(&principal)
	if err != nil {
		return tdurable.StepOut{}, fmt.Errorf("execb: flow %q has no intake: %w", op, err)
	}
	perm := authz.Permission{Subject: principal, Object: "op:" + op, Operation: b.spec.permission}
	steps, err := h.flowstore.ListSteps(sctx.Ctx, sctx.Tenant, sctx.WorkflowID)
	if err != nil {
		return tdurable.StepOut{}, err
	}
	prior := map[string][]byte{}
	for _, r := range steps {
		if r.Status == "completed" {
			prior[r.Name] = r.Result
		}
	}
	turnCtx, terr := installTurnIdentity(sctx, principal)
	if terr != nil {
		return tdurable.StepOut{}, fmt.Errorf("execb: flow %q return identity refused: %w", op, terr)
	}
	fc := &flowStepCtx{ctx: turnCtx, op: op, b: b, idx: len(b.sites), tenant: sctx.Tenant, key: key,
		perm: perm, input: in, prior: prior, cursor: sdk.NewReplayCursor(b.sites, len(b.sites))}
	// Every verb must be recorded (pointer ran past all of them).
	for _, s := range b.sites {
		rec, err := h.siteRecorded(sctx.Ctx, fc, s)
		if err != nil {
			return tdurable.StepOut{}, err
		}
		if !rec {
			return tdurable.StepOut{}, h.corrupt(op, key, s.Name, "return step with unrecorded verb")
		}
	}
	run := sdk.NewRunCtx(turnCtx, fc.tenant, principal, h.flowHooks(fc))
	res, herr := b.handle(run, fc.input)
	if herr != nil {
		return h.mapStepError(sctx, fc, herr)
	}
	enc, err := b.encode(res)
	if err != nil {
		return tdurable.StepOut{}, err
	}
	// Marker BEFORE the T1 record commits (Checkpoint owns that
	// tx): crash between ⟹ marker present, record absent ⟹ the
	// re-run short-circuits above (same bytes — deterministic
	// postlude; first-wins on conflict).
	if _, err := h.pool.Exec(sctx.Ctx, `INSERT INTO miniapp_step_markers
(step_id, tenant, operation, result, schema_id) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING`, retID, sctx.Tenant, op, enc, markerSchema); err != nil {
		return tdurable.StepOut{}, err
	}
	return tdurable.StepOut{Result: enc}, nil
}

// OutputFor reads one execution's recorded output (return-marker
// truth — survives mixed-length record aliasing; absent ⟹ the
// return never ran).
func (h *Host) OutputFor(ctx context.Context, tenant, op, key string) ([]byte, bool, error) {
	return readMarker(ctx, h.pool, flowStepID(tenant, op, key, returnSiteName))
}

// DriveFlow resumes one workflow through the facade wrapper
// (single outcome mapping — see flowRuntime; nil covers parked,
// held, completed, and recorded-terminal outcomes; BusyError and
// other turn errors propagate for the D worker to map).
func (h *Host) DriveFlow(ctx context.Context, tenant, id string) error {
	if h.flowrt == nil || h.flowstore == nil {
		return fmt.Errorf("execb: flow runtime not bound")
	}
	// F-01: the explicit tenant is the trusted turn identity
	// (row authority; step runners add the intake-resolved
	// principal). Refuse on ambient mismatch (confused deputy).
	var verr error
	if ctx, verr = tenantctx.VerifyInstall(ctx, tenant); verr != nil {
		return fmt.Errorf("execb: driveflow identity refused: %w", verr)
	}
	return (&flowRuntime{rt: h.flowrt, host: h}).Resume(ctx, tenant, id)
}

// WrappedRuntime exposes the facade wrapper for T1 delivery
// (ResumeWorker drives turns through the same mapping).
func (h *Host) WrappedRuntime() FlowRuntime {
	return &flowRuntime{rt: h.flowrt, host: h}
}

// DurableRuntimeForRiver exposes the wrapper as T1's delivery
// seam (production wiring: t1river.ResumeWorker{Runtime: ...}
// over a fenced client).
func (h *Host) DurableRuntimeForRiver() t1river.DurableRuntime {
	return &flowRuntime{rt: h.flowrt, host: h}
}

// recordHeld CASes a workflow to held + audits the reason
// (supervisory authority — mirrors runtime.hold; the operator
// redrives via AP1-OP, never auto-retried). Idempotent:
// already-held re-holds silently (same-state CAS succeeds,
// so concurrent holders converge instead of erroring).
func (h *Host) recordHeld(ctx context.Context, tenant, id, reason, detail string) error {
	casErr := h.flowstore.CompareAndSwapStatus(ctx, tenant, id, tdurable.FenceSupervisory,
		[]tdurable.Status{tdurable.StatusPending, tdurable.StatusRunning, tdurable.StatusWaiting, tdurable.StatusHeld},
		tdurable.StatusHeld)
	if casErr != nil {
		if errors.Is(casErr, tdurable.ErrTerminal) {
			return nil // already terminal underneath us: truth stands
		}
		return casErr
	}
	if h.flowaudit != nil {
		_ = h.flowaudit.Append(ctx, audit.Event{Tenant: tenant, Actor: "flow-facade",
			Action: "flow." + reason, Outcome: "held", At: time.Now().UTC(),
			Object: id, Details: map[string]string{"detail": detail}})
	}
	return nil
}

// recordTerminal CASes a workflow to failed + audits the reason
// (supervisory authority — the turn holds no generation here;
// mirrors runtime.hold's shape).
func (h *Host) recordTerminal(ctx context.Context, tenant, id, reason, detail string) error {
	casErr := h.flowstore.CompareAndSwapStatus(ctx, tenant, id, tdurable.FenceSupervisory,
		[]tdurable.Status{tdurable.StatusPending, tdurable.StatusRunning, tdurable.StatusWaiting},
		tdurable.StatusFailed)
	if casErr != nil {
		if errors.Is(casErr, tdurable.ErrTerminal) {
			return nil // already terminal underneath us: truth stands
		}
		return casErr
	}
	if h.flowaudit != nil {
		_ = h.flowaudit.Append(ctx, audit.Event{Tenant: tenant, Actor: "flow-facade",
			Action: "flow." + reason, Outcome: "failed", At: time.Now().UTC(),
			Object: id, Details: map[string]string{"detail": detail}})
	}
	return nil
}

// FlowWorker executes Flow turns (miniapp.flow kind): intake
// gates (Start-only ingress, fingerprint, §20.7 version hold),
// CreateWorkflow-if-absent-converge (durable ID = intake key),
// DriveFlow, disposition mapping (nil → ack; Held → snooze;
// BusyError/transient → River redelivery).
type FlowWorker struct {
	river.WorkerDefaults[execa.FlowArgs]
	host *Host
	pool *pgxpool.Pool
}

// NewFlowWorker builds the worker (flow runtime must already be
// bound — turns cannot drive without the engine).
func NewFlowWorker(host *Host, pool *pgxpool.Pool) (*FlowWorker, error) {
	if host == nil || pool == nil {
		return nil, fmt.Errorf("execb: host and pool required")
	}
	if host.flowrt == nil || host.flowstore == nil {
		return nil, fmt.Errorf("execb: flow runtime not bound (BindFlowRuntime first)")
	}
	return &FlowWorker{host: host, pool: pool}, nil
}

// Work executes one Flow turn for the River job.
func (w *FlowWorker) Work(ctx context.Context, job *river.Job[execa.FlowArgs]) error {
	args := job.Args
	var fp, initiatedBy string
	var pinned int
	err := w.pool.QueryRow(ctx, `SELECT fingerprint, initiated_by, callee_version FROM miniapp_job_intake
WHERE tenant_id = $1 AND operation = $2 AND logical_key = $3`,
		args.Tenant, args.Operation, args.Key).Scan(&fp, &initiatedBy, &pinned)
	if err != nil {
		return river.JobCancel(fmt.Errorf("execb: no intake for %s/%s (Start-only ingress)", args.Operation, args.Key))
	}
	if fp != args.Fingerprint {
		return river.JobCancel(fmt.Errorf("execb: fingerprint mismatch for %s/%s (forgery or bug)", args.Operation, args.Key))
	}
	// F-01: trusted identity AFTER the intake gate (args.Tenant
	// anchored to a real intake row, not merely claimed).
	ctx = installWorkerIdentity(ctx, args.Tenant, initiatedBy)
	versions, ok := w.host.flowVersions[args.Operation]
	if !ok || len(versions) == 0 {
		return river.JobCancel(fmt.Errorf("execb: no flow bound for %q", args.Operation))
	}
	b, ok := versions[pinned]
	if !ok {
		// §20.7 hold: pinned version not bound HERE (another
		// deploy may serve — snooze, never route to latest;
		// the facade re-checks per step for direct drives).
		return river.JobSnooze(VersionHoldSnooze)
	}
	if _, err := b.decode(args.Input); err != nil {
		return river.JobCancel(fmt.Errorf("execb: flow input undecodable: %w", err))
	}
	// Durable-ID bounds (checkName would refuse inside Create —
	// fail terminal here with the engine reason, never a poison
	// redrive: overlong keys/inputs are deterministic bugs).
	if len(args.Key) > tdurable.MaxIDLen {
		return river.JobCancel(fmt.Errorf("execb: flow key %d bytes exceeds durable %d", len(args.Key), tdurable.MaxIDLen))
	}
	if len(args.Input) > tdurable.MaxInputBytes {
		return river.JobCancel(fmt.Errorf("execb: flow input %d bytes exceeds durable %d", len(args.Input), tdurable.MaxInputBytes))
	}
	// Create-if-absent-converge (durable ID = intake key; kind =
	// operation). ErrExists ⟹ redelivery/resume — proceed.
	if cerr := w.host.flowrt.Create(ctx, args.Tenant, args.Operation, args.Key, args.Input); cerr != nil {
		if !isExists(cerr) {
			return cerr // transient (unknown kind is a wiring bug — loud, retried, then discarded visibly)
		}
	}
	if err := w.host.DriveFlow(ctx, args.Tenant, args.Key); err != nil {
		var held *fx.HeldError
		if errors.As(err, &held) {
			return river.JobSnooze(JobSnooze)
		}
		return err // BusyError/transient → River redelivery
	}
	return nil
}

// isExists reports durable/pool duplicate creation (ErrExists
// from PGStore; string fallback for wrapped forms).
func isExists(err error) bool {
	if errors.Is(err, tdurable.ErrExists) {
		return true
	}
	return strings.Contains(err.Error(), "exists")
}

// EnqueueResumeFor builds the durable Config.EnqueueResume closure
// over client: enqueues a T1 durable-resume job (NOT a FlowArgs —
// wakes are T1 delivery; starts are facade delivery; the kind
// split keeps exactly one worker per role). The tenant stamps
// from the WORKFLOW ROW (trusted store read, never caller input).
// InsertSignal stays committed if the enqueue fails (loud error;
// the sweep converges the wake later).
func (h *Host) EnqueueResumeFor(client *river.Client[pgx.Tx]) func(ctx context.Context, tenant, id string) error {
	return func(ctx context.Context, tenant, id string) error {
		if h.flowstore == nil {
			return fmt.Errorf("execb: flow runtime not bound")
		}
		wf, err := h.flowstore.GetWorkflow(ctx, tenant, id)
		if err != nil {
			return err
		}
		if wf.Tenant != tenant {
			return fmt.Errorf("execb: resume tenant mismatch (row %q, caller %q)", wf.Tenant, tenant)
		}
		_, err = client.Insert(ctx, &t1river.ResumeArgs{
			TenantArgs: t1river.TenantArgs{TenantID: tenant},
			WorkflowID: id,
		}, &river.InsertOpts{
			Queue:      QueueResumes,
			UniqueOpts: resumeUniqueOpts(),
		})
		return err
	}
}
