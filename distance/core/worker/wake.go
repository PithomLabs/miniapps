package worker

import (
	"context"
	"errors"
	"sync"
	"time"
)

// FakeWaker is the deterministic test double for Sprite wake: scripted
// latency/errors plus a call journal. Zero network, safe for
// concurrent use. Production wake arrives behind this same interface
// (P10-gated); P4 tests never touch Fly.
type FakeWaker struct {
	mu sync.Mutex
	// Latency sleeps each Wake (capped by ctx).
	Latency time.Duration
	// Fail, when non-nil, is returned by every Wake.
	Fail error
	// FailAfter succeeds n calls, then fails with FailAfterErr.
	FailAfter    int
	FailAfterErr error
	// Journal records (tenant, run) per call, in order.
	Journal [][2]string
	calls   int
}

// Wake implements Waker.
func (f *FakeWaker) Wake(ctx context.Context, tenant, runID string) error {
	if f.Latency > 0 {
		t := time.NewTimer(f.Latency)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Journal = append(f.Journal, [2]string{tenant, runID})
	f.calls++
	if f.Fail != nil {
		return f.Fail
	}
	if f.FailAfterErr != nil && f.calls > f.FailAfter {
		return f.FailAfterErr
	}
	return nil
}

// Calls reports the total Wake count.
func (f *FakeWaker) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// JournalSnapshot copies the call journal under lock (race-safe for
// assertions while a runner is still draining).
func (f *FakeWaker) JournalSnapshot() [][2]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]string(nil), f.Journal...)
}

// ErrWakeDown is the scriptable wake failure marker for tests.
var ErrWakeDown = errors.New("worker test: sprite wake unavailable")
