// Package minirun is the Miniapp-side Class B/C execution runtime:
// one-shot scheduled ticks and cursor batch runs composed from the
// frozen Kernel contracts (K3/K4/K5/K6/K8). It is Miniapp-embeddable
// library code in the Kernel module — no Studio imports, no Studio
// database, no live Studio calls.
//
// What lives here: tick dedup + bounded duplicate await, batch
// cursors with resume + partial-failure reports, and the DoEffect
// helper where one effectful operation meets authorization,
// journaling, receipts, and audit in exactly one place.
//
// What does NOT live here: Class D durable waits (WU-RTD, separate
// authorization), provider clients or retry classification
// (Miniapp userland), and scheduling itself (cron/systemd triggers
// ticks; this package makes each tick safe, not timely).
package minirun

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/audit"
	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/receipts"
)

// Stores bundles the Kernel contracts one runner needs. Memory
// implementations serve tests and CLIs without a database; the
// canonical Postgres adapter serves production. Either way the
// SAME runner code executes — that substitutability is what the
// conformance suites prove.
type Stores struct {
	Idempotency idempotency.Store
	Journal     journal.Store
	Receipts    receipts.Store
	Audit       audit.Sink
	Cursors     CursorStore
	// TickControls loads tick lifecycle records. All WRITES go
	// through the Lifecycle bundle (atomic with grant check + K6
	// close) — the interface exposes Load only, by design.
	TickControls TickControlStore
	Authz        authz.Policy
	// Atomic is the fenced decide bundle (closure-1 K6↔K5 binding).
	// Constructors wire it (memory decider / pgstore tx bundle);
	// hand-built Stores without one fail effect paths loudly
	// (never silently non-atomic).
	Atomic AtomicEffectDecider
	// Lifecycle is the atomic tick/batch lifecycle bundle
	// (ADR-Kernel-0001): cancellation, gated claim/adopt, and
	// completion recording with lifecycle+K6 moved together.
	// Constructors wire it (memory bundle / pgstore tx bundle);
	// hand-built Stores without one fail those paths loudly
	// (never silently non-atomic, never cancel-blind execution).
	Lifecycle AtomicLifecycle
}

// MemoryStores returns a fully in-memory bundle for tests and
// database-less CLIs. authz is DenyAll until the Miniapp supplies
// its policy: effects without a policy deny loudly, never drift open.
func MemoryStores() *Stores {
	s := &Stores{
		Idempotency:  idempotency.NewMemory(),
		Journal:      journal.NewMemory(),
		Receipts:     receipts.NewMemory(),
		Audit:        &audit.Memory{},
		Cursors:      NewMemoryCursor(),
		TickControls: NewMemoryTickControl(),
		Authz:        authz.DenyAll{},
	}
	s.Atomic = NewMemoryDecider(s)
	s.Lifecycle = NewMemoryLifecycle(s)
	return s
}

// Cursor is one batch's durable position: offset = next item index,
// status running|completed|aborted, report = outcome JSON,
// Version = optimistic fence (every save bumps), ItemsDigest = hex
// sha256 over the complete ordered item-ID list (resume identity —
// a resume presenting any other list refuses before anything runs).
type Cursor struct {
	Offset      int
	Status      string
	Report      []byte
	Version     int64
	ItemsDigest string
}

// Cursor statuses.
const (
	CursorRunning         = "running"
	CursorCompleted       = "completed"
	CursorAborted         = "aborted"
	CursorCancelRequested = "cancel_requested"
	CursorCanceled        = "canceled"
)

// CursorKey identifies one batch cursor.
type CursorKey struct {
	Tenant    string
	Namespace string
	Batch     string
}

// Cursor key bounds (mirror the K5/K6 key rules).
const MaxCursorFieldLen = 256

// Validate rejects malformed cursor keys.
func (k CursorKey) Validate() error {
	for _, f := range []struct {
		name, value string
	}{{"tenant", k.Tenant}, {"namespace", k.Namespace}, {"batch", k.Batch}} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("kernel: cursor %s required", f.name)
		}
		if len(f.value) > MaxCursorFieldLen || strings.ContainsRune(f.value, 0) {
			return fmt.Errorf("kernel: cursor %s malformed", f.name)
		}
	}
	return nil
}

// Validate rejects malformed cursors (unknown status, negative
// offset/version). Report bytes stay lazy (unmarshal errors surface
// at resume with the stored bytes blamed, never silently).
func (c Cursor) Validate() error {
	switch c.Status {
	case CursorRunning, CursorCompleted, CursorAborted,
		CursorCancelRequested, CursorCanceled:
	default:
		return fmt.Errorf("kernel: cursor status %q invalid", c.Status)
	}
	if c.Offset < 0 {
		return fmt.Errorf("kernel: cursor offset %d invalid", c.Offset)
	}
	if c.Version < 0 {
		return fmt.Errorf("kernel: cursor version %d invalid", c.Version)
	}
	return nil
}

// ErrNoCursor reports a batch with no cursor yet (first run).
var ErrNoCursor = fmt.Errorf("kernel: no such batch cursor")

// ErrStaleCursor reports a conditional-save mismatch: another driver
// advanced the cursor (reload and redrive, never overwrite).
var ErrStaleCursor = fmt.Errorf("kernel: stale batch cursor")

// ErrTerminalCursor reports a save over a terminal cursor:
// completed AND canceled batches are immutable (replay, never
// rewrite). Cancel-requested cursors refuse normal saves too (the
// request must settle first) — same error, redrive observes the
// durable state and converges.
var ErrTerminalCursor = fmt.Errorf("kernel: batch cursor terminal (completed/canceled/requested)")

// CursorStore persists batch cursors. MemoryCursor serves tests;
// the canonical Postgres implementation lives in pgstore (same
// adapter, same migration path — never a second store). Saves are
// conditional on Version (single-writer per version — concurrent
// drivers serialize, losers get ErrStaleCursor and redrive).
type CursorStore interface {
	Load(ctx context.Context, k CursorKey) (Cursor, error)
	Save(ctx context.Context, k CursorKey, c Cursor) error
}

// MemoryCursor is a concurrency-safe in-memory CursorStore.
type MemoryCursor struct {
	mu      sync.Mutex
	cursors map[CursorKey]Cursor
}

// NewMemoryCursor returns an empty store.
func NewMemoryCursor() *MemoryCursor {
	return &MemoryCursor{cursors: map[CursorKey]Cursor{}}
}

func (m *MemoryCursor) Load(_ context.Context, k CursorKey) (Cursor, error) {
	if err := k.Validate(); err != nil {
		return Cursor{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cursors[k]
	if !ok {
		return Cursor{}, ErrNoCursor
	}
	// Deep-copy Report: the store never aliases its bytes across
	// the boundary, either direction (M3 alias pin — Load copies
	// out, Save copies in).
	c.Report = append([]byte(nil), c.Report...)
	return c, nil
}

func (m *MemoryCursor) Save(_ context.Context, k CursorKey, c Cursor) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Copy in: later caller mutation of c.Report must not corrupt
	// the stored cursor (M3 alias pin, write direction).
	c.Report = append([]byte(nil), c.Report...)
	cur, ok := m.cursors[k]
	if !ok {
		if c.Version != 0 {
			return ErrStaleCursor
		}
		c.Version = 1
		m.cursors[k] = c
		return nil
	}
	if cur.Status == CursorCompleted || cur.Status == CursorCanceled ||
		cur.Status == CursorCancelRequested {
		return ErrTerminalCursor
	}
	if cur.Version != c.Version {
		return ErrStaleCursor
	}
	// Plain Save never writes cancel states: cancellation moves
	// exclusively through the lifecycle bundle (atomic with grant
	// check + K6 close). A normal writer attempting them is a bug.
	if c.Status == CursorCancelRequested || c.Status == CursorCanceled {
		return fmt.Errorf("kernel: cursor cancel states require the lifecycle bundle")
	}
	c.Version++
	m.cursors[k] = c
	return nil
}

// transitionCancel moves a cursor into/out of cancel states under
// the caller's bundle discipline (MemoryLifecycle holds the shared
// mutex; this method's own lock nests inside, consistent order).
// Version-conditional: mismatch returns the observed cursor with
// ErrStaleCursor (caller reloads and follows it). Already-at-target
// is idempotent success. Plain Save MUST NOT be used for cancel
// transitions (it refuses cancel states by policy); this method is
// the ONLY cancel-state writer.
func (m *MemoryCursor) transitionCancel(k CursorKey, expVersion int64, to string) (Cursor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.cursors[k]
	if !ok {
		return Cursor{}, ErrNoCursor
	}
	if cur.Version != expVersion {
		return cur, ErrStaleCursor
	}
	if cur.Status == to {
		return cur, nil
	}
	cur.Status = to
	cur.Version++
	m.cursors[k] = cur
	return cur, nil
}

// ensureCanceled creates a canceled cursor (version 1, empty report)
// if absent, else returns the existing record unchanged. Bundle-only
// like transitionCancel: the sole pre-emptive-cancel creator. Never
// resets an existing cursor.
func (m *MemoryCursor) ensureCanceled(k CursorKey) (Cursor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.cursors[k]; ok {
		return cur, nil
	}
	c := Cursor{Status: CursorCanceled, Version: 1, Report: []byte("{}")}
	m.cursors[k] = c
	return c, nil
}

// CursorSnapshotEntry is one batch cursor's observable state.
type CursorSnapshotEntry struct {
	Key    CursorKey
	Cursor Cursor
}

// Snapshot returns every cursor (dev/dry-run observability; not
// part of the CursorStore contract).
func (m *MemoryCursor) Snapshot() []CursorSnapshotEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]CursorSnapshotEntry, 0, len(m.cursors))
	for k, c := range m.cursors {
		out = append(out, CursorSnapshotEntry{Key: k, Cursor: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key.Tenant != out[j].Key.Tenant {
			return out[i].Key.Tenant < out[j].Key.Tenant
		}
		if out[i].Key.Namespace != out[j].Key.Namespace {
			return out[i].Key.Namespace < out[j].Key.Namespace
		}
		return out[i].Key.Batch < out[j].Key.Batch
	})
	return out
}

// itemsDigest pins resume identity: hex sha256 over uvarint
// length-prefixed item IDs in list order (the RU-C2 canonical
// recipe — never separator-joined strings, which alias reorderings
// and substitutions a bare count cannot see).
func itemsDigest(ids []string) string {
	var b []byte
	var tmp [binary.MaxVarintLen64]byte
	for _, id := range ids {
		n := binary.PutUvarint(tmp[:], uint64(len(id)))
		b = append(b, tmp[:n]...)
		b = append(b, id...)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// wrapErr prefixes a non-nil error (nil passes through, so
// errors.Join call sites stay readable).
func wrapErr(prefix string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

// emit appends one audit event; audit failure fails the enclosing
// operation (evidence is mandatory, not best-effort).
func emit(ctx context.Context, s *Stores, tenant, actor, action, outcome string, details map[string]string) error {
	return emitFull(ctx, s, tenant, actor, action, outcome, details, AuditRef{})
}

// AuditRef carries the M5 cross-reference fields for audited
// decisions (empty for events that need none). Exported: the atomic
// bundle contract (AtomicDecision) crosses package boundaries.
type AuditRef struct {
	Object      string
	Correlation string
	Provenance  string
	Digest      string
}

func emitFull(ctx context.Context, s *Stores, tenant, actor, action, outcome string, details map[string]string, ref AuditRef) error {
	if err := s.Audit.Append(ctx, audit.Event{
		Tenant: tenant, Actor: actor, Action: action, Outcome: outcome,
		Details: details, At: time.Now().UTC(),
		Object: ref.Object, CorrelationID: ref.Correlation,
		Provenance: ref.Provenance, Digest: ref.Digest,
	}); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}
