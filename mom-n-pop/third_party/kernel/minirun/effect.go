package minirun

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
)

// EffectSpec describes one effectful operation: its stable journal
// identity (minirun alias — Miniapp-visible without a journal
// import), the authorization question guarding it, the actor for the
// audit trail, and the K6 hold for this execution.
type EffectSpec struct {
	Op    Key
	Perm  authz.Permission
	Actor string
	// Lease arms the operation's K6 claim (must be positive).
	// Another worker may adopt past its expiry and finish the
	// attempt (adopt-and-decide); the winner renews while it runs.
	Lease time.Duration
}

// EffectFailedError reports a terminal FAILED outcome with the
// recorded evidence attached.
type EffectFailedError struct {
	Evidence string
}

func (e *EffectFailedError) Error() string {
	return fmt.Sprintf("kernel: effect failed: %s", e.Evidence)
}

// EffectUnknownError reports a quarantined UNKNOWN outcome. The
// caller must reconcile (journal.Resolve), never blindly retry.
type EffectUnknownError struct {
	Evidence string
}

func (e *EffectUnknownError) Error() string {
	return fmt.Sprintf("kernel: effect outcome unknown (reconcile, do not retry blindly): %s", e.Evidence)
}

// opClaimKey renders an effect op as its K6 fence key (same identity
// strings, K6 table — the binding RU-R4 makes atomic).
func opClaimKey(op Key) idempotency.Key {
	return idempotency.Key{Tenant: op.Tenant, Namespace: op.Namespace, Key: op.Key}
}

// DoEffect executes one effectful operation through the full safety
// stack, in order: (1) pre-claim validation + K3 authorization —
// denied effects journal nothing (audit records the denial);
// (2) K6 fenced claim of the op key (first winner holds generation
// 1; duplicates adopt past expiry); (3) K5 open/begin — an
// already-terminal operation replays its outcome instead of
// re-executing; (4) the caller's attempt under a fenced attempt
// context (fence verified before the provider call; renewal covers
// the run; fence loss aborts WITHOUT deciding); (5) K5 decide;
// (6) K8 receipt; (7) K4 audit.
//
// attempt runs the provider call and returns the journal outcome it
// observed (CONFIRMED, FAILED, or UNKNOWN) plus evidence. Provider
// HTTP goes through the attempt context's instrumented client
// (idempotency-key injection, live fence enforcement, call
// counting). A non-nil error forces FAILED with the error text as
// evidence. attempt MUST be honest about ambiguity:
// timed-out-after-send is UNKNOWN, never FAILED. Misclassification
// here is the one thing the Kernel cannot detect — userland provider
// adapters own that judgment and its contract tests.
//
// Revocation between winner-start and decide IS re-checked at the
// decide boundary: recordDecision re-verifies the entry policy
// (s.Authz here) before the atomic bundle runs, so a principal
// revoked mid-execution records nothing (the op stays ATTEMPTING for
// an authorized redrive; the denial is audited as effect.denied).
// Residual window, stated plainly: a revocation landing between that
// re-check and the bundle commit is not caught (check-then-act — the
// same accepted scope as the entry check; only durable cancellation
// demands in-tx authorization, and it is STOPPED — see
// plans/evidence/wu-bc/k3-tx-gap.md).
//
// Deadline ownership, stated plainly: the CALLER's ctx bounds every
// wait below (claim, attempt, decide, receipt). DoEffect imposes no
// timeout of its own — a caller passing Background gets unbounded
// waits, which wedge the run on a sick store instead of failing it.
// Batch/tick handlers must thread the provided HandlerCtx (it carries
// the item/tick bound); standalone callers must supply their own
// deadline. Tested by wedged-claim-bounded (batch claim bound) and
// the keyless-redrive handler threading (item bound honored).
func DoEffect(ctx context.Context, s *Stores, spec EffectSpec, attempt AttemptFunc) error {
	if attempt == nil {
		return fmt.Errorf("kernel: effect attempt func required")
	}
	if s.Authz == nil {
		return fmt.Errorf("kernel: effect requires an authz policy (explicit DenyAll if unconfigured)")
	}
	if spec.Actor == "" {
		return fmt.Errorf("kernel: effect actor required (unattributed effects never claim)")
	}
	if err := spec.Op.Validate(); err != nil {
		return err
	}
	if spec.Lease <= 0 {
		return fmt.Errorf("kernel: effect lease must be positive")
	}
	if err := authz.Check(ctx, s.Authz, spec.Perm); err != nil {
		return denyEffect(ctx, s, spec, err)
	}
	kkey := opClaimKey(spec.Op)
	held, kout, err := s.Idempotency.Claim(ctx, kkey, spec.Lease)
	if err != nil {
		return err
	}
	if !held {
		return doEffectUnheld(ctx, s, spec, s.Authz, attempt, kkey)
	}
	return doEffectOwned(ctx, s, spec, s.Authz, attempt, kkey, kout)
}

// doEffectOwned runs the winner body under an already-held K6 fence:
// K5 open (idempotent — returns the current row), terminal replay,
// fenced attempt, atomic decide. Shared by the fresh-claim path and
// the adopted-PENDING/NoEffect path (BUG-C) — never forked: both
// callers hold a live fenced claim (kout) and proceed identically
// from Open. policy is the entry authorization, re-verified at the
// decide boundary (DoEffect passes s.Authz; adoption passes through
// the caller's explicit policy).
func doEffectOwned(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attempt AttemptFunc, kkey idempotency.Key, kout idempotency.Outcome) error {
	eff, err := s.Journal.Open(ctx, spec.Op)
	if err != nil {
		return err
	}
	switch eff.State {
	case journal.StateConfirmed:
		return nil // replay: already done, no re-execution
	case journal.StateFailed:
		return &EffectFailedError{Evidence: "previously failed (retry via journal.Retry with no-effect evidence)"}
	case journal.StateUnknown:
		return &EffectUnknownError{Evidence: "previously quarantined (resolve via journal.Resolve)"}
	case journal.StateAttempting:
		// Fresh K6 claim but K5 already attempting (crashed winner
		// whose lease lapsed before its K5 row was visible):
		// adopt-and-decide under our own new fence.
		return AdoptAndDecideOwned(ctx, s, spec, policy, eff.Attempts, kout, attempt)
	case journal.StatePending:
		// proceed below
	default:
		return fmt.Errorf("kernel: effect in unknown state %q", eff.State)
	}
	att, err := s.Journal.BeginAttempt(ctx, spec.Op)
	if err != nil {
		return err
	}
	fence := idempotency.NewFence(s.Idempotency, kkey, kout.Generation)
	if err := fence.Check(ctx); err != nil {
		return fmt.Errorf("kernel: effect fenced before provider call: %w", err)
	}
	leaseCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := startRenewal(s.Idempotency, kkey, kout.Generation, spec.Lease, cancel)
	defer r.Stop()
	actx := newAttemptCtx(leaseCtx, fence, idempotency.ProviderKey(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key), kout.LeaseUntil)
	outcome, evidence, err := attempt(*actx)
	if err != nil {
		outcome, evidence = journal.StateFailed, err.Error()
	}
	switch outcome {
	case journal.StateConfirmed, journal.StateFailed, journal.StateUnknown:
	default:
		r.Stop()
		return quarantineAbandoned(ctx, s, spec, policy, att.Number, outcome, kout.Generation, len(actx.Calls()))
	}
	r.Stop()
	if r.Lost() {
		return idempotency.ErrFenced
	}
	// Ancestor fence loss (e.g. the item/tick renewal failed while
	// OUR renewal stayed healthy): the attempt's error is
	// fence-caused, yet our generation still matches (renewal
	// failure is not adoption) — deciding here would journal a
	// fence artifact as an op outcome (FAILED poisons the op: resume
	// reports "previously failed" instead of adopting, and the
	// executor discards our outcome anyway). A canceled ancestor
	// means our execution fence is gone: stand down without
	// deciding (adopt-and-decide resumes past expiry; provider keys
	// dedupe the re-fire). DeadlineExceeded keeps deciding (timeout
	// semantics: known outcomes recorded; the runner maps the
	// timeout separately) — only Canceled stands down.
	if errors.Is(ctx.Err(), context.Canceled) {
		return idempotency.ErrFenced
	}
	// No separate final-Renew: the bundle re-verifies the fence
	// inside the atomic step (strictly stronger than a pre-write
	// Renew, which the tx subsumes).
	if err := recordDecision(ctx, s, spec, policy, att.Number, outcome, evidence, kout.Generation, len(actx.Calls())); err != nil {
		if errors.Is(err, idempotency.ErrFenced) {
			return mapKnownState(ctx, s, spec)
		}
		if errors.Is(err, journal.ErrFenced) {
			return mapKnownState(ctx, s, spec)
		}
		var badTx *journal.ErrBadTransition
		if errors.As(err, &badTx) {
			return mapKnownState(ctx, s, spec)
		}
		return err
	}
	return mapOutcome(outcome, evidence)
}

// doEffectUnheld handles a duplicate arrival (K6 already claimed):
// terminal K5 replays its outcome; ATTEMPTING adopts and decides;
// PENDING means the winner hasn't opened K5 yet (duplicate in
// flight — report, never fork). policy is the entry authorization
// re-verified at the decide boundary (DoEffect passes s.Authz).
func doEffectUnheld(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attempt AttemptFunc, kkey idempotency.Key) error {
	eff, err := s.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		if errors.Is(err, journal.ErrNoEffect) {
			return adoptPendingOrInProgress(ctx, s, spec, policy, attempt, kkey)
		}
		return err
	}
	switch eff.State {
	case journal.StateConfirmed:
		return nil
	case journal.StateFailed:
		return &EffectFailedError{Evidence: "previously failed (retry via journal.Retry with no-effect evidence)"}
	case journal.StateUnknown:
		return &EffectUnknownError{Evidence: "previously quarantined (resolve via journal.Resolve)"}
	case journal.StateAttempting:
		return AdoptAndDecide(ctx, s, spec, policy, eff.Attempts, attempt)
	case journal.StatePending:
		// BUG-C safety gate (mandate condition 1): adopt PENDING
		// only with proof nothing ever executed. Nonzero attempts
		// on a PENDING row is unexpected (Begin flips state
		// atomically with the append on both backends) — fail
		// closed as in-progress (redriveable signal, current
		// behavior for that shape) rather than risking a second
		// execution of an already-begun attempt.
		if eff.Attempts != 0 {
			return &EffectInProgressError{Op: spec.Op}
		}
		return adoptPendingOrInProgress(ctx, s, spec, policy, attempt, kkey)
	default:
		return fmt.Errorf("kernel: effect in unknown state %q", eff.State)
	}
}

// adoptPendingOrInProgress reaps a never-started op (BUG-C): PENDING
// journal (or missing row) with an expired K6 adopts and proceeds as
// winner through the shared doEffectOwned body. Safe by Attempts:0
// (Begin never ran, so the attempt fn never executed — adoption
// cannot double-fire; there is nothing to duplicate). A live lease
// keeps EffectInProgressError (genuine in-flight winner — never
// steal a live owner); decided rows replay; a vanished K6 row
// re-claims fresh. Concurrent adopters serialize in Adopt (exactly
// one wins; losers see the winner's live lease → InProgress).
func adoptPendingOrInProgress(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attempt AttemptFunc, kkey idempotency.Key) error {
	out, err := s.Idempotency.Adopt(ctx, kkey, spec.Lease)
	switch {
	case err == nil:
		return doEffectOwned(ctx, s, spec, policy, attempt, kkey, out)
	case errors.Is(err, idempotency.ErrAlreadyDecided):
		return mapKnownState(ctx, s, spec)
	case errors.Is(err, idempotency.ErrLeaseHeld):
		return &EffectInProgressError{Op: spec.Op}
	case errors.Is(err, idempotency.ErrNoClaim):
		held, fresh, err := s.Idempotency.Claim(ctx, kkey, spec.Lease)
		if err != nil {
			return err
		}
		if !held {
			return doEffectUnheld(ctx, s, spec, policy, attempt, kkey)
		}
		return doEffectOwned(ctx, s, spec, policy, attempt, kkey, fresh)
	default:
		return err
	}
}

// AdoptAndDecide takes over a stale execution and decides it: K6
// Adopt (expiry-gated, single-winner), then the outcome func runs
// under the new fence (renewal-covered, fence-loss aborts WITHOUT
// deciding), then K5 Decide + receipt + audit. RU-R4's ResumeEffect
// wraps this with authorization; RU-R4's tx bundle makes the
// verify+decide atomic (here they are separate steps — the race
// RU-R4 closes, proven by its pause-between test).
//
// Already-decided K6 claims read back their K5 outcome (never
// re-fire); live leases refuse (duplicate in flight); unknown K6
// keys claim fresh (legacy rows predate fencing).
//
// policy is the entry authorization, re-verified at the decide
// boundary (DoEffect passes s.Authz; DoResume/ResumeEffect pass
// their explicit fresh policy). A nil policy fails fast — adoption
// without an authorizer never starts.
func AdoptAndDecide(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attemptNum int, outcomeFn AttemptFunc) error {
	if policy == nil {
		return fmt.Errorf("kernel: adopt-and-decide requires an authz policy (explicit DenyAll if unconfigured)")
	}
	kkey := opClaimKey(spec.Op)
	out, err := s.Idempotency.Adopt(ctx, kkey, spec.Lease)
	switch {
	case err == nil:
		// adopted below
	case errors.Is(err, idempotency.ErrAlreadyDecided):
		return mapKnownState(ctx, s, spec)
	case errors.Is(err, idempotency.ErrLeaseHeld):
		return &EffectInProgressError{Op: spec.Op}
	case errors.Is(err, idempotency.ErrNoClaim):
		held, fresh, err := s.Idempotency.Claim(ctx, kkey, spec.Lease)
		if err != nil {
			return err
		}
		if !held {
			return doEffectUnheld(ctx, s, spec, policy, outcomeFn, kkey)
		}
		out = fresh
	default:
		return err
	}
	return AdoptAndDecideOwned(ctx, s, spec, policy, attemptNum, out, outcomeFn)
}

// AdoptAndDecideOwned runs the decide half under an already-held
// fence (freshly adopted or freshly claimed over a stale K5 row).
func AdoptAndDecideOwned(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attemptNum int, lease idempotency.Outcome, outcomeFn AttemptFunc) error {
	kkey := opClaimKey(spec.Op)
	fence := idempotency.NewFence(s.Idempotency, kkey, lease.Generation)
	// Adopted but unaudited: fail before deciding (the lease
	// expires and a later duplicate resumes — never execute
	// without the adoption record).
	if aerr := emit(ctx, s, spec.Op.Tenant, spec.Actor, "effect.adopted", "ok", map[string]string{
		"op": spec.Op.Key, "generation": fmt.Sprintf("%d", lease.Generation),
	}); aerr != nil {
		return aerr
	}
	leaseCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := startRenewal(s.Idempotency, kkey, lease.Generation, spec.Lease, cancel)
	defer r.Stop()
	actx := newAttemptCtx(leaseCtx, fence, idempotency.ProviderKey(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key), lease.LeaseUntil)
	outcome, evidence, err := outcomeFn(*actx)
	if err != nil {
		outcome, evidence = journal.StateFailed, err.Error()
	}
	switch outcome {
	case journal.StateConfirmed, journal.StateFailed, journal.StateUnknown:
	default:
		r.Stop()
		return quarantineAbandoned(ctx, s, spec, policy, attemptNum, outcome, lease.Generation, len(actx.Calls()))
	}
	r.Stop()
	if r.Lost() {
		return idempotency.ErrFenced
	}
	// Ancestor fence loss: same stand-down rule as the winner path
	// above (a canceled ancestor means our execution fence is gone
	// — decide nothing; adopt-and-decide resumes past expiry).
	if errors.Is(ctx.Err(), context.Canceled) {
		return idempotency.ErrFenced
	}
	if err := recordDecision(ctx, s, spec, policy, attemptNum, outcome, evidence, lease.Generation, len(actx.Calls())); err != nil {
		if errors.Is(err, idempotency.ErrFenced) {
			return mapKnownState(ctx, s, spec)
		}
		if errors.Is(err, journal.ErrFenced) {
			return mapKnownState(ctx, s, spec)
		}
		var badTx *journal.ErrBadTransition
		if errors.As(err, &badTx) {
			return mapKnownState(ctx, s, spec)
		}
		return err
	}
	return mapOutcome(outcome, evidence)
}

// quarantineAbandoned decides a caller-bug attempt as UNKNOWN (M10):
// invalid attempt outcomes quarantine with evidence naming the bug,
// never wedge in ATTEMPTING. Best-effort bundle write; the bug error
// is authoritative either way (a lost race means someone else
// decided — also not wedged; a store outage redrives past expiry).
// RU-C4 extension (shared helper, never forked): evidence failures
// join the bug error (never fork outcome merge).
func quarantineAbandoned(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attemptNum int, outcome string, fenceGen int64, calls int) error {
	bugErr := fmt.Errorf("kernel: attempt returned non-terminal outcome %q (caller bug — quarantined as UNKNOWN)", outcome)
	if recordErr := recordDecision(ctx, s, spec, policy, attemptNum, journal.StateUnknown, bugErr.Error(), fenceGen, calls); recordErr != nil {
		return errors.Join(bugErr, wrapErr("quarantine-record", recordErr))
	}
	return bugErr
}

// EffectInProgressError reports a duplicate arrival while another
// worker owns the execution (live fence elsewhere). Redrivable: the
// caller retries later and the run replays or adopts — never a
// poisoned operation, never silent double-execution.
type EffectInProgressError struct {
	Op Key
}

func (e *EffectInProgressError) Error() string {
	return fmt.Sprintf("kernel: effect %s/%s/%s already in progress (duplicate in flight)",
		e.Op.Tenant, e.Op.Namespace, e.Op.Key)
}

// mapOutcome maps a decided outcome to the typed return (shared by
// winner, adopter, and reconciler paths — never fork it).
func mapOutcome(outcome, evidence string) error {
	switch outcome {
	case journal.StateConfirmed:
		return nil
	case journal.StateFailed:
		return &EffectFailedError{Evidence: evidence}
	default:
		return &EffectUnknownError{Evidence: evidence}
	}
}

// mapKnownState replays the current K5 outcome after losing a race
// (the winner's decision stands; the loser reads it). A still-open
// attempt (double transition under us) reports in-progress —
// retryable by the caller's redrive, never wedged.
func mapKnownState(ctx context.Context, s *Stores, spec EffectSpec) error {
	eff, err := s.Journal.Lookup(ctx, spec.Op)
	if err != nil {
		return err
	}
	switch eff.State {
	case journal.StateConfirmed:
		return nil
	case journal.StateFailed:
		return &EffectFailedError{Evidence: "decided concurrently (retry via journal.Retry with no-effect evidence)"}
	case journal.StateUnknown:
		return &EffectUnknownError{Evidence: "decided concurrently (resolve via journal.Resolve)"}
	case journal.StateAttempting, journal.StatePending:
		return &EffectInProgressError{Op: spec.Op}
	default:
		return fmt.Errorf("kernel: effect in unknown state %q", eff.State)
	}
}

// EffectDigest pins the canonical receipt/audit digest: hex sha256
// over uvarint length-prefixed fields in fixed order
// tenant→namespace→op→attempt→outcome→evidence (never
// separator-joined bytes — framing ambiguity cannot alias distinct
// inputs). Exported: both atomic deciders (memory + pgstore tx)
// share this one definition, and adapters verify receipts against
// it — never a second encoder.
func EffectDigest(op Key, attempt int, outcome, evidence string) string {
	fields := []string{op.Tenant, op.Namespace, op.Key, strconv.Itoa(attempt), outcome, evidence}
	var b []byte
	var tmp [binary.MaxVarintLen64]byte
	for _, f := range fields {
		n := binary.PutUvarint(tmp[:], uint64(len(f)))
		b = append(b, tmp[:n]...)
		b = append(b, f...)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// recordDecision appends the K8 receipt + K4 audit for a decided
// attempt and maps the outcome to the typed return. calls is the
// instrumented provider-call count (audit evidence, not control).
// policy is the entry authorization, re-verified FIRST: a principal
// revoked mid-execution records nothing (denial audited as
// effect.denied, op left for an authorized redrive). The write goes
// through the atomic bundle (fence re-verified inside — the closure-1
// binding); a missing bundle fails loudly, never silently non-atomic.
// The receipt carries actor + content digest; the audit event
// cross-links it (same digest) with object/correlation/provenance.
//
// Recording runs detached from the caller (mirror of tick.go
// recordCtx — BUG-A): the outcome is already known when we get
// here; a fired caller deadline must abort the PROVIDER call, never
// the bookkeeping write (a tick MaxDuration that kills an in-flight
// DecideAtomic wedges the op in ATTEMPTING with the outcome lost,
// violating the "known outcomes recorded" timeout semantics above).
// Bounded (30s, same bound as the tick record path): a dead store
// still fails loudly instead of hanging the winner. Safety is
// unchanged: known-fenced workers stand down before reaching here,
// revocation still denies via the re-check, and the bundle still
// re-verifies the fence generation in-tx — a detached write from a
// stale worker commits nothing (ErrFenced → mapKnownState).
func recordDecision(ctx context.Context, s *Stores, spec EffectSpec, policy authz.Policy, attemptNum int, outcome, evidence string, fenceGen int64, calls int) error {
	if s.Atomic == nil {
		return fmt.Errorf("kernel: no atomic decider configured (build Stores via OpenStores/MemoryStores/pgstore assembly)")
	}
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer recordCancel()
	if err := authz.Check(recordCtx, policy, spec.Perm); err != nil {
		return denyEffect(recordCtx, s, spec, err)
	}
	obj := idempotency.ProviderKey(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key)
	if err := s.Atomic.DecideAtomic(recordCtx, AtomicDecision{
		Op: spec.Op, Attempt: attemptNum, Outcome: outcome, Evidence: evidence,
		FenceGeneration: fenceGen, Actor: spec.Actor,
		AuditDetails: map[string]string{"op": spec.Op.Key, "outcome": outcome,
			"http_calls": fmt.Sprintf("%d", calls)},
		Audit: AuditRef{
			Object:      obj,
			Correlation: idempotency.Join(spec.Op.Tenant, spec.Op.Namespace, spec.Op.Key, "attempt-"+strconv.Itoa(attemptNum)),
			Provenance:  "kernel/minirun",
		},
	}); err != nil {
		return err
	}
	return mapOutcome(outcome, evidence)
}
