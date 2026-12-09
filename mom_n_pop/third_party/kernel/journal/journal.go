// Package journal implements Kernel K5: the reusable effect
// journal/ledger contract for consequential Miniapp-side effects.
//
// Lifecycle: PENDING → ATTEMPTING → CONFIRMED | FAILED | UNKNOWN.
// Every transition is version-guarded (optimistic fencing): stale
// deciders lose loudly instead of overwriting. Attempts are
// separate immutable records; one operation may carry many attempts
// but exactly one terminal outcome.
//
// The three escape hatches from non-terminal states are explicit:
//   - FAILED → ATTEMPTING only via Retry, which requires the caller
//     to assert a definitive no-effect failure (roadmap §3.7: a new
//     bounded K7 attempt under the same operation identity).
//   - UNKNOWN → CONFIRMED | FAILED only via Resolve, which requires
//     reconciler evidence. UNKNOWN is quarantine: the Kernel never
//     blindly repeats an ambiguous non-idempotent effect, and if the
//     provider cannot prove the outcome, UNKNOWN stands for the
//     Miniapp's human operator.
//   - CONFIRMED is terminal and irreversible.
//
// The Kernel supplies mechanics, never provider semantics: what an
// attempt DOES, how outcomes are classified, and how reconciliation
// reads providers all live in Miniapp userland by composition.
package journal

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// States.
const (
	StatePending    = "PENDING"
	StateAttempting = "ATTEMPTING"
	StateConfirmed  = "CONFIRMED"
	StateFailed     = "FAILED"
	StateUnknown    = "UNKNOWN"
)

// Limits (engineering bounds).
const MaxKeyLen = 256

// Key identifies one logical effect: tenant + caller-chosen
// namespace (one per Miniapp workflow) + stable operation key.
// It deliberately mirrors the idempotency key shape without
// importing that package: journal and dedup compose, neither owns
// the other.
type Key struct {
	Tenant    string
	Namespace string
	Key       string
}

// Validate rejects malformed keys.
func (k Key) Validate() error {
	for _, f := range []struct {
		name, value string
	}{{"tenant", k.Tenant}, {"namespace", k.Namespace}, {"key", k.Key}} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("kernel: journal %s required", f.name)
		}
		if len(f.value) > MaxKeyLen || strings.ContainsRune(f.value, 0) {
			return fmt.Errorf("kernel: journal %s malformed", f.name)
		}
	}
	return nil
}

// Effect is the durable operation record: current state, fencing
// version (incremented by every transition), attempt count, and the
// resolve-evidence transcript (set by Resolve, empty otherwise —
// quarantine accountability survives resolution).
type Effect struct {
	State            string
	Version          int64
	Attempts         int
	ResolvedEvidence string
}

// Attempt is one immutable execution record under an operation.
// OpenEvidence carries the retry assertion for retried attempts
// (empty for first attempts); CloseEvidence carries the decision
// outcome evidence. Neither is ever overwritten once written.
type Attempt struct {
	Number        int
	State         string // ATTEMPTING while open, then its outcome
	OpenEvidence  string
	CloseEvidence string
}

// Store is the K5 contract. Implementations: the canonical Postgres
// store (pgstore, same adapter as K4/K6) for production; Memory
// for tests.
type Store interface {
	// Open creates the PENDING operation, or returns the existing
	// record when the key is already open (idempotent open — a
	// redelivered intent never forks an operation).
	Open(ctx context.Context, k Key) (Effect, error)
	// BeginAttempt moves PENDING → ATTEMPTING and records a new
	// immutable attempt, returning its fencing number. Only the
	// holder of the latest number may decide the operation.
	BeginAttempt(ctx context.Context, k Key) (Attempt, error)
	// Decide closes the CURRENT attempt (number must match the
	// latest) with a terminal outcome and moves the operation to
	// it. Stale numbers fail with ErrFenced.
	Decide(ctx context.Context, k Key, number int, outcome string, evidence string) error
	// Retry re-opens a FAILED operation for another bounded attempt
	// (FAILED → ATTEMPTING, new attempt number). The caller
	// asserts definitive no-effect; the assertion is recorded as
	// the attempt's opening evidence. Refused from any other state.
	Retry(ctx context.Context, k Key, noEffectEvidence string) (Attempt, error)
	// Resolve settles an UNKNOWN operation to CONFIRMED or FAILED
	// with reconciler evidence. Refused from any other state.
	Resolve(ctx context.Context, k Key, outcome string, evidence string) error
	// Lookup returns the current record or ErrNoEffect.
	Lookup(ctx context.Context, k Key) (Effect, error)
	// Attempts lists immutable attempt records in number order.
	Attempts(ctx context.Context, k Key) ([]Attempt, error)
}

// ErrNoEffect reports an unknown operation key.
var ErrNoEffect = fmt.Errorf("kernel: no such journaled effect")

// ErrFenced reports a stale fencing number: another attempt has
// superseded this decider. The caller must re-read, never retry
// blindly.
var ErrFenced = fmt.Errorf("kernel: stale fencing number")

// ErrBadTransition reports a transition the lifecycle forbids.
type ErrBadTransition struct {
	From string
	Op   string
}

func (e *ErrBadTransition) Error() string {
	return fmt.Sprintf("kernel: cannot %s from %s", e.Op, e.From)
}

// record is one Memory operation.
type record struct {
	state            string
	version          int64
	attempts         []Attempt
	resolvedEvidence string
}

// Memory is a concurrency-safe in-memory Store for tests.
type Memory struct {
	mu      sync.Mutex
	effects map[Key]*record
}

// NewMemory returns an empty Store.
func NewMemory() *Memory {
	return &Memory{effects: map[Key]*record{}}
}

func (m *Memory) Open(_ context.Context, k Key) (Effect, error) {
	if err := k.Validate(); err != nil {
		return Effect{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		r = &record{state: StatePending, version: 1}
		m.effects[k] = r
	}
	return Effect{State: r.state, Version: r.version, Attempts: len(r.attempts), ResolvedEvidence: r.resolvedEvidence}, nil
}

func (m *Memory) BeginAttempt(_ context.Context, k Key) (Attempt, error) {
	if err := k.Validate(); err != nil {
		return Attempt{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		return Attempt{}, ErrNoEffect
	}
	if r.state != StatePending {
		return Attempt{}, &ErrBadTransition{From: r.state, Op: "begin attempt"}
	}
	r.state = StateAttempting
	r.version++
	a := Attempt{Number: len(r.attempts) + 1, State: StateAttempting}
	r.attempts = append(r.attempts, a)
	return a, nil
}

func (m *Memory) Decide(_ context.Context, k Key, number int, outcome, evidence string) error {
	if err := k.Validate(); err != nil {
		return err
	}
	switch outcome {
	case StateConfirmed, StateFailed, StateUnknown:
	default:
		return fmt.Errorf("kernel: outcome %q not terminal", outcome)
	}
	if strings.TrimSpace(evidence) == "" {
		return fmt.Errorf("kernel: decide requires decision evidence (a reasonless decision is H10's hole)")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		return ErrNoEffect
	}
	if r.state != StateAttempting {
		return &ErrBadTransition{From: r.state, Op: "decide"}
	}
	if len(r.attempts) == 0 || r.attempts[len(r.attempts)-1].Number != number {
		return ErrFenced
	}
	r.attempts[len(r.attempts)-1].State = outcome
	r.attempts[len(r.attempts)-1].CloseEvidence = evidence
	r.state = outcome
	r.version++
	return nil
}

func (m *Memory) Retry(_ context.Context, k Key, noEffectEvidence string) (Attempt, error) {
	if err := k.Validate(); err != nil {
		return Attempt{}, err
	}
	if strings.TrimSpace(noEffectEvidence) == "" {
		return Attempt{}, fmt.Errorf("kernel: retry requires no-effect evidence")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		return Attempt{}, ErrNoEffect
	}
	if r.state != StateFailed {
		return Attempt{}, &ErrBadTransition{From: r.state, Op: "retry"}
	}
	r.state = StateAttempting
	r.version++
	a := Attempt{Number: len(r.attempts) + 1, State: StateAttempting, OpenEvidence: noEffectEvidence}
	r.attempts = append(r.attempts, a)
	return a, nil
}

func (m *Memory) Resolve(_ context.Context, k Key, outcome, evidence string) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if outcome != StateConfirmed && outcome != StateFailed {
		return fmt.Errorf("kernel: resolve target %q must be CONFIRMED or FAILED", outcome)
	}
	if strings.TrimSpace(evidence) == "" {
		return fmt.Errorf("kernel: resolve requires reconciler evidence")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		return ErrNoEffect
	}
	if r.state != StateUnknown {
		return &ErrBadTransition{From: r.state, Op: "resolve"}
	}
	r.state = outcome
	r.version++
	r.resolvedEvidence = evidence
	return nil
}

func (m *Memory) Lookup(_ context.Context, k Key) (Effect, error) {
	if err := k.Validate(); err != nil {
		return Effect{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		return Effect{}, ErrNoEffect
	}
	return Effect{State: r.state, Version: r.version, Attempts: len(r.attempts), ResolvedEvidence: r.resolvedEvidence}, nil
}

func (m *Memory) Attempts(_ context.Context, k Key) ([]Attempt, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.effects[k]
	if !ok {
		return nil, ErrNoEffect
	}
	out := make([]Attempt, len(r.attempts))
	copy(out, r.attempts)
	return out, nil
}

// SnapshotEntry is one operation's observable state.
type SnapshotEntry struct {
	Key      Key
	Effect   Effect
	Attempts []Attempt
}

// Snapshot returns every operation (dev/dry-run observability;
// not part of the Store contract).
func (m *Memory) Snapshot() []SnapshotEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SnapshotEntry
	for k, r := range m.effects {
		atts := make([]Attempt, len(r.attempts))
		copy(atts, r.attempts)
		out = append(out, SnapshotEntry{Key: k,
			Effect:   Effect{State: r.state, Version: r.version, Attempts: len(r.attempts), ResolvedEvidence: r.resolvedEvidence},
			Attempts: atts})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key.Tenant != out[j].Key.Tenant {
			return out[i].Key.Tenant < out[j].Key.Tenant
		}
		if out[i].Key.Namespace != out[j].Key.Namespace {
			return out[i].Key.Namespace < out[j].Key.Namespace
		}
		return out[i].Key.Key < out[j].Key.Key
	})
	return out
}
