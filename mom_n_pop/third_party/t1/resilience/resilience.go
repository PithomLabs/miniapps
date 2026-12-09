// Package resilience: implementation. Breakers, bulkheads, and
// deadline execution — never retries; see doc.go.
package resilience

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrBreakerOpen reports a call refused by an open breaker.
var ErrBreakerOpen = errors.New("resilience: breaker open")

// BreakerConfig tunes a Breaker.
type BreakerConfig struct {
	// Failures trips the breaker (minimum 1; values < 1 clamp).
	Failures int
	// Cooldown before half-open probing.
	Cooldown time.Duration
}

// Breaker is a memory-local closed/open/half-open circuit breaker.
// Not distributed state: each process guards its own downstream.
type Breaker struct {
	mu        sync.Mutex
	failures  int
	threshold int
	cooldown  time.Duration
	openedAt  time.Time
	open      bool
	probing   bool
}

// NewBreaker returns a closed Breaker.
func NewBreaker(cfg BreakerConfig) *Breaker {
	n := cfg.Failures
	if n < 1 {
		n = 1
	}
	return &Breaker{threshold: n, cooldown: cfg.Cooldown}
}

// Allow reports whether a call may proceed (advancing open→
// half-open past the cooldown). At most one half-open probe runs
// at a time; concurrent probers are refused.
func (b *Breaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return true
	}
	if time.Since(b.openedAt) < b.cooldown {
		return false
	}
	if b.probing {
		return false
	}
	b.probing = true
	return true
}

// Success records success (closes from any state, clears probe).
func (b *Breaker) Success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	b.open = false
	b.probing = false
}

// Fail records failure (trips at threshold; a failed probe
// re-opens with a fresh cooldown).
func (b *Breaker) Fail() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.probing {
		b.probing = false
		b.open = true
		b.openedAt = time.Now()
		b.failures = 0
		return
	}
	b.failures++
	if b.failures >= b.threshold {
		b.open = true
		b.openedAt = time.Now()
	}
}

// Do runs op once through the breaker (no retries, ever).
func (b *Breaker) Do(ctx context.Context, op func(context.Context) error) error {
	if !b.Allow() {
		return ErrBreakerOpen
	}
	if err := op(ctx); err != nil {
		b.Fail()
		return err
	}
	b.Success()
	return nil
}

// Bulkhead bounds concurrent occupancy (shed load past capacity).
type Bulkhead struct {
	sem chan struct{}
}

// NewBulkhead returns a bulkhead admitting n concurrent holders
// (n < 1 clamps to 1).
func NewBulkhead(n int) *Bulkhead {
	if n < 1 {
		n = 1
	}
	return &Bulkhead{sem: make(chan struct{}, n)}
}

// Acquire takes one slot or fails when ctx ends first. The release
// func must be called exactly once on success.
func (b *Bulkhead) Acquire(ctx context.Context) (release func(), ok bool) {
	select {
	case b.sem <- struct{}{}:
		return func() { <-b.sem }, true
	case <-ctx.Done():
		return nil, false
	}
}

// Run executes op once under ctx (deadline/timeout enforcement is
// the caller's ctx; this helper adds no retries, no recovery).
func Run(ctx context.Context, op func(context.Context) error) error {
	return op(ctx)
}
