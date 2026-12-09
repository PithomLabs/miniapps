package durable

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
)

const (
	// DefaultMaxAttempts bounds redelivery loops when a definition omits it.
	DefaultMaxAttempts = 25
	// MaxInputBytes caps workflow input payloads (row bloat is a DoS vector).
	MaxInputBytes = 1 << 20
	// MaxIDLen bounds workflow IDs (fits K8 key composition with margin).
	MaxIDLen = 128
	// MaxStepNameLen bounds step names (fits K8 key composition).
	MaxStepNameLen = 64
	// MaxKindLen bounds definition names (fits K8 key composition).
	MaxKindLen = 128
)

// StepOut is a step's verdict: proceed (Result recorded), or park.
type StepOut struct {
	Park   *Park
	Result []byte
}

// Park declares a wait: exactly one of SignalChannel or TimerAt must be set.
// Signal waits resolve via Signal(); timer waits resolve via the sweep when
// due. OR-waits are deliberately unsupported (winner semantics need a design
// of their own — a step needing both models them as two waits).
// Wait targets must be deterministic per step: the same channel on every
// attempt. Channel switching across retries breaks crash recovery (a signal
// consumed for one channel is never redelivered to another) and can strand
// the workflow; relative TimerAt recomputation is fine (stored deadline wins).
type Park struct {
	SignalChannel string
	TimerAt       time.Time
}

// StepCtx is a step's execution context. Prior maps completed step names to
// their recorded results (populated from history at attempt start plus steps
// completed during this attempt). EffectKey derives the worker's K6 key.
type StepCtx struct {
	Ctx        context.Context
	Tenant     string
	WorkflowID string
	Kind       string
	Version    string
	Step       string
	Attempt    int
	Prior      map[string][]byte
}

// EffectKey derives K6 keys for worker effects: per (workflow, step), so
// redelivered attempts naturally dedupe worker side effects.
// Length-prefix framing (not a bare join): workflow IDs and step names
// may both contain separators, so "a/b"+"c" must never alias "a"+"b/c".
// Worst case 3+1+128+1+2+1+64 fits MaxKeyLen with room. Never equal to
// the pre-F1 legacy "wf/step" join for the same input (safe direction:
// a forgotten legacy row could only cause a re-fire, never a skip).
func (c StepCtx) EffectKey() idempotency.Key {
	wf, st := c.WorkflowID, c.Step
	return idempotency.Key{Tenant: c.Tenant, Namespace: c.Kind,
		Key: fmt.Sprintf("%d:%s/%d:%s", len(wf), wf, len(st), st)}
}

// Step is one named sequential unit of work.
type Step struct {
	Name string
	Run  func(StepCtx) (StepOut, error)
}

// Definition is a versioned workflow program.
type Definition struct {
	Name        string
	Version     string
	Steps       []Step
	MaxAttempts int
}

// Define validates and builds a Definition (zero MaxAttempts takes the default).
func Define(name, version string, maxAttempts int, steps ...Step) (Definition, error) {
	if err := checkName("kind", name, MaxKindLen); err != nil {
		return Definition{}, err
	}
	if strings.TrimSpace(version) == "" {
		return Definition{}, fmt.Errorf("durable: version required")
	}
	if len(steps) == 0 {
		return Definition{}, fmt.Errorf("durable: at least one step required")
	}
	seen := map[string]bool{}
	for _, s := range steps {
		if err := checkName("step", s.Name, MaxStepNameLen); err != nil {
			return Definition{}, err
		}
		if s.Run == nil {
			return Definition{}, fmt.Errorf("durable: step %q has no Run func", s.Name)
		}
		if seen[s.Name] {
			return Definition{}, fmt.Errorf("durable: duplicate step %q", s.Name)
		}
		seen[s.Name] = true
	}
	if maxAttempts < 0 {
		return Definition{}, fmt.Errorf("durable: MaxAttempts must be >= 0")
	}
	if maxAttempts == 0 {
		maxAttempts = DefaultMaxAttempts
	}
	return Definition{Name: name, Version: version, Steps: steps, MaxAttempts: maxAttempts}, nil
}

func checkName(what, v string, max int) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("durable: %s required", what)
	}
	if len(v) > max || strings.ContainsRune(v, 0) {
		return fmt.Errorf("durable: %s malformed", what)
	}
	return nil
}

// Config wires a Runtime. All fields required (fail fast at construction).
type Config struct {
	Store Store
	// Claims MUST be shared by every Runtime in the deployment: fence
	// generations are only unique within one K6 authority, and
	// split-brain claims stores admit duplicate execution (colliding
	// generations install the same fence). Separate stores per test
	// are fine; separate stores per process in production is not.
	Claims   idempotency.Store
	Audit    audit.Sink
	Receipts receipts.Store
	// ClaimTTL bounds one execution attempt; redelivery after errors waits
	// for expiry (adopt), so size it to the longest step, not the workflow.
	ClaimTTL time.Duration
	// Clock overrides wall-clock reads (nil means time.Now). Tests inject
	// the same fake clock the claims store uses, so lease expiry is
	// deterministic; production leaves it nil.
	Clock func() time.Time
	// EnqueueResume wakes a workflow (host wires river.Enqueue; tests fake it).
	EnqueueResume func(ctx context.Context, tenant, id string) error
}

// Runtime executes durable workflows: state machine over Store, fenced by
// K6 attempt claims, evidenced via K4 audit + K8 receipts.
type Runtime struct {
	store    Store
	claims   idempotency.Store
	audit    audit.Sink
	receipts receipts.Store
	ttl      time.Duration
	now      func() time.Time
	enqueue  func(ctx context.Context, tenant, id string) error
	mu       sync.RWMutex
	defs     map[string]Definition
}

// NewRuntime validates its config: nil stores/sinks or non-positive TTL fail.
func NewRuntime(cfg Config) (*Runtime, error) {
	if cfg.Store == nil || cfg.Claims == nil || cfg.Audit == nil || cfg.Receipts == nil {
		return nil, fmt.Errorf("durable: store, claims, audit, and receipts are all required")
	}
	if cfg.ClaimTTL <= 0 {
		return nil, fmt.Errorf("durable: ClaimTTL must be positive")
	}
	if cfg.EnqueueResume == nil {
		return nil, fmt.Errorf("durable: EnqueueResume required (signals must wake)")
	}
	now := cfg.Clock
	if now == nil {
		now = time.Now
	}
	return &Runtime{store: cfg.Store, claims: cfg.Claims, audit: cfg.Audit,
		receipts: cfg.Receipts, ttl: cfg.ClaimTTL, now: now, enqueue: cfg.EnqueueResume,
		defs: map[string]Definition{}}, nil
}

// Register adds a definition version. Duplicate names fail: exactly one
// live version per kind (deploy skew across processes resolves via HELD).
func (r *Runtime) Register(d Definition) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.defs[d.Name]; ok {
		return fmt.Errorf("durable: duplicate definition %q", d.Name)
	}
	r.defs[d.Name] = d
	return nil
}

func (r *Runtime) definition(kind string) (Definition, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.defs[kind]
	return d, ok
}

// BusyError reports a live attempt elsewhere: back off and retry (River
// callers map it to a snooze). Never terminal, never silent.
type BusyError struct {
	RetryAfter time.Duration
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("durable: attempt in flight, retry after %s", e.RetryAfter)
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// auditEvent appends lifecycle narrative. Best-effort BY DOCTRINE (R25):
// K4 audit is narrative, not safety evidence — an outage must not halt
// execution (a fail-closed audit would also orphan Create rows: the
// workflow would exist but the caller told it failed). Precision note
// (review fix): cross-detection via K8 receipts covers STEP-COMPLETION
// events only (each has a receipt twin); lifecycle events without
// receipt twins (create/park/hold/cancel/fail, including cancel actor
// and reason) are narrative-only and an outage loses them silently by
// design. Nothing consumes cancel attribution today; if that changes,
// persist it durably first. Pinned by TestEvidence_AuditBestEffort;
// revisit only with a doctrine-level decision, never a drive-by fix.
func (r *Runtime) auditEvent(ctx context.Context, tenant, actor, action, outcome, id, kind, version string) {
	_ = r.audit.Append(ctx, audit.Event{
		Tenant: tenant, Actor: actor, Action: action, Outcome: outcome,
		Object: id, Details: map[string]string{"kind": kind, "version": version},
		At:     r.now().UTC(),
		Digest: digest("audit", tenant, actor, action, outcome, id, kind, version),
	})
}

// Create starts a pending workflow. The kind must be registered (its live
// version stamps the row); the caller owns tenant authentication.
func (r *Runtime) Create(ctx context.Context, tenant, kind, id string, input []byte) error {
	if err := checkName("tenant", tenant, MaxIDLen); err != nil {
		return err
	}
	if err := checkName("workflow id", id, MaxIDLen); err != nil {
		return err
	}
	if len(input) > MaxInputBytes {
		return fmt.Errorf("durable: input exceeds %d bytes", MaxInputBytes)
	}
	def, ok := r.definition(kind)
	if !ok {
		return fmt.Errorf("durable: unknown kind %q", kind)
	}
	err := r.store.CreateWorkflow(ctx, Workflow{
		ID: id, Tenant: tenant, Kind: kind, Version: def.Version,
		Status: StatusPending, Input: append([]byte(nil), input...),
	})
	if err != nil {
		return err
	}
	r.auditEvent(ctx, tenant, "durable-runtime", "workflow.create", "ok", id, kind, def.Version)
	return nil
}

// beforeInstallFence is the F1 test seam: when non-nil it runs after a
// successful K6 Claim/Adopt and before the durable fence installation,
// letting tests pause the turn mid-handoff and drive a competing turn
// (adopt + install a newer generation) deterministically. Production
// leaves it nil. Follows the kernel beforeDecide precedent.
var beforeInstallFence func()

// Resume executes one attempt from the checkpoint. Nil means the turn is
// over (terminal, parked, held, skipped, or failed-terminally); non-nil
// errors mean retry me (step error, busy, or infrastructure).
//
// Ownership (F1): the K6 claim/adopt only elects a candidate. The
// linearization point for durable-write ownership is the successful
// fence installation that follows it — the turn performs no business
// execution or durable mutation before InstallFence succeeds. Every
// subsequent mutation verifies the installed generation atomically;
// a stale generation fails ErrStaleTurn, which maps to BusyError
// (retryable backoff — silent success would strand the workflow).
// Renewal is liveness only (keeps long turns from spuriously losing
// the lease); safety never depends on it.
func (r *Runtime) Resume(ctx context.Context, tenant, id string) error {
	w, err := r.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return err
	}
	if w.Status.Terminal() {
		return nil
	}
	if w.Status == StatusHeld {
		return nil
	}
	def, ok := r.definition(w.Kind)
	if !ok {
		return r.hold(ctx, w, "unknown kind")
	}
	if w.Version != def.Version {
		return r.hold(ctx, w, "version skew")
	}
	key := idempotency.Key{Tenant: tenant, Namespace: "durable/" + w.Kind, Key: id}
	held, out, err := r.claims.Claim(ctx, key, r.ttl)
	if err != nil {
		return fmt.Errorf("durable: claim: %w", err)
	}
	gen := out.Generation
	if !held {
		if out.Completed || out.Failed {
			return nil
		}
		if out.LeaseUntil.After(r.now()) {
			return &BusyError{RetryAfter: r.busyBackoff(out.LeaseUntil)}
		}
		adopted, err := r.claims.Adopt(ctx, key, r.ttl)
		if err != nil {
			if errors.Is(err, idempotency.ErrAlreadyDecided) {
				return nil
			}
			return &BusyError{RetryAfter: time.Minute}
		}
		gen = adopted.Generation
	}
	// Linearization point: install our generation before ANY execution
	// or mutation. Another turn's newer install (or a supervisory bump)
	// makes ours stale → back off and redeliver, never proceed.
	if beforeInstallFence != nil {
		beforeInstallFence()
	}
	if err := r.store.InstallFence(ctx, tenant, id, gen); err != nil {
		if errors.Is(err, ErrStaleTurn) {
			return &BusyError{RetryAfter: r.staleBackoff()}
		}
		return err
	}
	// Fence installed: heal evidence gaps before new work. Reconcile
	// failures burn no attempt (infra, not execution).
	if err := r.reconcileReceipts(ctx, tenant, w); err != nil {
		return err
	}
	n, err := r.store.IncrementAttempts(ctx, tenant, id, gen)
	if err != nil {
		if errors.Is(err, ErrStaleTurn) {
			return &BusyError{RetryAfter: r.staleBackoff()}
		}
		return err
	}
	if n > def.MaxAttempts {
		if cerr := r.store.CompareAndSwapStatus(ctx, tenant, id, gen,
			[]Status{StatusPending, StatusRunning, StatusWaiting}, StatusFailed); cerr != nil {
			if errors.Is(cerr, ErrTerminal) {
				return nil // canceled underneath us: cancel won, our verdict is moot
			}
			if errors.Is(cerr, ErrStaleTurn) {
				return &BusyError{RetryAfter: r.staleBackoff()}
			}
			return cerr
		}
		// Advisory: the workflow is terminal, and Resume short-circuits
		// terminals before touching claims — a failed marker cannot
		// resurrect or duplicate anything.
		_ = r.claims.Fail(ctx, key, "attempts exhausted")
		r.auditEvent(ctx, tenant, "durable-runtime", "workflow.failed", "exhausted", id, w.Kind, w.Version)
		return nil
	}
	prior, err := r.priorResults(ctx, tenant, id)
	if err != nil {
		return err
	}
	for idx := w.NextStep; idx < len(def.Steps); idx++ {
		live, err := r.store.GetWorkflow(ctx, tenant, id)
		if err != nil {
			return err
		}
		if live.Status != StatusRunning && live.Status != StatusPending && live.Status != StatusWaiting {
			return nil // canceled/held/failed underneath us: stand down
		}
		// Liveness renewal (NOT safety — the fence owns that): keep a
		// long turn from spuriously losing its lease mid-flight. A
		// mismatch means another turn already adopted; fast-fail to
		// backoff instead of wasting work the fence would reject.
		if err := r.claims.Renew(ctx, key, gen, r.ttl); err != nil {
			if errors.Is(err, idempotency.ErrFenced) {
				return &BusyError{RetryAfter: r.staleBackoff()}
			}
			if errors.Is(err, idempotency.ErrAlreadyDecided) {
				return nil // decided beneath us (terminal markers): turn over
			}
			return fmt.Errorf("durable: renew: %w", err)
		}
		step := def.Steps[idx]
		sctx := StepCtx{Ctx: ctx, Tenant: tenant, WorkflowID: id, Kind: w.Kind,
			Version: w.Version, Step: step.Name, Attempt: n, Prior: prior}
		sout, err := step.Run(sctx)
		if err != nil {
			r.auditEvent(ctx, tenant, "durable-runtime", "step.error", step.Name, id, w.Kind, w.Version)
			return fmt.Errorf("durable: step %q: %w", step.Name, err)
		}
		if sout.Park != nil {
			if err := checkPark(sout.Park); err != nil {
				return err
			}
			var timerAt *time.Time
			if sout.Park.SignalChannel == "" {
				timerAt = &sout.Park.TimerAt
			}
			payload, arrived, err := r.store.ParkWait(ctx, tenant, id, gen, sout.Park.SignalChannel, timerAt)
			if err != nil {
				if errors.Is(err, ErrTerminal) {
					return nil // canceled underneath us mid-step: stand down silently
				}
				if errors.Is(err, ErrStaleTurn) {
					return &BusyError{RetryAfter: r.staleBackoff()}
				}
				return err
			}
			if !arrived {
				// Crash recovery (RTD6): a previous attempt may have
				// consumed for THIS step but died before checkpointing.
				// Pointer equality scopes the redelivery (NextStep is
				// monotonic, so an older wait's consumption can never
				// match); timer parks skip (no signal involved).
				if sout.Park.SignalChannel != "" {
					rp, rstep, found, rerr := r.store.LastConsumedSignal(ctx, tenant, id, sout.Park.SignalChannel)
					if rerr != nil {
						return rerr
					}
					if found && rstep == idx {
						r.auditEvent(ctx, tenant, "durable-runtime", "step.recovered", step.Name, id, w.Kind, w.Version)
						if err := r.completeStep(ctx, tenant, id, gen, idx, step.Name, rp, n, w); err != nil {
							return err
						}
						prior[step.Name] = rp
						continue
					}
				}
				r.auditEvent(ctx, tenant, "durable-runtime", "workflow.parked", step.Name, id, w.Kind, w.Version)
				return nil
			}
			// Wait already satisfied (signal present or timer due):
			// complete the step with the payload and keep going.
			if err := r.completeStep(ctx, tenant, id, gen, idx, step.Name, payload, n, w); err != nil {
				return err
			}
			prior[step.Name] = payload
			continue
		}
		if err := r.completeStep(ctx, tenant, id, gen, idx, step.Name, sout.Result, n, w); err != nil {
			return err
		}
		prior[step.Name] = sout.Result
	}
	if err := r.store.CompareAndSwapStatus(ctx, tenant, id, gen,
		[]Status{StatusPending, StatusRunning, StatusWaiting}, StatusCompleted); err != nil {
		if errors.Is(err, ErrTerminal) {
			return nil // canceled underneath us: stand down, never resurrect
		}
		if errors.Is(err, ErrStaleTurn) {
			return &BusyError{RetryAfter: r.staleBackoff()}
		}
		return err
	}
	// Advisory, as above: terminal short-circuit dominates.
	_ = r.claims.Complete(ctx, key, []byte(`{"status":"completed"}`))
	r.auditEvent(ctx, tenant, "durable-runtime", "workflow.completed", "ok", id, w.Kind, w.Version)
	return nil
}

func (r *Runtime) busyBackoff(until time.Time) time.Duration {
	d := until.Sub(r.now()) + 5*time.Second
	if d < time.Second {
		d = time.Second
	}
	if d > r.ttl {
		d = r.ttl
	}
	return d
}

// staleBackoff bounds redelivery delay after losing a fence race. No
// lease timestamp is known (the other turn's lease is opaque), so use
// one TTL, capped like the adopt-race path: long enough for a live
// owner to progress, short enough that a dead owner's lease expiry is
// picked up promptly on redelivery (which then adopts newer).
func (r *Runtime) staleBackoff() time.Duration {
	if r.ttl < time.Minute {
		return r.ttl
	}
	return time.Minute
}

func (r *Runtime) hold(ctx context.Context, w Workflow, reason string) error {
	// Supervisory: hold runs pre-claim (no generation to offer).
	if err := r.store.CompareAndSwapStatus(ctx, w.Tenant, w.ID, FenceSupervisory,
		[]Status{StatusPending, StatusRunning, StatusWaiting}, StatusHeld); err != nil {
		if errors.Is(err, ErrTerminal) {
			return nil // canceled underneath us: cancel won, hold is moot
		}
		return err
	}
	r.auditEvent(ctx, w.Tenant, "durable-runtime", "workflow.held", reason, w.ID, w.Kind, w.Version)
	return nil
}

func (r *Runtime) completeStep(ctx context.Context, tenant, id string, gen int64, idx int, name string, result []byte, attempt int, w Workflow) error {
	rec := StepRecord{WorkflowID: id, Name: name, Status: "completed", Result: result, Attempts: attempt}
	if err := r.store.Checkpoint(ctx, tenant, id, gen, idx+1, idx, StatusRunning, rec); err != nil {
		if errors.Is(err, ErrTerminal) {
			return nil // canceled underneath us mid-step: stand down silently
		}
		if errors.Is(err, ErrStaleTurn) {
			return &BusyError{RetryAfter: r.staleBackoff()}
		}
		return err
	}
	// Receipts fail closed (R25): the checkpoint committed, so a failed
	// append leaves a gap the next turn's reconcile prologue heals; the
	// turn errors so River redelivers instead of silently advancing.
	key, receipt := stepReceipt(tenant, w, name, attempt, r.now().UTC())
	if err := r.receipts.Append(ctx, key, receipt); err != nil {
		return fmt.Errorf("durable: receipt %s/%s attempt %d: %w", id, name, attempt, err)
	}
	return nil
}

// stepReceipt builds the K8 receipt for one completed step. Live
// completions and reconcile backfills share it (no drift): same key
// shape, same digest inputs. at is completion time (now for live,
// the step row's UpdatedAt for backfill).
func stepReceipt(tenant string, w Workflow, name string, attempt int, at time.Time) (receipts.Key, receipts.Receipt) {
	key := receipts.Key{Tenant: tenant, Namespace: "durable/" + w.ID, Op: w.Kind + "/" + name, Attempt: attempt}
	return key, receipts.Receipt{
		Outcome: "step-completed", At: at.UTC(), Actor: "durable-runtime",
		Evidence: map[string]string{"workflow": w.ID, "step": name},
		Digest:   digest("receipt", tenant, key.Namespace, key.Op, "step-completed"),
	}
}

// reconcileReceipts backfills step-completion receipts missing from K8
// (crash between Checkpoint commit and receipt append). Content is
// recomputed from the step row, so backfills match live receipts
// except At (the row's completion time, not now). Blind append (no
// List: receipts carry no attempt, so reads cannot address them);
// ErrDuplicateReceipt reads as healed — the receipt is present (this
// turn's own earlier pass or a racing turn). Other errors fail the
// turn: the evidence plane is down, and without it the turn cannot
// prove its work (fail closed, R25). Runs every turn; MVP cost,
// documented.
func (r *Runtime) reconcileReceipts(ctx context.Context, tenant string, w Workflow) error {
	steps, err := r.store.ListSteps(ctx, tenant, w.ID)
	if err != nil {
		return err
	}
	for _, s := range steps {
		if s.Status != "completed" {
			continue
		}
		if s.Attempts < 1 {
			return fmt.Errorf("durable: corrupt step row %s/%s (attempts %d)", w.ID, s.Name, s.Attempts)
		}
		key, receipt := stepReceipt(tenant, w, s.Name, s.Attempts, s.UpdatedAt)
		if err := r.receipts.Append(ctx, key, receipt); err != nil {
			if errors.Is(err, receipts.ErrDuplicateReceipt) {
				continue // present: healed already
			}
			return fmt.Errorf("durable: reconcile append %s/%s: %w", w.ID, s.Name, err)
		}
	}
	return nil
}

func (r *Runtime) priorResults(ctx context.Context, tenant, id string) (map[string][]byte, error) {
	rows, err := r.store.ListSteps(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	prior := map[string][]byte{}
	for _, s := range rows {
		if s.Status == "completed" {
			prior[s.Name] = s.Result
		}
	}
	return prior, nil
}

func checkPark(p *Park) error {
	if p == nil {
		return nil
	}
	hasChan, hasTimer := p.SignalChannel != "", !p.TimerAt.IsZero()
	if hasChan == hasTimer {
		return fmt.Errorf("durable: park needs exactly one of channel or timer")
	}
	return nil
}

// Signal records payload on channel and enqueues a wakeup. Signals to
// terminal workflows fail loudly (stale trigger or caller bug — never a
// silent drop). The row persists before enqueue; the sweep backstops a
// lost wakeup (grace-bounded, fencing keeps double-wakes safe).
func (r *Runtime) Signal(ctx context.Context, tenant, id, channel string, payload []byte) error {
	if strings.TrimSpace(channel) == "" {
		return fmt.Errorf("durable: channel required")
	}
	w, err := r.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return err
	}
	if w.Status.Terminal() {
		return fmt.Errorf("durable: signal to terminal workflow %q", id)
	}
	if err := r.store.InsertSignal(ctx, tenant, SignalRecord{WorkflowID: id, Channel: channel, Payload: payload}); err != nil {
		return err
	}
	return r.enqueue(ctx, tenant, id)
}

// Cancel transitions to canceled from any non-terminal state (idempotent on
// terminal states). In-flight attempts observe it at their next step
// boundary and stand down.
func (r *Runtime) Cancel(ctx context.Context, tenant, id, actor string) error {
	w, err := r.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return err
	}
	if w.Status.Terminal() {
		return nil
	}
	// Supervisory: cancel always wins. In-flight turns observe it via
	// the atomic terminal guards every mutation keeps, plus the per-loop
	// status re-check.
	if err := r.store.CompareAndSwapStatus(ctx, tenant, id, FenceSupervisory,
		[]Status{StatusPending, StatusRunning, StatusWaiting, StatusHeld}, StatusCanceled); err != nil {
		return err
	}
	r.auditEvent(ctx, tenant, actor, "workflow.canceled", "ok", id, w.Kind, w.Version)
	return nil
}

// AdoptVersion re-arms a held workflow under a reviewed version. Only from
// held; the operator re-triggers execution afterwards via a normal trigger.
// Compatibility gate (F-minor-10): the target version must be registered
// here, the in-flight pointer must land inside its steps, and every
// completed step name must exist in it — otherwise adoption would
// re-hold immediately, skip remaining work, or orphan recorded results.
// Violations fail ErrVersionIncompatible with the row untouched (held).
// Residual, by design: step REORDERING across versions stays human-
// reviewed (step rows carry no index); the "reviewed version" contract
// covers it.
func (r *Runtime) AdoptVersion(ctx context.Context, tenant, id, version, actor string) error {
	if strings.TrimSpace(version) == "" {
		return fmt.Errorf("durable: version required")
	}
	w, err := r.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return err
	}
	def, ok := r.definition(w.Kind)
	if !ok || def.Version != version {
		return fmt.Errorf("%w: version %q is not the registered %q for kind %q",
			ErrVersionIncompatible, version, def.Version, w.Kind)
	}
	if w.NextStep < 0 || w.NextStep >= len(def.Steps) {
		return fmt.Errorf("%w: pointer %d outside %d steps of %q",
			ErrVersionIncompatible, w.NextStep, len(def.Steps), version)
	}
	steps, err := r.store.ListSteps(ctx, tenant, id)
	if err != nil {
		return err
	}
	names := map[string]bool{}
	for _, s := range def.Steps {
		names[s.Name] = true
	}
	for _, s := range steps {
		if s.Status == "completed" && !names[s.Name] {
			return fmt.Errorf("%w: completed step %q missing from %q",
				ErrVersionIncompatible, s.Name, version)
		}
	}
	if err := r.store.AdoptVersion(ctx, tenant, id, version); err != nil {
		return err
	}
	w, err = r.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return err
	}
	r.auditEvent(ctx, tenant, actor, "workflow.adopted", version, id, w.Kind, w.Version)
	return nil
}

// DueWakeups lists workflows due for timer/signal wakeup (sweep input).
func (r *Runtime) DueWakeups(ctx context.Context, now time.Time, limit int) ([]Workflow, error) {
	return r.store.DueWakeups(ctx, now, SignalGracePeriod, limit)
}

// StuckWorkflows lists RUNNING workflows untouched since olderThan
// (recovery-sweep input; the sweep confirms driverlessness before
// redriving — staleness alone never redrives).
func (r *Runtime) StuckWorkflows(ctx context.Context, olderThan time.Time, limit int) ([]Workflow, error) {
	return r.store.StuckWorkflows(ctx, olderThan, limit)
}

// SignalGracePeriod bounds sweep backstop lag: signals older than this with
// no wakeup get re-triggered (fencing keeps double-wakes safe).
const SignalGracePeriod = 5 * time.Minute
