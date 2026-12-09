// Package approvals: implementation. Request/wait/resume/decide
// lifecycle with lazy expiry; see doc.go.
package approvals

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/evalkit"
)

// State is the request lifecycle state.
type State string

const (
	StatePending  State = "pending"
	StateApproved State = "approved"
	StateDenied   State = "denied"
	StateExpired  State = "expired"
	StateCanceled State = "canceled"
)

// Request is one approval ask.
type Request struct {
	ID          string
	Tenant      string
	SubjectKind string
	SubjectID   string
	AskedBy     string
	Reason      string
	State       State
	DecidedBy   string
	Note        string
	CreatedAt   time.Time
	ExpiresAt   time.Time // zero = no expiry
	DecidedAt   time.Time
}

// NewRequest carries submission parameters (TTL 0 = no expiry).
type NewRequest struct {
	Tenant      string
	SubjectKind string
	SubjectID   string
	AskedBy     string
	Reason      string
	TTL         time.Duration
}

// ErrExpired reports decisions on lapsed requests.
var ErrExpired = errors.New("approvals: request expired")

// ErrNotFound reports unknown request IDs.
var ErrNotFound = errors.New("approvals: not found")

// ErrTerminal reports transitions out of a terminal state.
var ErrTerminal = errors.New("approvals: already terminal")

// Store persists approval requests. Apps implement this over
// their own database; Memory is the reference + dev backend.
type Store interface {
	Submit(ctx context.Context, in NewRequest) (Request, error)
	Decide(ctx context.Context, id, by string, approved bool, note string) (Request, error)
	Cancel(ctx context.Context, id, by string) (Request, error)
	Get(ctx context.Context, id string) (Request, error)
	Wait(ctx context.Context, id string) (Request, error)
}

// Conformance proves a Store behaves like the reference:
// submit/get round-trip, validation fail-closed, terminal
// rules (decided/canceled requests refuse with ErrTerminal),
// unknown IDs with ErrNotFound, expiry timestamps assigned
// (transitions are per-backend: Memory via fake clock, PG via
// seeded rows — no sleeping in conformance). Apps run this
// against their own adapters (callers: name the subtest after
// the backend).
func Conformance(t interface {
	Helper()
	Fatalf(string, ...any)
}, fresh func() Store,
) {
	t.Helper()
	ctx := context.Background()
	st := fresh()
	must := func(err error, what string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s failed: %v", what, err)
		}
	}
	mustNotExist := func(id string) {
		t.Helper()
		if _, err := st.Get(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("get %q = %v, want ErrNotFound", id, err)
		}
		if _, err := st.Decide(ctx, id, "x", true, ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("decide %q = %v, want ErrNotFound", id, err)
		}
	}
	sub := func(in NewRequest) Request {
		t.Helper()
		r, err := st.Submit(ctx, in)
		if err != nil {
			t.Fatalf("submit %+v failed: %v", in, err)
		}
		return r
	}

	// Unknown IDs fail before anything exists.
	mustNotExist("no-such-id")

	// Validation fails closed.
	for _, bad := range []NewRequest{
		{},
		{Tenant: "t"},
		{Tenant: "t", SubjectKind: "k"},
		{Tenant: "t", SubjectKind: "k", SubjectID: "s"},
		{Tenant: "t", SubjectKind: "k", SubjectID: "s", AskedBy: "a", TTL: -time.Second},
	} {
		if _, err := st.Submit(ctx, bad); err == nil {
			t.Fatalf("submit %+v accepted", bad)
		}
	}

	// Round-trip preserves every field.
	r := sub(NewRequest{Tenant: "c", SubjectKind: "estimate", SubjectID: "e1",
		AskedBy: "ana", Reason: "review", TTL: time.Hour})
	if r.ID == "" || r.Tenant != "c" || r.SubjectKind != "estimate" ||
		r.SubjectID != "e1" || r.AskedBy != "ana" || r.Reason != "review" {
		t.Fatalf("submit = %+v", r)
	}
	if r.State != StatePending || r.ExpiresAt.IsZero() {
		t.Fatalf("submit state/expiry = %+v", r)
	}
	got, err := st.Get(ctx, r.ID)
	must(err, "get")
	// Timestamps compare at millisecond precision in UTC:
	// PostgreSQL timestamptz rounds sub-microseconds and may
	// return a non-UTC zone; the contract is instant-equality
	// at business precision, not Go-struct identity.
	norm := func(r Request) Request {
		r.CreatedAt = r.CreatedAt.UTC().Truncate(time.Millisecond)
		r.ExpiresAt = r.ExpiresAt.UTC().Truncate(time.Millisecond)
		r.DecidedAt = r.DecidedAt.UTC().Truncate(time.Millisecond)
		return r
	}
	if norm(got) != norm(r) {
		t.Fatalf("get = %+v, want %+v", got, r)
	}

	// Approve path: terminal, attributed, then refused.
	dec, err := st.Decide(ctx, r.ID, "mom", true, "ok")
	must(err, "decide approve")
	if dec.State != StateApproved || dec.DecidedBy != "mom" ||
		dec.Note != "ok" || dec.DecidedAt.IsZero() {
		t.Fatalf("decided = %+v", dec)
	}
	if _, err := st.Decide(ctx, r.ID, "dad", false, "no"); !errors.Is(err, ErrTerminal) {
		t.Fatalf("re-decide = %v, want ErrTerminal", err)
	}
	if _, err := st.Cancel(ctx, r.ID, "mom"); !errors.Is(err, ErrTerminal) {
		t.Fatalf("cancel decided = %v, want ErrTerminal", err)
	}
	still, err := st.Get(ctx, r.ID)
	must(err, "get after refuses")
	if still.State != StateApproved || still.DecidedBy != "mom" {
		t.Fatalf("refusals disturbed state: %+v", still)
	}

	// Deny path.
	d := sub(NewRequest{Tenant: "c", SubjectKind: "estimate", SubjectID: "e2", AskedBy: "ana"})
	denied, err := st.Decide(ctx, d.ID, "mom", false, "too much")
	must(err, "decide deny")
	if denied.State != StateDenied {
		t.Fatalf("denied = %+v", denied)
	}

	// Cancel path.
	c := sub(NewRequest{Tenant: "c", SubjectKind: "k", SubjectID: "s", AskedBy: "a"})
	canceled, err := st.Cancel(ctx, c.ID, "ana")
	must(err, "cancel")
	if canceled.State != StateCanceled || canceled.DecidedBy != "ana" {
		t.Fatalf("canceled = %+v", canceled)
	}
	if _, err := st.Decide(ctx, c.ID, "mom", true, ""); !errors.Is(err, ErrTerminal) {
		t.Fatalf("decide canceled = %v, want ErrTerminal", err)
	}

	// Decider/canceller required even on pending requests.
	p := sub(NewRequest{Tenant: "c", SubjectKind: "k", SubjectID: "s2", AskedBy: "a"})
	if _, err := st.Decide(ctx, p.ID, "", true, ""); err == nil {
		t.Fatalf("anonymous decide accepted")
	}
	if _, err := st.Cancel(ctx, p.ID, ""); err == nil {
		t.Fatalf("anonymous cancel accepted")
	}

	// Wait returns the current state without blocking past decision.
	w, err := st.Wait(ctx, r.ID)
	must(err, "wait decided")
	if w.State != StateApproved {
		t.Fatalf("wait = %+v", w)
	}
	if _, err := st.Wait(ctx, "no-such-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wait unknown = %v, want ErrNotFound", err)
	}
}

// Memory is the reference in-process Store. Expiry is lazy
// (evaluated on read, no background sweeper — deterministic and
// honest about who observes time); time comes from an injected
// evalkit clock.
type Memory struct {
	mu    sync.Mutex
	clock evalkit.Clock
	rows  map[string]*entry
}

type entry struct {
	req  Request
	done chan struct{}
}

// NewMemory returns an empty store on clock (nil clock = system).
func NewMemory(clock evalkit.Clock) *Memory {
	if clock == nil {
		clock = evalkit.SystemClock{}
	}
	return &Memory{clock: clock, rows: map[string]*entry{}}
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (m *Memory) Submit(ctx context.Context, in NewRequest) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	if in.Tenant == "" || in.SubjectKind == "" || in.SubjectID == "" || in.AskedBy == "" {
		return Request{}, errors.New("approvals: tenant, subject, and asker required")
	}
	if in.TTL < 0 {
		return Request{}, errors.New("approvals: negative TTL")
	}
	id, err := newID()
	if err != nil {
		return Request{}, err
	}
	now := m.clock.Now()
	r := Request{
		ID: id, Tenant: in.Tenant, SubjectKind: in.SubjectKind,
		SubjectID: in.SubjectID, AskedBy: in.AskedBy,
		Reason: in.Reason, State: StatePending, CreatedAt: now,
	}
	if in.TTL > 0 {
		r.ExpiresAt = now.Add(in.TTL)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[id] = &entry{req: r, done: make(chan struct{})}
	return r, nil
}

// settle applies lazy expiry (caller holds m.mu).
func (m *Memory) settleLocked(e *entry) {
	if e.req.State != StatePending || e.req.ExpiresAt.IsZero() {
		return
	}
	if !m.clock.Now().Before(e.req.ExpiresAt) {
		e.req.State = StateExpired
		close(e.done)
	}
}

func (m *Memory) getLocked(id string) (*entry, error) {
	e, ok := m.rows[id]
	if !ok {
		return nil, ErrNotFound
	}
	m.settleLocked(e)
	return e, nil
}

func (m *Memory) Get(ctx context.Context, id string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.getLocked(id)
	if err != nil {
		return Request{}, err
	}
	return e.req, nil
}

func (m *Memory) Decide(ctx context.Context, id, by string, approved bool, note string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	if by == "" {
		return Request{}, errors.New("approvals: decider required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.getLocked(id)
	if err != nil {
		return Request{}, err
	}
	switch e.req.State {
	case StateExpired:
		return Request{}, ErrExpired
	case StatePending:
		if approved {
			e.req.State = StateApproved
		} else {
			e.req.State = StateDenied
		}
		e.req.DecidedBy = by
		e.req.Note = note
		e.req.DecidedAt = m.clock.Now()
		close(e.done)
		return e.req, nil
	default:
		return Request{}, ErrTerminal
	}
}

func (m *Memory) Cancel(ctx context.Context, id, by string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	if by == "" {
		return Request{}, errors.New("approvals: canceller required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.getLocked(id)
	if err != nil {
		return Request{}, err
	}
	if e.req.State != StatePending {
		if e.req.State == StateExpired {
			return Request{}, ErrExpired
		}
		return Request{}, ErrTerminal
	}
	e.req.State = StateCanceled
	e.req.DecidedBy = by
	e.req.DecidedAt = m.clock.Now()
	close(e.done)
	return e.req, nil
}

// Wait blocks until the request reaches a terminal state, expiry
// is observed, or ctx ends. No background sweeper: expiry while
// waiting is observed only via the caller's own deadline —
// document, don't hide: pass a ctx deadline matching business
// patience, and re-Get after wake for the authoritative state.
func (m *Memory) Wait(ctx context.Context, id string) (Request, error) {
	m.mu.Lock()
	e, err := m.getLocked(id)
	if err != nil {
		m.mu.Unlock()
		return Request{}, err
	}
	if e.req.State != StatePending {
		defer m.mu.Unlock()
		return e.req, nil
	}
	done := e.done
	m.mu.Unlock()
	select {
	case <-done:
		return m.Get(ctx, id)
	case <-ctx.Done():
		return Request{}, ctx.Err()
	}
}
