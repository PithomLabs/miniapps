package fx

// v3 Effect driver (ADR-0021, plan AP1-B1): site→EffectID binding,
// Uses allowlist, per-attempt authorization (authz-tx), K7-bounded
// provider retries, UNKNOWN reconcile-or-hold, and terminal replay.
// Composed ENTIRELY over frozen minirun/K5–K8/K7 + providerkit
// patterns; the driver owns v3 wiring and NOTHING else.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/kernel/retry"
	"github.com/PithomLabs/miniapp-studio/runtime/internal/tenantctx"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/sdk/policy"
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// RetryableError wraps a definite-not-applied failure the adapter
// asserts is safe to retry (e.g. 429/503 with idempotent semantics).
// Definite failures WITHOUT this wrapper are terminal. This wrapper
// is the retryability channel (v3 has no separate flag — see ADR).
type RetryableError struct {
	Err error
}

func (e *RetryableError) Error() string { return "fx: retryable: " + e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

// HeldError reports parked work: denied authorization, unresolvable
// UNKNOWN, or exhausted reconciliation. The driver/worker must park
// (snooze/redrive), never blind-retry. Evidence explains why.
type HeldError struct {
	Reason   string
	Evidence string
}

func (e *HeldError) Error() string { return "fx: held: " + e.Reason }

// IsHeld reports held outcomes (driver parks; operator may redrive).
func IsHeld(err error) bool {
	var h *HeldError
	return errors.As(err, &h)
}

// FailedError reports a terminal definite failure with evidence.
type FailedError struct {
	Evidence string
}

func (e *FailedError) Error() string { return "fx: effect failed: " + e.Evidence }

// DefaultRetryPolicy is the provisional engine K7 policy (decided
// here under B1 scope; flagged for owner visibility like all
// engine numerics): 4 total attempts, 1s→2s→4s backoff, 30s cap,
// no deadline (the caller's ctx bounds the run), deterministic
// (jitter 0 — seeded jitter is an AP1-B refinement).
func DefaultRetryPolicy() retry.Policy {
	return retry.Policy{MaxAttempts: 4, InitialBackoff: time.Second, Multiplier: 2, MaxBackoff: 30 * time.Second}
}

// Driver executes logical effects. Stores/Authz are the frozen
// kernel authorities; Pool backs the authz-tx + grant store;
// Grants is the reference (or Miniapp-substitute, §20.12
// re-proven) TxPolicy; Pol is the R12-validated runtime profile
// (result bounds — single source, no shadow constants);
// Retry/Clock/Sleep tune the K7 loop (tests inject determinism).
type Driver struct {
	Stores *minirun.Stores
	Pool   *pgxpool.Pool
	Grants *GrantStore
	Pol    policy.Profile
	Retry  retry.Policy
	Clock  retry.Clock
	Sleep  retry.Sleeper
	Lease  time.Duration
	// capResp maps capability ID → deployed Resp wireschema
	// (F-04: bind-time truth for erased replay comparisons;
	// wire-up only — reads are turn-concurrent, writes never).
	capResp map[string]wireschema.Schema
}

// BindCapResp records one capability's deployed Resp shape
// (called by the host's BindCapability — the bind-time truth
// erased Execute calls compare replays against).
func (d *Driver) BindCapResp(id string, shape wireschema.Schema) {
	if d.capResp == nil {
		d.capResp = map[string]wireschema.Schema{}
	}
	d.capResp[id] = shape
}

// Call is one logical effect invocation (generic over the
// capability's request/response types).
type Call[Req, Resp any] struct {
	Tenant string
	Op     string // operation name (minirun namespace)
	Key    string // EffectID hex (ids.EffectID)
	Site   string
	Actor  string // executing principal
	Perm   authz.Permission
	Uses   []sdk.CapabilityRef
	Cap    sdk.Capability[Req, Resp]
	Req    Req
	Decl   sdk.CapabilityDeclaration // bound declaration (kind checked)
	// CapID names the bound capability (provenance for the
	// response envelope; empty in bare-driver tests).
	CapID string
}

// NewDriver validates wiring (fail-closed; no half driver).
func NewDriver(stores *minirun.Stores, pool *pgxpool.Pool, grants *GrantStore, prof policy.Profile, rpol retry.Policy) (*Driver, error) {
	if stores == nil || pool == nil || grants == nil {
		return nil, fmt.Errorf("fx: stores, pool, and grants required")
	}
	if err := prof.Validate(); err != nil {
		return nil, fmt.Errorf("fx: runtime policy: %w", err)
	}
	if err := rpol.Validate(); err != nil {
		return nil, fmt.Errorf("fx: retry policy: %w", err)
	}
	// Lease 5s (provisional engine default, decided here): renewal
	// (at ttl/3) covers genuine attempts of any length; after a
	// decision, renewal stops and redrives adopt past expiry.
	// Short leases accelerate crash recovery; fencing (not lease
	// length) is the safety mechanism, so short is safe.
	return &Driver{Stores: stores, Pool: pool, Grants: grants, Pol: prof, Retry: rpol,
		Clock: time.Now, Sleep: retry.Sleep, Lease: DefaultLeaseTTL,
		capResp: map[string]wireschema.Schema{}}, nil
}

// DefaultLeaseTTL is the provisional K6 lease for fx attempts (5s;
// renewal at ttl/3 covers genuine attempts; redrives adopt past
// expiry). execb's snooze MUST exceed it (guard-tested coupling).
const DefaultLeaseTTL = 5 * time.Second

// Execute runs the effect to a terminal-or-held outcome. Protocol
// (ADR-0021): Uses/kind checks → restore-if-denied-FAILED → ONE
// DoEffect whose attempt wrapper runs the INNER K7 loop (per-try
// authorization + provider tries + backoff) → classify → at most
// one inline reconcile step.
//
// Why the K7 loop lives INSIDE the attempt (not across DoEffect
// calls): the winner's K6 lease stays live after a FAILED decision
// (leases pace redrives BY DESIGN — a second immediate DoEffect
// hits EffectInProgressError, proven by test). Provider-level
// retries therefore share one journal attempt; journal-level
// retries happen only via restore redrive (denied→restored) or
// operator action. K7 bounds the inner tries; the outer flow is
// strictly bounded (one reconcile-driven extra attempt max).
func Execute[Req, Resp any](ctx context.Context, d *Driver, conn *Conn, call Call[Req, Resp]) (Resp, error) {
	var zero Resp
	if d == nil || conn == nil {
		return zero, fmt.Errorf("fx: driver and connection required")
	}
	// F-01: the Call carries the engine-resolved trusted tenant/
	// principal (intake/row authority). Verify + install BEFORE
	// any frozen-minirun call: minirun invokes the frozen
	// authz.Policy interface with this ctx, and interface checks
	// deny on absent identity. Ambient mismatch refuses (held,
	// never executed under a wrong tenant).
	if _, verr := tenantctx.VerifyInstall(ctx, call.Tenant); verr != nil {
		return zero, &HeldError{Reason: "entry identity refused", Evidence: verr.Error()}
	}
	ctx = tenantctx.Install(ctx, call.Tenant, call.Actor)
	if err := checkUses(call); err != nil {
		return zero, err
	}
	if err := checkDecl(call); err != nil {
		return zero, err
	}
	op := minirun.Key{Tenant: call.Tenant, Namespace: call.Op, Key: call.Key}
	spec := minirun.EffectSpec{Op: op, Perm: call.Perm, Actor: call.Actor, Lease: d.Lease}
	// Provider limits BEFORE any journal mutation (exhaustion
	// holds without touching lifecycle — see limits.go).
	releaseConc, herr := acquireLimits(ctx, d.Pool, call.Tenant, call.Decl.Limits)
	if herr != nil {
		return zero, herr
	}
	defer releaseConc(ctx)
	// Restore path: denied-FAILED journals re-open on redelivery
	// (fresh DoRetry policy check passes post-restore; still-
	// revoked stays held). Non-denied FAILED is terminal-stable
	// (operator redrive only — never auto-retried here).
	if rerr := d.restoreResume(ctx, spec); rerr != nil {
		var held *HeldError
		if errors.As(rerr, &held) {
			return zero, rerr
		}
		var failed *FailedError
		if errors.As(rerr, &failed) {
			return zero, rerr
		}
		return zero, rerr
	}
	attempt := func(minirun.AttemptCtx) (string, string, error) {
		_, outcome, evidence, err := d.runAttemptLoop(ctx, conn, call, op)
		return outcome, evidence, err
	}
	switch derr := minirun.DoEffect(ctx, d.Stores, spec, attempt); {
	case derr == nil:
		return d.recordedResponse[Resp](ctx, op) // fresh confirm or replay, uniform
	default:
		var unknown *minirun.EffectUnknownError
		if errors.As(derr, &unknown) {
			// Single reconcile step: Applied resolves (response
			// read uniformly below); anything else holds (carrying
			// the unknown evidence — retention holds stay
			// diagnosable, never silently generic).
			if rerr := d.reconcileOnce(ctx, conn, call, op, spec, unknown.Evidence); rerr != nil {
				return zero, rerr
			}
			return d.recordedResponse[Resp](ctx, op)
		}
		return zero, d.mapDoEffectError(derr)
	}
}

// mapDoEffectError classifies non-unknown DoEffect outcomes:
// denied→held, terminal-failed→Failed, entry-denied→held,
// in-progress→held-for-redelivery, anything else→caller decides.
func (d *Driver) mapDoEffectError(derr error) error {
	var failed *minirun.EffectFailedError
	if errors.As(derr, &failed) {
		if isDeniedEvidence(failed.Evidence) {
			return &HeldError{Reason: "authorization denied", Evidence: failed.Evidence}
		}
		return &FailedError{Evidence: failed.Evidence}
	}
	if errors.Is(derr, authz.ErrDenied) {
		return &HeldError{Reason: "entry authorization denied", Evidence: derr.Error()}
	}
	var inprog *minirun.EffectInProgressError
	if errors.As(derr, &inprog) {
		// Live K6 lease (possibly ours, moments ago): timed
		// redelivery ONLY — never spin, never bypass. Leases pace
		// redrives by kernel design; the worker snoozes past them.
		return &HeldError{Reason: "fence held; redrive past lease expiry", Evidence: derr.Error()}
	}
	return derr
}

// reconcileOnce runs one adapter reconcile for an UNKNOWN journal
// state. Applied resolves (caller reads the recorded response
// uniformly); NotApplied-with-safety resolves FAILED + DoRetry
// (journal re-opened) + Held for redelivery — the K6 lease from
// the UNKNOWN attempt is still live, so immediate re-attempt
// would hit InProgress; redelivery past lease expiry adopts and
// proceeds. Anything else holds.
func (d *Driver) reconcileOnce[Req, Resp any](ctx context.Context, conn *Conn, call Call[Req, Resp], op minirun.Key, spec minirun.EffectSpec, unknownEvidence string) error {
	eid := sdk.EffectID(call.Key)
	got, outcome, err := call.Cap.Reconcile(ctx, conn, call.Req, eid)
	if err != nil {
		return &HeldError{Reason: "reconcile failed",
			Evidence: "unknown: " + unknownEvidence + "; reconcile: " + err.Error()}
	}
	switch outcome {
	case sdk.OutcomeApplied:
		raw, merr := json.Marshal(got)
		if merr != nil || int64(len(raw)) > d.Pol.MaxResultBytes {
			return &HeldError{Reason: "reconciled response unrecordable", Evidence: "size/marshal"}
		}
		// F-04: frame like direct confirms (same replay rule).
		rshape, rerr := wireschema.OfValue(got)
		if rerr != nil {
			return &HeldError{Reason: "reconciled response unshapable", Evidence: rerr.Error()}
		}
		env, rerr := envelopeResponse(call.CapID, rshape, raw)
		if rerr != nil {
			return &HeldError{Reason: "reconciled response unframeable", Evidence: rerr.Error()}
		}
		if rerr := minirun.DoResolve(ctx, d.Stores, spec, d.Stores.Authz,
			journal.StateConfirmed, env); rerr != nil {
			return &HeldError{Reason: "resolve failed", Evidence: rerr.Error()}
		}
		_ = got
		return nil // resolved-confirmed; caller reads the recorded response
	case sdk.OutcomeNotApplied:
		// Safe re-attempt permitted (v3 §6.4: NotApplied with nil
		// error IS the safety assertion): resolve FAILED + DoRetry
		// NOW (journal-only, no lease interaction), then hold for
		// redelivery — the live K6 lease blocks immediate
		// re-attempt by design (leases pace redrives).
		if rerr := minirun.DoResolve(ctx, d.Stores, spec, d.Stores.Authz,
			journal.StateFailed, "reconciled-not-applied; safe to re-attempt"); rerr != nil {
			return &HeldError{Reason: "resolve failed", Evidence: rerr.Error()}
		}
		if _, rerr := minirun.DoRetry(ctx, d.Stores, spec, d.Stores.Authz,
			"fx: reconciled-not-applied"); rerr != nil {
			return &HeldError{Reason: "retry refused", Evidence: rerr.Error()}
		}
		return &HeldError{Reason: "reconciled-safe; awaiting redelivery past lease", Evidence: "journal re-opened; redrive re-attempts"}
	default:
		return &HeldError{Reason: "outcome unresolvable",
			Evidence: "unknown: " + unknownEvidence + "; adapter could not establish outcome; held for operator"}
	}
}

// recordedResponse reads the recorded response (uniform path for
// fresh confirms, replays, AND reconcile-resolves — DoEffect
// returns nil without invoking the wrapper on replay, so the
// wrapper's closure is NOT a valid response source). Resolve
// writes ResolvedEvidence on the EFFECT (attempt rows are
// immutable) — but the kernel never CLEARS it (frozen), so a
// Resolve-then-Retry-then-Decide sequence leaves STALE resolve
// evidence behind a newer decide. The latest attempt
// disambiguates: CONFIRMED-decided ⇒ its CloseEvidence is the
// response (written by our wrapper as response JSON); otherwise
// the confirm came via Resolve ⇒ ResolvedEvidence wins.
func (d *Driver) recordedResponse[Resp any](ctx context.Context, op minirun.Key) (Resp, error) {
	var zero Resp
	eff, err := d.Stores.Journal.Lookup(ctx, journalKey(op))
	if err != nil {
		return zero, fmt.Errorf("fx: confirmed without journal row: %w", err)
	}
	atts, aerr := d.Stores.Journal.Attempts(ctx, journalKey(op))
	if aerr != nil || len(atts) == 0 {
		return zero, fmt.Errorf("fx: confirmed without recorded response")
	}
	raw := eff.ResolvedEvidence
	if atts[len(atts)-1].State == journal.StateConfirmed {
		raw = atts[len(atts)-1].CloseEvidence
	}
	if raw == "" {
		return zero, fmt.Errorf("fx: confirmed without recorded response")
	}
	// F-04: framed responses compare recorded-vs-current Resp
	// shape BEFORE decoding (deploy skew holds — align or
	// migrate; never reinterpret). Legacy unframed responses
	// grandfather (pre-enforcement rows replay as before).
	// Current shape: the bound registry by envelope cap ID
	// (bind-time truth — covers type-erased engine calls);
	// unregistered falls back to this call's Resp type.
	if data, capID, schema, framed, uerr := unenvelopeResponse(raw); framed {
		if uerr != nil {
			return zero, fmt.Errorf("fx: recorded response frame corrupt: %w", uerr)
		}
		cur, registered := d.capResp[capID]
		if !registered {
			var derr error
			if cur, derr = wireschema.Of(reflect.TypeOf((*Resp)(nil)).Elem()); derr != nil {
				return zero, derr
			}
		}
		if ok, why := wireschema.Compatible(schema, cur); !ok {
			return zero, &HeldError{Reason: "response schema skew: " + why, Evidence: op.Key}
		}
		raw = string(data)
	}
	var out Resp
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return zero, fmt.Errorf("fx: recorded response undecodable: %w", err)
	}
	return out, nil
}

// runAttemptLoop executes the INNER K7 loop inside ONE journal
// attempt: per-try authorization + provider tries + backoff.
// Returns the final (respJSON, outcome, evidence) for DoEffect to
// journal. Denial stops immediately (revocation is not transient);
// UNKNOWN stops into reconcile-or-hold; terminal failures record;
// retryables continue within budget; exhaustion records the last
// try's evidence as terminal FAILED.
func (d *Driver) runAttemptLoop[Req, Resp any](ctx context.Context, conn *Conn, call Call[Req, Resp], op minirun.Key) (resp []byte, outcome, evidence string, err error) {
	var (
		finalResp     []byte
		finalOutcome  string
		finalEvidence string
		sentThisLoop  bool
	)
	// F-02 re-call gate (v3 §11): a previous try of THIS
	// sequence may have sent (pre-send authz row exists with no
	// covering NotApplied verdict — the crashed-OPEN shape).
	// Keyless re-entry refuses outright (reconcile-or-hold —
	// the Unknown decision below persists the prohibition
	// rationale, so later adoptions cannot forget it); finite
	// retention treats it as possibly-sent for the window
	// check. Fresh sequences (no row) proceed — the first send
	// is always allowed. In-loop retries need no re-gating:
	// try #2+ follows a definitive NotApplied verdict by
	// construction (only tryRetryable continues the loop).
	// Unreadable gate state fails closed (hold, never resend).
	mode := call.Decl.Idempotency.Mode
	rebid := false
	if mode == sdk.NoProviderIdempotency || isFiniteRetention(call.Decl) {
		gseq, gerr := d.nextAttemptSeq(ctx, op)
		if gerr != nil {
			return nil, journal.StateUnknown, "fx: re-call gate unreadable; held for redelivery", nil
		}
		prior, perr := d.Grants.PriorAttemptAuth(ctx, op.Tenant, op.Namespace, op.Key,
			gseq, call.Perm.Subject)
		if perr != nil {
			return nil, journal.StateUnknown, "fx: re-call gate unreadable; held for redelivery", nil
		}
		rebid = prior
		if mode == sdk.NoProviderIdempotency && rebid {
			return nil, journal.StateUnknown,
				"fx: keyless re-call refused (possible prior send, no safety evidence); reconcile-or-hold", nil
		}
	}
	_, loopErr := retry.Runner(ctx, d.Retry, d.Clock, d.Sleep, func(try int) (retry.Class, time.Duration, error) {
		_ = try
		// Retention gate (v3 §11.1): finite windows forbid
		// blind resends past expiry (reconcile-or-hold
		// instead — Ambiguous reuses that exact path).
		if held, why := d.retentionHold(ctx, op, call.Decl, sentThisLoop, rebid); held {
			finalOutcome, finalEvidence = journal.StateUnknown, why
			return retry.Ambiguous, 0, fmt.Errorf("fx: retention window elapsed")
		}
		r, o, e := d.oneProviderTry(ctx, conn, call, op)
		finalResp = r
		if !hasNoSendMarker(e) {
			sentThisLoop = true
		}
		switch o {
		case tryApplied:
			finalOutcome, finalEvidence = journal.StateConfirmed, string(r)
			return retry.Terminal, 0, nil
		case tryRetryable:
			finalOutcome, finalEvidence = journal.StateFailed, e
			return retry.Retryable, 0, fmt.Errorf("fx: retryable provider failure")
		case tryTerminal:
			finalOutcome, finalEvidence = journal.StateFailed, e
			return retry.Terminal, 0, nil
		default: // tryUnknown
			finalOutcome, finalEvidence = journal.StateUnknown, e
			return retry.Ambiguous, 0, fmt.Errorf("fx: ambiguous provider outcome")
		}
	})
	if loopErr == nil {
		return finalResp, finalOutcome, finalEvidence, nil
	}
	var amb *retry.AmbiguousError
	if errors.As(loopErr, &amb) {
		return finalResp, finalOutcome, finalEvidence, nil
	}
	if ctx.Err() != nil {
		// External cancel/deadline: propagate (DoEffect stands down
		// on Canceled without deciding; other ctx errors surface).
		return nil, "", "", loopErr
	}
	// Exhaustion / cap-refusal / K7-deadline: terminal FAILED with
	// the last try's evidence (a bound, not a verdict change).
	if finalOutcome == "" {
		finalOutcome, finalEvidence = journal.StateFailed, "k7 loop ended without recorded try: "+loopErr.Error()
	}
	if finalOutcome == journal.StateUnknown {
		return finalResp, journal.StateUnknown, finalEvidence, nil
	}
	return nil, journal.StateFailed, finalEvidence, nil
}

// noSendMarker tags evidence from tries that provably never sent
// (denied pre-send, authz infra failure). Retention accounting
// treats MARKED tries as send-free (exact) and all other decided
// tries as possibly-sent (conservative — panics mid-Call,
// transport ambiguity, and exhaustion all may have sent).
const noSendMarker = "provider_calls=0"

func hasNoSendMarker(evidence string) bool {
	return strings.Contains(evidence, noSendMarker)
}

// retentionHold enforces finite provider-dedup windows (v3 §11.1):
// past the conservative window (anchored at the earliest attempt
// isFiniteRetention reports a usable finite window (the only
// shape retentionHold constrains; NeverExpires trusts the
// provider contract, NotApplicable has no window to check).
func isFiniteRetention(decl sdk.CapabilityDeclaration) bool {
	ret := decl.Idempotency.Retention
	return ret.Kind == sdk.RetentionFinite && ret.Window > 0
}

// row — no later than the first outbound send), resends are
// forbidden (the provider may have forgotten the key) and the
// turn must reconcile-or-hold instead. NeverExpires (and
// non-applicable) decls skip entirely (zero overhead). Prior
// sends are decided attempts WITHOUT the no-send marker, plus
// in-loop sends, plus adopt re-entries (rebid: a previous try
// of this sequence reached pre-send — the crashed-OPEN shape —
// so the open attempt is possibly-sent even though undecided).
// All timestamps are database time (single clock — no
// caller/DB skew).
func (d *Driver) retentionHold(ctx context.Context, op minirun.Key, decl sdk.CapabilityDeclaration, sentThisLoop, rebid bool) (bool, string) {
	ret := decl.Idempotency.Retention
	if !isFiniteRetention(decl) {
		return false, ""
	}
	var first *time.Time
	var priors int
	// M-04: the no-send marker is the shared const (parameterized
	// — never re-typed; TestNoSendMarkerPinned guards drift).
	err := d.Pool.QueryRow(ctx, `SELECT MIN(created_at), count(*) FILTER (
WHERE state <> 'ATTEMPTING' AND close_evidence NOT LIKE $4)
FROM kernel_attempts WHERE tenant = $1 AND namespace = $2 AND op = $3`,
		op.Tenant, op.Namespace, op.Key, "%"+noSendMarker+"%").Scan(&first, &priors)
	if err != nil {
		// Unreadable window state fails CLOSED (hold for
		// redelivery — never resend what can't be verified).
		return true, "retention window unreadable; held for redelivery"
	}
	if first == nil {
		return false, "" // no history — nothing possibly forgotten
	}
	if priors == 0 && !sentThisLoop && !rebid {
		return false, "" // nothing possibly-sent yet — first send always allowed
	}
	var expired bool
	windowSecs := float64(ret.Window) / 1e9
	if err := d.Pool.QueryRow(ctx, `SELECT now() - $1::timestamptz > make_interval(secs => $2)`,
		first.UTC(), windowSecs).Scan(&expired); err != nil || !expired {
		return false, ""
	}
	return true, fmt.Sprintf("provider dedup window (%dns) elapsed since first send; reconcile-or-hold (never blind resend)",
		ret.Window)
}

type tryOutcome int

const (
	tryApplied tryOutcome = iota
	tryRetryable
	tryTerminal
	tryUnknown
)

// oneProviderTry authorizes + issues ONE provider call (never more).
// Adapter panics are recovered to tryUnknown (a crashing worker
// would poison-redeliver; held-with-evidence is strictly safer).
// Infra failures (authz store down) map to tryUnknown (held +
// redelivered — never terminal-failed on infrastructure).
func (d *Driver) oneProviderTry[Req, Resp any](ctx context.Context, conn *Conn, call Call[Req, Resp], op minirun.Key) (resp []byte, outcome tryOutcome, evidence string) {
	defer func() {
		if r := recover(); r != nil {
			resp, outcome, evidence = nil, tryUnknown, fmt.Sprintf("adapter panic: %v", r)
		}
	}()
	seq, serr := d.nextAttemptSeq(ctx, op)
	if serr != nil {
		// M-03: attempt identity unreadable — ambiguous, never
		// fabricated (a guessed seq would collide and mis-
		// attribute evidence).
		return nil, tryUnknown, fmt.Sprintf("attempt identity unreadable: %v; %s", serr, noSendMarker)
	}
	if _, aerr := AuthorizeAttempt(ctx, d.Pool, d.Grants, call.Perm, op.Tenant, op.Namespace, op.Key, seq); aerr != nil {
		if errors.Is(aerr, ErrAttemptDenied) {
			return nil, tryTerminal, fmt.Sprintf("denied: %v; %s", aerr, noSendMarker)
		}
		return nil, tryUnknown, fmt.Sprintf("authz infra: %v; %s", aerr, noSendMarker)
	}
	eid := sdk.EffectID(call.Key)
	got, cerr := call.Cap.Call(ctx, conn, call.Req, eid)
	if cerr != nil {
		switch call.Cap.Classify(cerr) {
		case sdk.OutcomeNotApplied:
			var re *RetryableError
			if errors.As(cerr, &re) {
				return nil, tryRetryable, fmt.Sprintf("not-applied: %v", cerr)
			}
			return nil, tryTerminal, fmt.Sprintf("not-applied: %v", cerr)
		case sdk.OutcomeApplied:
			// Adapter claims applied despite erroring: trust but
			// verify via reconcile (never record CONFIRMED on an
			// error return — the response is absent).
			return nil, tryUnknown, fmt.Sprintf("applied-claimed-on-error: %v", cerr)
		default: // Unknown or unspecified: reconcile-or-hold.
			return nil, tryUnknown, fmt.Sprintf("unknown: %v", cerr)
		}
	}
	raw, merr := json.Marshal(got)
	if merr != nil {
		return nil, tryUnknown, "response unserializable; outcome recorded-ambiguous"
	}
	if int64(len(raw)) > d.Pol.MaxResultBytes {
		return nil, tryUnknown,
			fmt.Sprintf("response %d bytes exceeds bound; outcome recorded-ambiguous", len(raw))
	}
	// F-04: frame the confirmed response (capability + value
	// shape) so redelivery replays compare before decoding.
	rshape, rerr := wireschema.OfValue(got)
	if rerr != nil {
		return nil, tryUnknown, fmt.Sprintf("response unshapable: %v; outcome recorded-ambiguous", rerr)
	}
	env, rerr := envelopeResponse(call.CapID, rshape, raw)
	if rerr != nil {
		return nil, tryUnknown, fmt.Sprintf("response envelope failed: %v; outcome recorded-ambiguous", rerr)
	}
	return []byte(env), tryApplied, ""
}

// nextAttemptSeq derives the authz sequence from journal depth.
// Adopt-path drift (see ADR-0021) is audit-visible and safety-free.
// nextAttemptSeq derives the B1 attempt identity from journal
// depth (M-03: a journal-read error PROPAGATES — never invent
// sequence 1, which would collide with an existing row and
// attribute a STALE grant version in evidence).
func (d *Driver) nextAttemptSeq(ctx context.Context, op minirun.Key) (int, error) {
	atts, err := d.Stores.Journal.Attempts(ctx, journalKey(op))
	if err != nil {
		// M-03 completion: ErrNoEffect is authoritative
		// EMPTY history (no attempts exist), not unavailable
		// history — seq 1 is the TRUE identity, not a
		// fabrication. Only genuine storage failures
		// propagate (the unreadable-identity hold).
		if errors.Is(err, journal.ErrNoEffect) {
			return 1, nil
		}
		return 0, err
	}
	return len(atts) + 1, nil
}

func journalKey(op minirun.Key) journal.Key {
	return journal.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key}
}

// restoreResume re-opens a denied-FAILED journal on redelivery
// (the restore path). DoRetry re-checks the policy FRESH: restored
// authority proceeds to a new DoEffect; still-revoked denies and
// the redelivery holds again. Non-denied FAILED is terminal-stable
// (returns FailedError — operator redrive only, never auto-retried
// here). Absent journals pass through (fresh work).
func (d *Driver) restoreResume(ctx context.Context, spec minirun.EffectSpec) error {
	eff, err := d.Stores.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		if errors.Is(err, journal.ErrNoEffect) {
			return nil // fresh work
		}
		return err
	}
	if eff.State != journal.StateFailed {
		return nil // CONFIRMED replays / UNKNOWN reconciles downstream
	}
	atts, err := d.Stores.Journal.Attempts(ctx, journalKey(spec.Op))
	if err != nil || len(atts) == 0 {
		return fmt.Errorf("fx: resume without attempt history")
	}
	last := atts[len(atts)-1]
	if !isDeniedEvidence(last.CloseEvidence) {
		return &FailedError{Evidence: last.CloseEvidence} // stable terminal
	}
	_, err = minirun.DoRetry(ctx, d.Stores, spec, d.Stores.Authz, "fx-restore: "+last.CloseEvidence)
	if err != nil {
		if errors.Is(err, authz.ErrDenied) {
			return &HeldError{Reason: "still revoked at restore", Evidence: err.Error()}
		}
		return err
	}
	return nil
}

// checkUses enforces the allowlist (v3 §11.4): every Effect names
// a declared capability, verified before any provider contact.
func checkUses[Req, Resp any](call Call[Req, Resp]) error {
	want := ""
	if call.Cap != nil {
		want = call.Cap.Ref().ID
	}
	for _, u := range call.Uses {
		if u.ID != "" && u.ID == want {
			return nil
		}
	}
	return fmt.Errorf("fx: capability %q not in Uses (fail-closed)", want)
}

// checkDecl enforces declaration binding: the capability must be
// bound with a mutating declaration (wrong-kind refused).
func checkDecl[Req, Resp any](call Call[Req, Resp]) error {
	if call.Decl.Kind != sdk.CapabilityMutatingEffect {
		return fmt.Errorf("fx: capability %q kind %d is not mutating (fail-closed)", call.Decl.Name, call.Decl.Kind)
	}
	if call.Decl.Name == "" {
		return fmt.Errorf("fx: capability declaration missing (fail-closed)")
	}
	return nil
}

func isDeniedEvidence(ev string) bool {
	return strings.HasPrefix(ev, "denied: ")
}

func isNotAppliedEvidence(ev string) bool {
	return strings.HasPrefix(ev, "not-applied: ")
}
