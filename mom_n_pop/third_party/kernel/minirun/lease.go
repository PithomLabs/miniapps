package minirun

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// Compile-time: the concrete K6 fence satisfies the sealed
// minirun.Checker structurally (no import cycle — minirun is the
// leaf, idempotency never imports upward).
var _ Checker = idempotency.Fence{}

// renewer extends one K6 lease until stopped. The FIRST renewal
// failure — fenced (adopted), decided, unknown key, or store outage —
// latches fence loss and fires onLost exactly once: without provable
// ownership the worker stands down (no completion, no provider call
// past the failure). Any error latches, including transient store
// errors (fail closed: a worker that cannot prove ownership must not
// act).
//
// Outage runbook (RU-R1 DB-unavailability): a dead store fails
// Renew, the worker cancels in-flight provider calls (lease context)
// and returns fenced WITHOUT journaling; the lease expires on its
// own and a later duplicate adopts and resumes. Recovery needs no
// operator SQL — only a live database.
type renewer struct {
	stop     chan struct{}
	done     chan struct{}
	lost     atomic.Bool
	fireOnce sync.Once
	stopOnce sync.Once
	onLost   func()
}

// startRenewal begins extending (key, generation) by ttl per renewal
// (rolling extension). The ticker runs at ttl/3 so a healthy worker
// always renews before expiry. onLost fires once on the first
// failure (may be nil). The caller MUST Stop (deferred) — every path.
func startRenewal(store idempotency.Store, key idempotency.Key, generation int64, ttl time.Duration, onLost func()) *renewer {
	r := &renewer{stop: make(chan struct{}), done: make(chan struct{}), onLost: onLost}
	interval := ttl / 3
	if interval <= 0 {
		interval = time.Millisecond
	}
	go func() {
		defer close(r.done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-t.C:
				ctx, cancel := context.WithTimeout(context.Background(), interval)
				err := store.Renew(ctx, key, generation, ttl)
				cancel()
				if err != nil {
					r.latchLost()
					return
				}
			}
		}
	}()
	return r
}

// latchLost records fence loss and fires onLost exactly once.
func (r *renewer) latchLost() {
	r.fireOnce.Do(func() {
		r.lost.Store(true)
		if r.onLost != nil {
			r.onLost()
		}
	})
}

// Stop ends renewal (idempotent) and waits for the loop to exit —
// including an in-flight Renew, whose failure still latches (a Stop
// racing a failed renewal reports Lost, never a false owned).
func (r *renewer) Stop() {
	r.stopOnce.Do(func() { close(r.stop) })
	<-r.done
}

// Lost reports whether renewal failed (fence lost — stand down).
func (r *renewer) Lost() bool { return r.lost.Load() }
