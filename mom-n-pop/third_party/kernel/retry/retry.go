// Package retry implements Kernel K7: typed retry/backoff as a pure
// library. No store, no clock authority, no goroutines: it computes
// WHEN to retry and FOR HOW LONG, while the caller owns WHAT runs,
// result classification, and journaling (K5). Jitter, when wanted,
// takes an explicit caller-supplied source so tests stay
// deterministic and durable-workflow bodies can seed it from
// persisted state.
package retry

import (
	"context"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/journal"
)

// Class is one attempt's typed outcome: the caller's verdict on
// what happened, distinct from the error value.
type Class int

const (
	// Retryable: the attempt failed and another bounded attempt is
	// warranted (requires a non-nil error — retry-without-error is
	// a caller bug and fails loudly).
	Retryable Class = iota
	// Terminal: stop the loop and return the error (nil error =
	// success).
	Terminal
	// Ambiguous: the outcome is unknown (e.g. timeout after send).
	// The loop stops with a typed error the caller maps to UNKNOWN;
	// an ambiguous attempt is NEVER retried by this loop.
	Ambiguous
)

// Policy bounds one retry loop.
type Policy struct {
	// MaxAttempts caps total executions (initial try + retries).
	// Must be >= 1. attempt numbering starts at 1.
	MaxAttempts int
	// InitialBackoff is the wait before the first retry.
	InitialBackoff time.Duration
	// Multiplier scales each successive wait (>= 1). 1 = fixed.
	Multiplier float64
	// MaxBackoff caps any single wait (0 = uncapped). In the Runner
	// the cap is a STOP condition, not a silent clamp: an effective
	// delay (policy wait or server Retry-After, whichever is larger)
	// exceeding the cap ends the loop with ErrRetryAfterExceedsCap
	// so the caller escalates explicitly.
	MaxBackoff time.Duration
	// Deadline caps total elapsed loop time from loop start
	// (0 = no deadline). Checked before each attempt.
	Deadline time.Duration
	// JitterFraction randomizes each policy wait in
	// [base*(1-fraction), base). 0 = deterministic. Must be in
	// [0, 1]; when > 0, Rand is required. Jitter applies to the
	// policy component ONLY: the server Retry-After minimum is
	// never jittered below the server's stated wait.
	JitterFraction float64
	// Rand supplies jitter draws in [0, 1). Required iff
	// JitterFraction > 0. Tests seed it; durable-workflow bodies
	// derive it from persisted state — never math/rand directly.
	Rand func() float64
}

// Validate rejects unbounded, negative, or unseeded policies. A zero
// Policy is invalid: callers state bounds explicitly, never inherit
// silent ones.
func (p Policy) Validate() error {
	if p.MaxAttempts < 1 {
		return fmt.Errorf("kernel: max attempts must be >= 1")
	}
	if p.InitialBackoff < 0 {
		return fmt.Errorf("kernel: initial backoff must be >= 0")
	}
	if p.Multiplier < 1 {
		return fmt.Errorf("kernel: multiplier must be >= 1")
	}
	if p.MaxBackoff < 0 {
		return fmt.Errorf("kernel: max backoff must be >= 0")
	}
	if p.Deadline < 0 {
		return fmt.Errorf("kernel: deadline must be >= 0")
	}
	if p.JitterFraction < 0 || p.JitterFraction > 1 {
		return fmt.Errorf("kernel: jitter fraction must be in [0, 1]")
	}
	if p.JitterFraction > 0 && p.Rand == nil {
		return fmt.Errorf("kernel: jitter requires an explicit Rand source")
	}
	return nil
}

// baseDelay returns the unclamped, unjittered policy wait before
// attempt n (n >= 2; Delay(1) is 0).
func (p Policy) baseDelay(n int) time.Duration {
	if n < 2 {
		return 0
	}
	d := float64(p.InitialBackoff)
	for i := 2; i < n; i++ {
		d *= p.Multiplier
	}
	if d < 0 || d > float64(1<<62) {
		d = float64(1 << 62)
	}
	return time.Duration(d)
}

// Delay returns the wait before attempt n (n >= 2; attempt 1 runs
// immediately, so Delay(1) is 0). Pure and deterministic given a
// seeded Rand: identical inputs yield identical waits, which is what
// makes recorded retry schedules replayable and testable. The
// MaxBackoff clamp applies here for schedule introspection; the
// Runner instead STOPS when the effective delay exceeds the cap.
func (p Policy) Delay(n int) time.Duration {
	if n < 2 {
		return 0
	}
	d := p.baseDelay(n)
	if p.JitterFraction > 0 && p.Rand != nil {
		d = time.Duration(float64(d) * (1 - p.JitterFraction + p.JitterFraction*p.Rand()))
	}
	if p.MaxBackoff > 0 && d > p.MaxBackoff {
		return p.MaxBackoff
	}
	return d
}

// Delays returns the full wait schedule for attempts 2..MaxAttempts.
// Tests pin exact sequences through this, never through wall clocks.
func (p Policy) Delays() []time.Duration {
	out := make([]time.Duration, 0, p.MaxAttempts-1)
	for n := 2; n <= p.MaxAttempts; n++ {
		out = append(out, p.Delay(n))
	}
	return out
}

// Sleeper waits d or until ctx cancels, whichever first (a timer +
// select in production; a recorder in tests).
type Sleeper func(ctx context.Context, d time.Duration) error

// Sleep is the production Sleeper.
func Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Clock reads time (time.Now in production; a manual clock in tests
// and in durable workflow bodies, where the value must come from
// persisted state rather than the wall).
type Clock func() time.Time

// ErrRetryAfterExceedsCap reports a loop stopped because the
// effective wait (policy delay or server Retry-After, whichever is
// larger) exceeded the local MaxBackoff bound. The caller escalates:
// extend the cap, abort, or reconcile. Never an early retry in
// violation of the server minimum, never a silent over-sleep past
// the local bound.
type ErrRetryAfterExceedsCap struct {
	Attempt int
	Delay   time.Duration
	Cap     time.Duration
}

func (e *ErrRetryAfterExceedsCap) Error() string {
	return fmt.Sprintf("kernel: retry wait %s before attempt %d exceeds max backoff %s (escalate: extend cap, abort, or reconcile)",
		e.Delay, e.Attempt, e.Cap)
}

// AmbiguousError reports an attempt whose outcome is unknown. The
// caller maps it to UNKNOWN (quarantine + reconcile), never to a
// blind retry: the Runner never retries an ambiguous attempt.
type AmbiguousError struct {
	Attempt int
	Err     error
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("kernel: attempt %d outcome ambiguous (map to UNKNOWN, do not blindly retry): %v", e.Attempt, e.Err)
}

func (e *AmbiguousError) Unwrap() error { return e.Err }

// OutcomeForClass pins the class→K5-outcome mapping for failed
// attempts: Retryable failures are FAILED outcomes the caller may
// Retry after asserting no-effect; Terminal failures are plain
// FAILED; Ambiguous failures are UNKNOWN. Call only for failed
// attempts (a Terminal success has no K5 outcome to record).
func OutcomeForClass(c Class) (outcome string, retryable bool) {
	switch c {
	case Retryable:
		return journal.StateFailed, true
	case Ambiguous:
		return journal.StateUnknown, false
	default:
		return journal.StateFailed, false
	}
}

// Runner executes fn under p until success, terminal failure,
// ambiguity, attempts exhaustion, cap refusal, deadline, or context
// cancellation. fn returns (class, retryAfter, err): class is the
// typed verdict, retryAfter the server's minimum wait before any
// further attempt (honored fully — never jittered down, never
// skipped), err the attempt error.
//
// The returned attempt count starts at 1. Classification stays with
// the caller (provider retry rules are userland, never Kernel).
func Runner(ctx context.Context, p Policy, now Clock, sleep Sleeper, fn func(attempt int) (Class, time.Duration, error)) (attempts int, err error) {
	if err := p.Validate(); err != nil {
		return 0, err
	}
	if now == nil || sleep == nil || fn == nil {
		return 0, fmt.Errorf("kernel: clock, sleeper, and func required")
	}
	start := now()
	var pendingRetryAfter time.Duration
	for n := 1; n <= p.MaxAttempts; n++ {
		if p.Deadline > 0 && now().Sub(start) >= p.Deadline {
			return n - 1, fmt.Errorf("kernel: retry deadline exceeded after %d attempts", n-1)
		}
		if err := ctx.Err(); err != nil {
			return n - 1, fmt.Errorf("kernel: retry canceled: %w", err)
		}
		if n > 1 {
			wait := p.baseDelay(n)
			if p.JitterFraction > 0 {
				wait = time.Duration(float64(wait) * (1 - p.JitterFraction + p.JitterFraction*p.Rand()))
			}
			if pendingRetryAfter > wait {
				wait = pendingRetryAfter
			}
			if p.MaxBackoff > 0 && wait > p.MaxBackoff {
				return n - 1, &ErrRetryAfterExceedsCap{Attempt: n, Delay: wait, Cap: p.MaxBackoff}
			}
			if err := sleep(ctx, wait); err != nil {
				return n - 1, fmt.Errorf("kernel: retry wait aborted: %w", err)
			}
		}
		class, retryAfter, err := fn(n)
		pendingRetryAfter = retryAfter
		switch class {
		case Terminal:
			return n, err
		case Ambiguous:
			return n, &AmbiguousError{Attempt: n, Err: err}
		case Retryable:
			if err == nil {
				return n, fmt.Errorf("kernel: retry requested without error")
			}
		default:
			return n, fmt.Errorf("kernel: unknown retry class %d", class)
		}
	}
	return p.MaxAttempts, fmt.Errorf("kernel: attempts exhausted (%d)", p.MaxAttempts)
}
