package durable

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

// MemoryStore is a mutex-guarded in-memory Store for tests and local
// development. It mirrors pgStore semantics exactly (same suite runs both);
// single-mutex scope makes every compound check atomic by construction.
type MemoryStore struct {
	mu      sync.Mutex
	flows   map[string]Workflow
	steps   map[string][]StepRecord
	signals map[string][]SignalRecord
	now     func() time.Time
}

// NewMemoryStore builds an empty store using the wall clock.
func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithClock(time.Now)
}

// NewMemoryStoreWithClock builds an empty store on an injected clock.
// Tests share one fake clock across store, claims, and runtime so timer
// due-ness and lease expiry advance together, deterministically.
func NewMemoryStoreWithClock(now func() time.Time) *MemoryStore {
	if now == nil {
		now = time.Now
	}
	return &MemoryStore{
		flows:   map[string]Workflow{},
		steps:   map[string][]StepRecord{},
		signals: map[string][]SignalRecord{},
		now:     now,
	}
}

func (m *MemoryStore) CreateWorkflow(_ context.Context, w Workflow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.flows[w.ID]; ok {
		return ErrExists
	}
	w.CreatedAt, w.UpdatedAt = m.now(), m.now()
	m.flows[w.ID] = w
	return nil
}

func (m *MemoryStore) GetWorkflow(_ context.Context, tenant, id string) (Workflow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return Workflow{}, ErrNotFound
	}
	return w, nil
}

func (m *MemoryStore) InstallFence(_ context.Context, tenant, id string, gen int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return ErrNotFound
	}
	// Idempotent for the current generation (lost-response retry);
	// older generations can never overwrite a newer install.
	if gen < w.Fence {
		return ErrStaleTurn
	}
	w.Fence = gen
	w.UpdatedAt = m.now()
	m.flows[id] = w
	return nil
}

func (m *MemoryStore) CompareAndSwapStatus(_ context.Context, tenant, id string, fence int64, from []Status, to Status) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return ErrNotFound
	}
	if w.Status.Terminal() {
		return ErrTerminal
	}
	if fence != FenceSupervisory && w.Fence != fence {
		return ErrStaleTurn
	}
	for _, s := range from {
		if w.Status == s {
			w.Status = to
			w.UpdatedAt = m.now()
			m.flows[id] = w
			return nil
		}
	}
	return ErrBadTransition
}

func (m *MemoryStore) Checkpoint(_ context.Context, tenant, id string, fence int64, next, expected int, status Status, step StepRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return ErrNotFound
	}
	if w.Status.Terminal() {
		return ErrTerminal
	}
	// Fence first, then pointer: a stale turn fails even when its stale
	// pointer view happens to match (both are ErrStaleTurn regardless).
	if w.Fence != fence {
		return ErrStaleTurn
	}
	if w.NextStep != expected {
		return ErrStaleTurn
	}
	// Completing a step retires its wait (if any) atomically with the
	// pointer advance: arrival paths stay non-destructive so crashes
	// retry against original wait state.
	w.NextStep, w.Status, w.WaitChan, w.WaitTimer, w.UpdatedAt = next, status, "", nil, m.now()
	m.flows[id] = w
	step.WorkflowID = id
	step.UpdatedAt = m.now()
	rows := m.steps[id]
	for i := range rows {
		if rows[i].Name == step.Name {
			rows[i] = step
			m.steps[id] = rows
			return nil
		}
	}
	m.steps[id] = append(rows, step)
	return nil
}

func (m *MemoryStore) IncrementAttempts(_ context.Context, tenant, id string, fence int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return 0, ErrNotFound
	}
	if w.Fence != fence {
		return 0, ErrStaleTurn
	}
	w.Attempts++
	w.UpdatedAt = m.now()
	m.flows[id] = w
	return w.Attempts, nil
}

func (m *MemoryStore) InsertSignal(_ context.Context, tenant string, s SignalRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[s.WorkflowID]
	if !ok || w.Tenant != tenant {
		return ErrNotFound
	}
	s.Consumed = false
	s.ConsumedAtStep = -1
	s.CreatedAt = m.now()
	m.signals[s.WorkflowID] = append(m.signals[s.WorkflowID], s)
	return nil
}

// LastConsumedSignal implements Store: latest consumed payload on
// channel with its consume-time pointer (append-ordered rows make the
// last match the latest).
func (m *MemoryStore) LastConsumedSignal(_ context.Context, tenant, id, channel string) ([]byte, int, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return nil, 0, false, ErrNotFound
	}
	for i := len(m.signals[id]) - 1; i >= 0; i-- {
		s := m.signals[id][i]
		if s.Channel == channel && s.Consumed {
			return s.Payload, s.ConsumedAtStep, true, nil
		}
	}
	return nil, 0, false, nil
}

func (m *MemoryStore) ParkWait(_ context.Context, tenant, id string, fence int64, channel string, timerAt *time.Time) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return nil, false, ErrNotFound
	}
	if w.Status.Terminal() {
		return nil, false, ErrTerminal
	}
	if w.Fence != fence {
		return nil, false, ErrStaleTurn
	}
	now := m.now()
	if channel != "" {
		rows := m.signals[id]
		for i := range rows {
			if rows[i].Channel == channel && !rows[i].Consumed {
				rows[i].Consumed = true
				rows[i].ConsumedAtStep = w.NextStep
				m.signals[id] = rows
				w.WaitChan, w.WaitTimer = "", nil
				w.UpdatedAt = now
				m.flows[id] = w
				return rows[i].Payload, true, nil
			}
		}
		w.Status, w.WaitChan, w.WaitTimer = StatusWaiting, channel, nil
		w.UpdatedAt = now
		m.flows[id] = w
		return nil, false, nil
	}
	if timerAt != nil {
		// Due timers never park: the wait is already satisfied. The
		// STORED deadline wins over the passed one, so relative sleeps
		// (TimerAt recomputed every turn) fire on the first deadline and
		// spurious wakes can never extend it. Arrival is non-destructive:
		// the stored deadline survives so a crash before Checkpoint
		// retries against the ORIGINAL deadline; Checkpoint clears the
		// recorded wait atomically with advancing past the wait step.
		if !timerAt.After(now) || (w.WaitTimer != nil && !w.WaitTimer.After(now)) {
			return nil, true, nil
		}
		if w.WaitTimer == nil {
			// Microsecond precision by contract (pg timestamptz
			// granularity; never mutate the caller's value).
			tr := timerAt.Truncate(time.Microsecond)
			w.WaitTimer = &tr
		}
		w.Status, w.WaitChan = StatusWaiting, ""
		w.UpdatedAt = now
		m.flows[id] = w
		return nil, false, nil
	}
	w.Status, w.WaitChan, w.WaitTimer = StatusWaiting, channel, nil
	w.UpdatedAt = now
	m.flows[id] = w
	return nil, false, nil
}

func (m *MemoryStore) DueWakeups(_ context.Context, now time.Time, grace time.Duration, limit int) ([]Workflow, error) {
	if limit <= 0 {
		return nil, errors.New("durable: limit must be positive")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Workflow
	for _, w := range m.flows {
		if w.Status != StatusWaiting {
			continue
		}
		due := w.WaitTimer != nil && !w.WaitTimer.After(now)
		if !due {
			for _, s := range m.signals[w.ID] {
				if !s.Consumed && !s.CreatedAt.After(now.Add(-grace)) {
					due = true
					break
				}
			}
		}
		if due {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := out[i].WaitTimer, out[j].WaitTimer
		if ti == nil || tj == nil {
			if (ti == nil) == (tj == nil) {
				return out[i].ID < out[j].ID
			}
			return tj == nil
		}
		if ti.Equal(*tj) {
			return out[i].ID < out[j].ID
		}
		return ti.Before(*tj)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) StuckWorkflows(_ context.Context, olderThan time.Time, limit int) ([]Workflow, error) {
	if limit <= 0 {
		return nil, errors.New("durable: limit must be positive")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Workflow
	for _, w := range m.flows {
		if w.Status == StatusRunning && w.UpdatedAt.Before(olderThan) {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt.Before(out[j].UpdatedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) AdoptVersion(_ context.Context, tenant, id, version string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return ErrNotFound
	}
	if w.Status != StatusHeld {
		return ErrBadTransition
	}
	w.Version, w.Status, w.UpdatedAt = version, StatusPending, m.now()
	m.flows[id] = w
	return nil
}

func (m *MemoryStore) ListSteps(_ context.Context, tenant, id string) ([]StepRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.flows[id]
	if !ok || w.Tenant != tenant {
		return nil, ErrNotFound
	}
	return append([]StepRecord(nil), m.steps[id]...), nil
}
