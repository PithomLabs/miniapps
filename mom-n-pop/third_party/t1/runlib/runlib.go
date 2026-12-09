// Package runlib: implementation. Bounded concurrency helpers;
// see doc.go for the contract.
package runlib

import (
	"context"
	"sync"
	"time"
)

// Op is one cancellable unit of work.
type Op func(ctx context.Context) error

// First runs ops concurrently and returns the first completed
// result, canceling the rest. Siblings observe cancellation via
// their ctx (no goroutine may outlive a well-behaved First).
// Zero ops returns nil.
func First(ctx context.Context, ops ...Op) error {
	if len(ops) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		err error
	}
	winner := make(chan result, 1)
	var wg sync.WaitGroup
	for _, op := range ops {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case winner <- result{op(ctx)}:
			case <-ctx.Done():
			}
		}()
	}
	first := <-winner
	cancel()
	// Drain: wait so no sibling outlives us once it observes Done.
	// (Siblings that ignore ctx are caller bugs; we still wait —
	// silent abandonment is worse than a loud hang. Callers needing
	// a hard bound wrap First in their own timeout.)
	wg.Wait()
	return first.err
}

// All runs ops with at most limit concurrent, returning one error
// slot per op in input order (nil slot = success). limit < 1
// clamps to 1. Parent ctx cancellation fails pending (not
// started) slots with ctx.Err; started ops run to completion.
func All(ctx context.Context, limit int, ops ...Op) []error {
	if limit < 1 {
		limit = 1
	}
	out := make([]error, len(ops))
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i, op := range ops {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			for ; i < len(ops); i++ {
				out[i] = ctx.Err()
			}
			wg.Wait()
			return out
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = op(ctx)
		}()
	}
	wg.Wait()
	return out
}

// Backoff computes exponential backoff base*2^attempt capped at
// max (pure computation — sleeping is the caller's Runner/lease
// domain). Negative attempts yield base. Deterministic by design
// (no jitter — callers add it where thundering-herd matters).
func Backoff(attempt int, base, max time.Duration) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	d := base
	for i := 0; i < attempt; i++ {
		d *= 2
		if d >= max {
			return max
		}
	}
	if d > max {
		return max
	}
	return d
}
