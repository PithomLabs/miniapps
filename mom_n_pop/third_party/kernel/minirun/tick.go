package minirun

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// TickPolicy bounds duplicate handling for one-shot ticks.
type TickPolicy struct {
	// Await caps how long a duplicate waits for the winner's
	// outcome before failing loudly. Zero means a single attempt:
	// duplicates of a live in-progress tick fail immediately (an
	// EXPIRED lease still adopts immediately — adoption is not
	// waiting).
	Await time.Duration
	// Lease is the winner's hold: it must be positive (fail closed
	// — unbounded claims never issue). The winner renews it
	// automatically while the handler runs; duplicates may adopt
	// past its expiry (crashed winners recover by rule, never by
	// raw SQL).
	Lease time.Duration
	// MaxDuration bounds HANDLER execution: it must be positive
	// (fail closed — unbounded handlers never run). The handler
	// context carries the earlier of the caller deadline and
	// now+MaxDuration; a handler still running past it cannot
	// complete (not even a non-cooperative one that ignores the
	// context) — the tick FAILS with a TickTimeoutError instead.
	// Await is duplicate-wait only; Lease is ownership only;
	// neither is an execution timeout. This field is.
	MaxDuration time.Duration
}

// TickTimeoutError reports a tick whose handler outran its
// MaxDuration (or the earlier caller deadline). The K6 claim FAILS
// terminally with this text (duplicates replay the failure, never
// re-execute); underlying K5 effects keep their own outcomes,
// including unresolved UNKNOWN.
type TickTimeoutError struct {
	Tick        string
	MaxDuration time.Duration
}

func (e *TickTimeoutError) Error() string {
	return fmt.Sprintf("kernel: tick %q exceeded its execution deadline (MaxDuration %s)", e.Tick, e.MaxDuration)
}

// Tick executes one scheduled one-shot under a stable identity:
// the first claim wins and runs fn; concurrent or redelivered
// duplicates read the winner's committed outcome instead of
// re-executing; duplicates past a crashed winner's lease expiry
// ADOPT the tick (single-winner) and run it themselves. fn's
// returned bytes are the durable result; a nil error with empty
// bytes is a valid (empty) result, while a non-nil error fails the
// tick terminally.
//
// actor attributes the audit trail (required — unattributed ticks
// never claim). tenant/namespace/tickID must be stable across
// redeliveries of the same logical tick (e.g. the cron fire time) —
// unstable IDs fork effects instead of deduping them, and no library
// can detect that; name them carefully.
//
// Fencing: the winner holds generation N of a K6 lease and renews it
// while fn runs. If renewal fails (adopted, or store outage), the
// run's context cancels (in-flight provider calls abort) and the
// winner stands down WITHOUT completing — no provider call lands
// after fence loss, and no outcome is recorded without provable
// ownership.
//
// Authorization (D1): tick.execute is evaluated BEFORE the K6 claim —
// a revoked or unauthorized caller is refused before claiming,
// working, or allocating anything, and the denial is audited
// (tick.denied). Adopting/re-claiming duplicates re-check before
// taking ownership (see awaitOrAdopt); decided replays are key-scoped
// reads and need no recheck (TickResult parity).
func Tick(ctx context.Context, s *Stores, tenant, namespace, tickID, actor string, pol TickPolicy, fn TickFunc) (result []byte, duplicate bool, err error) {
	key := idempotency.Key{Tenant: tenant, Namespace: namespace, Key: tickID}
	if err := key.Validate(); err != nil {
		return nil, false, err
	}
	if actor == "" {
		return nil, false, fmt.Errorf("kernel: tick actor required (unattributed ticks never claim)")
	}
	if pol.Lease <= 0 {
		return nil, false, fmt.Errorf("kernel: tick lease must be positive")
	}
	if pol.MaxDuration <= 0 {
		return nil, false, fmt.Errorf("kernel: tick MaxDuration must be positive")
	}
	if fn == nil {
		return nil, false, fmt.Errorf("kernel: tick handler required")
	}
	if err := authz.Check(ctx, s.Authz, TickPermission(actor, tenant, namespace, tickID)); err != nil {
		return nil, false, denyTick(ctx, s, tenant, actor, tickID, err)
	}
	// Lifecycle-gated claim: canceled ticks refuse before any K6
	// touch, and first claims create their lifecycle record in the
	// same bundle (cancel can never slip between check and claim).
	// Hand-built Stores without a bundle fail closed — never
	// cancel-blind execution.
	lc, err := lifecycleOf(s)
	if err != nil {
		return nil, false, err
	}
	ctl := TickControlKey{Tenant: tenant, Namespace: namespace, Tick: tickID}
	// Claims run caller-cancellable but wedge-bounded (batch-claim
	// parity): caller cancel aborts, a wedged store fails loudly at
	// the standard 30s margin instead of hanging the tick.
	claimCtx, claimCancel := context.WithTimeout(ctx, 30*time.Second)
	held, out, err := lc.ClaimTickGated(claimCtx, key, ctl, pol.Lease)
	claimCancel()
	if err != nil {
		var cancelled *TickCanceledError
		if errors.As(err, &cancelled) {
			return nil, true, err
		}
		return nil, false, fmt.Errorf("kernel: tick %q claim: %w", tickID, err)
	}
	if !held {
		return awaitOrAdopt(ctx, s, lc, key, ctl, out, tenant, actor, tickID, pol, fn)
	}
	return runWinner(ctx, s, lc, key, ctl, out.Generation, tenant, actor, tickID, pol, fn, "tick.started")
}

// runWinner runs fn as the holder of (key, generation): started
// audit, renewal loop, fenced completion. On fence loss the provider
// context cancels and NOTHING is recorded (stand down, loudly).
// Past the handler deadline nothing COMPLETES either (a late success
// is still a timeout — the tick FAILS terminally instead).
// Outcomes record through the lifecycle bundle (lifecycle-terminal
// + K6 decision + terminal audit atomically); a cancel that won the
// race refuses the record and surfaces TickCanceledError.
func runWinner(ctx context.Context, s *Stores, lc AtomicLifecycle, key idempotency.Key, ctl TickControlKey, generation int64, tenant, actor, tickID string, pol TickPolicy, fn TickFunc, startEvent string) ([]byte, bool, error) {
	if err := emit(ctx, s, tenant, actor, startEvent, "ok",
		map[string]string{"tick": tickID}); err != nil {
		return nil, false, err
	}
	// The handler deadline is the earlier of the caller deadline and
	// the policy bound (a caller cannot extend MaxDuration by passing
	// a longer context, and a short caller context still wins).
	deadline := time.Now().Add(pol.MaxDuration)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	leaseCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	r := startRenewal(s.Idempotency, key, generation, pol.Lease, cancel)
	defer r.Stop()
	tracker := &effectTracker{}
	result, err := fn(HandlerCtx{Context: leaseCtx, stores: s, effects: tracker})
	r.Stop()
	// Recording runs detached from the caller: a fired caller
	// deadline must not wedge the outcome write (the caller is gone
	// but duplicates still need the durable result). Bounded so a
	// dead store still fails loudly instead of hanging the winner.
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer recordCancel()
	if r.Lost() {
		// Evidence joins the operation error (neither is lost).
		if aerr := emit(recordCtx, s, tenant, actor, "tick.fenced", "fenced",
			map[string]string{"tick": tickID}); aerr != nil {
			return nil, false, errors.Join(idempotency.ErrFenced, aerr)
		}
		return nil, false, idempotency.ErrFenced
	}
	// Final synchronous ownership proof before the write (a stale
	// winner adopted between the last renewal tick and now must not
	// record — its generation already lost). Advisory pre-proof: the
	// bundle re-verifies lifecycle+K6 atomically (a cancel that won
	// underneath refuses there regardless of this proof).
	if err := s.Idempotency.Renew(recordCtx, key, generation, pol.Lease); err != nil {
		if aerr := emit(recordCtx, s, tenant, actor, "tick.fenced", "fenced",
			map[string]string{"tick": tickID}); aerr != nil {
			return nil, false, errors.Join(err, aerr)
		}
		return nil, false, err
	}
	// Deadline beats the handler's return: a success delivered past
	// the deadline is still a timeout (non-cooperative handlers that
	// ignore the context cannot complete late). Caller cancellation
	// (not deadline) flows to the normal fn-error path below.
	if errors.Is(leaseCtx.Err(), context.DeadlineExceeded) {
		timeout := &TickTimeoutError{Tick: tickID, MaxDuration: pol.MaxDuration}
		if rerr := lc.RecordTickOutcome(recordCtx, TickOutcomeRecord{
			Key: key, Ctl: ctl, Tenant: tenant, Actor: actor,
			Outcome: TickOutcomeTimeout, ErrText: timeout.Error(),
		}); rerr != nil {
			return nil, false, recordRefused(recordCtx, s, tenant, actor, tickID, timeout, rerr)
		}
		return nil, false, timeout
	}
	// Ordering (Row 18): a success return with an unconfirmed
	// DoEffect is a swallowed effect error — fail loudly instead of
	// completing past it.
	if err == nil {
		if pending := tracker.pending(); len(pending) > 0 {
			err = &UnconfirmedEffectError{Op: pending[0]}
		}
	}
	if err != nil {
		// Fencing/ownership outcomes stand down without recording
		// (F1 — same invariant as the batch mapping): a handler
		// reporting lost ownership (or an op in progress
		// elsewhere) certifies nothing — redrive adopts past
		// expiry. Normalized to ErrFenced (the tick-level
		// redriveable signal; op-scoped detail stays below). No
		// tick.fenced audit: the tick itself is not fenced (its
		// op is), and misleading durable state is forbidden.
		// Timeout arm above keeps precedence (deadline semantics
		// unchanged).
		var inProgress *EffectInProgressError
		if errors.Is(err, idempotency.ErrFenced) || errors.As(err, &inProgress) {
			return nil, false, idempotency.ErrFenced
		}
		if rerr := lc.RecordTickOutcome(recordCtx, TickOutcomeRecord{
			Key: key, Ctl: ctl, Tenant: tenant, Actor: actor,
			Outcome: TickOutcomeFailed, ErrText: err.Error(),
		}); rerr != nil {
			return nil, false, recordRefused(recordCtx, s, tenant, actor, tickID, err, rerr)
		}
		return nil, false, err
	}
	if rerr := lc.RecordTickOutcome(recordCtx, TickOutcomeRecord{
		Key: key, Ctl: ctl, Tenant: tenant, Actor: actor,
		Outcome: TickOutcomeCompleted, Result: result,
	}); rerr != nil {
		return nil, false, recordRefused(recordCtx, s, tenant, actor, tickID, nil, rerr)
	}
	return result, false, nil
}

// recordRefused maps a RecordTickOutcome refusal to the runWinner
// return. Fenced (a peer recorder won the race) audits tick.fenced
// and returns the fence loss raw (same arm as the final-Renew
// failure above — the peer's outcome is the durable truth).
// Every other refusal joins the handler outcome with the refusal
// (the outcome was NOT recorded — the refusal names the durable
// reason); a nil outcome (success path) returns the refusal raw.
func recordRefused(ctx context.Context, s *Stores, tenant, actor, tickID string, outcome, refusal error) error {
	if errors.Is(refusal, idempotency.ErrFenced) {
		if aerr := emit(ctx, s, tenant, actor, "tick.fenced", "fenced",
			map[string]string{"tick": tickID}); aerr != nil {
			return errors.Join(refusal, aerr)
		}
		return refusal
	}
	if outcome == nil {
		return refusal
	}
	return errors.Join(outcome, refusal)
}

// failedTickError replays a failed tick's outcome: cancel-closed
// ticks replay the typed TickCanceledError; every other failure
// replays the generic recorded error (string-identical to the
// pre-bundle shape). Cancel-closure is proven by BOTH the control
// row (canceled, carrying the authorizing actor/reason) and the K6
// text matching that exact closure — a handler failure preserved
// across a later cancel replays generic (its text cannot match a
// closure written after it), and fabrication requires forging the
// recorded actor/reason. The control read is failure-path-only
// (never on the success hot path); a missing/unreadable control
// degrades to generic (stores that never ran the bundle have no
// control rows — generic is exact there, not blind).
func failedTickError(ctx context.Context, s *Stores, ctl TickControlKey, out idempotency.Outcome) error {
	generic := fmt.Errorf("kernel: tick failed: %s", out.ErrText)
	tcs, err := gatedTickControlOf(s)
	if err != nil {
		return generic
	}
	cur, err := tcs.Load(ctx, ctl)
	if err != nil {
		return generic
	}
	if cur.State != TickControlCanceled {
		return generic
	}
	want := (&TickCanceledError{Tick: ctl.Tick, Actor: cur.Actor, Reason: cur.Reason}).Error()
	if out.ErrText != want {
		return generic
	}
	return &TickCanceledError{Tick: ctl.Tick, Actor: cur.Actor, Reason: cur.Reason}
}

// awaitOrAdopt resolves a duplicate: decided outcomes replay;
// in-progress ticks await (bounded) while the lease is live and
// adopt past expiry (single-winner — losers keep awaiting or fail
// at the deadline, never double-execute). Adoption and re-claim go
// through the lifecycle bundle (a cancel that won underneath
// refuses with TickCanceledError — never adopted, never run).
func awaitOrAdopt(ctx context.Context, s *Stores, lc AtomicLifecycle, key idempotency.Key, ctl TickControlKey, first idempotency.Outcome, tenant, actor, tickID string, pol TickPolicy, fn TickFunc) ([]byte, bool, error) {
	deadline := time.Now().Add(pol.Await)
	// The whole await is caller-cancellable but wedge-bounded: one
	// wedged Adopt/Lookup must fail the await loudly, not hang past
	// every deadline (same acquisition family as claims).
	actx, awaitCancel := context.WithTimeout(ctx, pol.Await+30*time.Second)
	defer awaitCancel()
	out := first
	for {
		if out.Completed {
			return out.Result, true, nil
		}
		if out.Failed {
			return nil, true, failedTickError(actx, s, ctl, out)
		}
		// Adoption re-check: taking ownership starts work, so a
		// principal revoked since entry must not adopt (denied
		// duplicates leave the fence unchurned for an authorized
		// duplicate to adopt later).
		if err := authz.Check(ctx, s.Authz, TickPermission(actor, tenant, key.Namespace, tickID)); err != nil {
			return nil, true, denyTick(ctx, s, tenant, actor, tickID, err)
		}
		adopted, err := lc.AdoptTickGated(actx, key, ctl, pol.Lease)
		var cancelled *TickCanceledError
		if errors.As(err, &cancelled) {
			return nil, true, err
		}
		switch {
		case err == nil:
			// Adopted but unaudited: fail before running (the
			// lease expires and a later duplicate resumes —
			// never execute without the adoption record).
			if aerr := emit(actx, s, tenant, actor, "tick.adopted", "ok", map[string]string{
				"tick": tickID, "generation": fmt.Sprintf("%d", adopted.Generation),
			}); aerr != nil {
				return nil, true, aerr
			}
			res, _, err := runWinner(ctx, s, lc, key, ctl, adopted.Generation, tenant, actor, tickID, pol, fn, "tick.redriven")
			return res, false, err
		case errors.Is(err, idempotency.ErrAlreadyDecided):
			out, err = s.Idempotency.Lookup(actx, key)
			if err != nil {
				return nil, true, err
			}
			continue
		case errors.Is(err, idempotency.ErrLeaseHeld):
			// Live lease: await the winner (bounded).
		case errors.Is(err, idempotency.ErrNoClaim):
			// Winner vanished mid-flight (impossible via the API —
			// claims never delete): re-claim once, else fail loud.
			// Re-check first (same rule as adoption — claiming
			// starts work). The loop-top check above already passed
			// this iteration, so this second evaluation only fires
			// on a policy that flips mid-iteration (fail closed).
			if err := authz.Check(ctx, s.Authz, TickPermission(actor, tenant, key.Namespace, tickID)); err != nil {
				return nil, true, denyTick(ctx, s, tenant, actor, tickID, err)
			}
			held, fresh, err := lc.ClaimTickGated(actx, key, ctl, pol.Lease)
			if err != nil {
				var cancelled *TickCanceledError
				if errors.As(err, &cancelled) {
					return nil, true, err
				}
				return nil, true, err
			}
			if held {
				return runWinner(ctx, s, lc, key, ctl, fresh.Generation, tenant, actor, tickID, pol, fn, "tick.redriven")
			}
			out = fresh
			continue
		default:
			return nil, true, fmt.Errorf("kernel: tick %q await: %w", tickID, err)
		}
		if time.Now().After(deadline) {
			return nil, true, fmt.Errorf("kernel: tick still in progress after %s", pol.Await)
		}
		select {
		case <-ctx.Done():
			return nil, true, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		out, err = s.Idempotency.Lookup(actx, key)
		if err != nil {
			return nil, true, err
		}
	}
}
