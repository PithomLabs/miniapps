// Package lifecycle: implementation. Ordered startup, readiness,
// bounded drain; see doc.go for the contract.
package lifecycle

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Hook is one startup or drain step. Hooks run sequentially in
// registration order (deterministic, debuggable). Drain hooks get
// a deadline-bound ctx and MUST observe ctx.Done: Drain waits for
// each hook, so a hook that never returns blocks Drain. That is
// deliberate — silent abandonment of in-flight work is worse
// than a loud stuck drain. Callers run Drain under their own
// watchdog for full liveness. Hook errors join into Drain's
// return; a nil return means every hook completed.
type Hook func(ctx context.Context) error

// Manager orders startup, gates readiness/claims, and drains.
type Manager struct {
	mu       sync.Mutex
	starters []namedHook
	drainers []namedHook
	started  bool
	draining bool
	drained  bool
}

type namedHook struct {
	name string
	fn   Hook
}

// NewManager returns an unstarted Manager.
func NewManager() *Manager { return &Manager{} }

// OnStart registers a startup step (registration order = run order).
func (m *Manager) OnStart(name string, fn Hook) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.starters = append(m.starters, namedHook{name, fn})
}

// OnDrain registers a drain step (registration order = run order).
func (m *Manager) OnDrain(name string, fn Hook) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.drainers = append(m.drainers, namedHook{name, fn})
}

// Start runs starters in order, stopping at the first failure.
// Success marks the manager started (Ready + claims allowed).
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	starters := append([]namedHook(nil), m.starters...)
	m.mu.Unlock()
	for _, s := range starters {
		if err := s.fn(ctx); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.started = true
	m.mu.Unlock()
	return nil
}

// Ready reports started-and-not-draining.
func (m *Manager) Ready() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started && !m.draining && !m.drained
}

// Claim admits one unit of work (false before Start completes or
// once Drain begins). Callers must pair admission with bounded
// execution; the manager tracks admission state, not refcounts.
func (m *Manager) Claim() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started && !m.draining && !m.drained
}

// Drain stops admission, runs drain hooks sequentially under the
// bound, and marks drained. Idempotent (second call returns nil
// immediately). Hook errors join into the return.
func (m *Manager) Drain(bound time.Duration) error {
	m.mu.Lock()
	if m.drained {
		m.mu.Unlock()
		return nil
	}
	m.draining = true
	drainers := append([]namedHook(nil), m.drainers...)
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	var errs []error
	for _, d := range drainers {
		if err := d.fn(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	m.mu.Lock()
	m.drained = true
	m.mu.Unlock()
	return errors.Join(errs...)
}
