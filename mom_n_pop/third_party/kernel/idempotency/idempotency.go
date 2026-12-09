// Package idempotency implements Kernel K6: stable business-operation
// identity with first-writer-wins claiming and durable result replay.
// Retrying an operation with the same key returns the original
// outcome instead of re-executing — the foundation every at-least-once
// caller (ticks, batches, retries, human re-runs) builds on.
//
// Fenced leases (RU-R1): every claim carries a generation, a lease,
// and a claimed-at. Crashed winners stop renewing; a duplicate takes
// over ONLY expired leases (Adopt, single-winner); the old worker
// observes the generation bump through its Fence handle and stands
// down WITHOUT recording or calling. Age alone is never fencing —
// only the generation decides who may act.
//
// Clocks: Postgres evaluates lease expiry with now() INSIDE single
// conditional statements (no Go timestamp enters the decision —
// worker-local skew cannot cause premature adoption). Memory takes
// an injected clock (wall by default, manual in tests).
package idempotency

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
)

// Limits (engineering bounds).
const MaxKeyLen = 256

// Key identifies one business operation: tenant + caller-chosen
// namespace (one per Miniapp workflow, e.g. "lead-ingest") + the
// caller-supplied stable key (message ID, idempotency token).
type Key struct {
	Tenant    string
	Namespace string
	Key       string
}

// Validate rejects malformed keys. Empty parts never claim.
func (k Key) Validate() error {
	for _, f := range []struct {
		name, value string
	}{{"tenant", k.Tenant}, {"namespace", k.Namespace}, {"key", k.Key}} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("kernel: idempotency %s required", f.name)
		}
		if len(f.value) > MaxKeyLen || strings.ContainsRune(f.value, 0) {
			return fmt.Errorf("kernel: idempotency %s malformed", f.name)
		}
	}
	return nil
}

// Outcome records a claimed key's state: InProgress while the winner
// executes (no Completed/Failed set), then Completed with the
// immutable result bytes, or Failed with a terminal error string.
// Generation/LeaseUntil/ClaimedAt are the fence: LeaseUntil bounds
// the winner's hold (duplicates may Adopt past it); Generation
// fences stale workers (a new generation means stand down).
// Crashed winners recover through Adopt + Renew (never raw SQL and
// never caller-invented age checks — age alone is not fencing).
type Outcome struct {
	Completed  bool
	Result     []byte
	Failed     bool
	ErrText    string
	Generation int64
	LeaseUntil time.Time
	ClaimedAt  time.Time
}

// Store is the idempotency contract. Implementations: the canonical
// Postgres store (pgstore) for production; Memory for tests.
type Store interface {
	// Claim attempts first-writer ownership with a lease of ttl
	// (ttl must be positive — unbounded claims never issue). held
	// means this caller won and must execute (renewing while it
	// runs); held=false means another claim exists — the returned
	// outcome describes it (decided: read instead of executing;
	// in-progress: await or Adopt past expiry).
	Claim(ctx context.Context, k Key, ttl time.Duration) (held bool, out Outcome, err error)
	// Complete records the winner's immutable result. Second
	// completions fail (result is write-once).
	Complete(ctx context.Context, k Key, result []byte) error
	// Fail records a terminal failure for the key.
	Fail(ctx context.Context, k Key, errText string) error
	// Lookup returns the current outcome or ErrNoClaim.
	Lookup(ctx context.Context, k Key) (Outcome, error)
	// Adopt takes over an expired, undecided claim (single-winner
	// via conditional generation bump) and returns the new lease.
	// Decided claims are NOT adopted: the recorded outcome returns
	// with ErrAlreadyDecided (read it, never re-fire). Unexpired
	// claims refuse with ErrLeaseHeld; unknown keys with ErrNoClaim.
	Adopt(ctx context.Context, k Key, ttl time.Duration) (Outcome, error)
	// Renew extends the lease iff generation matches. Stale holders
	// get ErrFenced (stand down); decided claims get
	// ErrAlreadyDecided; unknown keys get ErrNoClaim.
	Renew(ctx context.Context, k Key, generation int64, ttl time.Duration) error
}

// ErrNoClaim reports a key with no claim.
var ErrNoClaim = fmt.Errorf("kernel: no such idempotency claim")

// ErrLeaseHeld reports an adoption attempt on a live lease: another
// worker still owns the key.
var ErrLeaseHeld = fmt.Errorf("kernel: idempotency lease still held")

// ErrAlreadyDecided reports an adoption/renewal attempt on a decided
// claim: the outcome stands, read it instead of acting.
var ErrAlreadyDecided = fmt.Errorf("kernel: idempotency claim already decided")

// ErrFenced reports a stale generation: another worker adopted the
// key. The caller must stand down WITHOUT recording or calling.
var ErrFenced = fmt.Errorf("kernel: idempotency generation fenced")

// Fence is the cooperative stand-down handle bound to one
// (key, generation): Check verifies the holder still owns its
// generation. It satisfies minirun.Checker structurally (asserted in
// minirun — this package never imports upward, so no cycle).
type Fence struct {
	store      Store
	key        Key
	generation int64
}

// NewFence binds a fence handle. The store is consulted on every
// Check (no caching — staleness must surface immediately).
func NewFence(store Store, k Key, generation int64) Fence {
	return Fence{store: store, key: k, generation: generation}
}

// Generation returns the bound generation (test introspection).
func (f Fence) Generation() int64 { return f.generation }

// Check verifies live generation. nil means still owner; any error
// (fenced, vanished key, store failure) means stand down — never
// record, never call, never retry blindly.
func (f Fence) Check(ctx context.Context) error {
	out, err := f.store.Lookup(ctx, f.key)
	if err != nil {
		return fmt.Errorf("kernel: fence check: %w", err)
	}
	if out.Generation != f.generation {
		return ErrFenced
	}
	return nil
}

// Join composes collision-free compound keys: each segment escapes
// `%` → `%25` then `/` → `%2F`, segments join with `/`. Total over
// arbitrary segments (empty, unicode, %-heavy, separator-bearing
// all safe) — separator injection cannot alias two distinct inputs.
func Join(parts ...string) string {
	esc := make([]string, len(parts))
	for i, p := range parts {
		esc[i] = strings.ReplaceAll(strings.ReplaceAll(p, "%", "%25"), "/", "%2F")
	}
	return strings.Join(esc, "/")
}

// ProviderKey derives the stable provider idempotency key for one
// operation: the FULL identity (tenant/namespace/key), escaped.
// Bare operation keys MUST NOT reach providers (cross-tenant
// collisions would deduplicate unrelated operations).
func ProviderKey(tenant, namespace, key string) string {
	return Join(tenant, namespace, key)
}

// IdempotencyKeys declares a provider adapter's idempotency-key
// support. The zero value is None (fail closed): undeclared
// providers are treated as keyless. Adapters are userland; they
// declare through this vocabulary and the reconciler enforces it.
type IdempotencyKeys int

const (
	// IdempotencyNone: the provider ignores idempotency keys (or
	// declares nothing). Retries risk duplicates; reconciliation
	// requires authoritative absence or owner attestation.
	IdempotencyNone IdempotencyKeys = iota
	// IdempotencyBestEffort: the provider accepts keys without a
	// documented guarantee. Treated as None for authorization
	// (hope is not a guarantee); the distinction documents intent.
	IdempotencyBestEffort
	// IdempotencySupported: the provider documents same-key
	// deduplication. Safe re-fire under the identical key.
	IdempotencySupported
)

// EvidenceType classifies provider reconciliation evidence for one
// UNKNOWN operation. The userland adapter classifies its provider's
// verbatim response into exactly one type (its contract tests pin
// the classification); the Kernel enforces what each type
// authorizes. Kernel mechanics, provider semantics — never mixed.
type EvidenceType int

const (
	// EvidenceIdempotentSafe: the provider honors idempotency keys
	// and accepts the same key (safe re-fire under it).
	EvidenceIdempotentSafe EvidenceType = iota + 1
	// EvidenceAuthoritativeAbsent: the provider supplies a FINALITY
	// GUARANTEE for the queried key — a statement covering
	// previously submitted in-flight requests, not a bare
	// "not found" (which proves nothing about in-flight work).
	EvidenceAuthoritativeAbsent
	// EvidenceOwnerAttested: no finality obtainable; the owner
	// explicitly attests duplicate-application is acceptable for
	// this exact operation (bounded, single-purpose, recorded).
	EvidenceOwnerAttested
)

// OwnerAttestation binds a duplicate-risk acceptance to ONE exact
// operation. It is single-purpose evidence, never reusable standing
// authority: the operation, provider, exact params digest, and
// attempt window must all match at reconcile time.
type OwnerAttestation struct {
	Tenant       string
	Namespace    string
	Op           string
	Provider     string
	ParamsDigest string // hex sha256 over the canonical params (binds amount/recipient/...)
	FirstAttempt int    // journal attempt number this attestation was issued for
	MaxAttempts  int    // additional attempts authorized (explicitly bounded)
	AttestedBy   string
	Note         string
}

// ReconcileEvidence is one provider evidence transcript for an
// UNKNOWN operation: the adapter's classification plus the verbatim
// provider response (or attestation record). Evaluate decides what
// it authorizes; the transcript persists verbatim in the
// reconciliation record for audit.
type ReconcileEvidence struct {
	Provider    string
	Key         string // the idempotency key queried
	Type        EvidenceType
	Transcript  string // verbatim (required — evidence without bytes is hearsay)
	Attestation *OwnerAttestation
}

// ReconcileInput carries everything Evaluate needs beyond the
// evidence itself: the exact operation, the adapter's key-support
// declaration, the exact effect params, the current attempt number,
// and the quiescence state (fence advancement + grant expiry).
type ReconcileInput struct {
	Tenant         string
	Namespace      string
	Op             string
	ProviderCaps   IdempotencyKeys
	Params         map[string]string
	CurrentAttempt int
	FenceAdvanced  bool
	LeaseExpired   bool
}

// DigestParams canonicalizes effect params (sorted keys, uvarint
// length-prefixed fields — the RU-C2 recipe) and returns the hex
// sha256. The attestation binds this digest; DoReconcile recomputes
// it from live params (amount/recipient drift refuses).
func DigestParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b []byte
	var tmp [binary.MaxVarintLen64]byte
	put := func(s string) {
		n := binary.PutUvarint(tmp[:], uint64(len(s)))
		b = append(b, tmp[:n]...)
		b = append(b, s...)
	}
	for _, k := range keys {
		put(k)
		put(params[k])
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Precheck validates everything except quiescence: type, transcript
// presence, capability declarations, and attestation binding. Pure
// and side-effect-free — reconcilers run it BEFORE touching stores
// so malformed evidence never churns fences.
func (e ReconcileEvidence) Precheck(in ReconcileInput) error {
	if strings.TrimSpace(e.Transcript) == "" {
		return fmt.Errorf("kernel: reconcile: evidence transcript required")
	}
	switch e.Type {
	case EvidenceIdempotentSafe:
		if in.ProviderCaps != IdempotencySupported {
			return fmt.Errorf("kernel: reconcile: provider does not document idempotency-key support (safe re-fire refused)")
		}
		return nil
	case EvidenceAuthoritativeAbsent:
		return nil
	case EvidenceOwnerAttested:
		a := e.Attestation
		if a == nil {
			return fmt.Errorf("kernel: reconcile: owner attestation missing")
		}
		if a.Tenant != in.Tenant || a.Namespace != in.Namespace || a.Op != in.Op {
			return fmt.Errorf("kernel: reconcile: attestation binds another operation")
		}
		if a.Provider != e.Provider {
			return fmt.Errorf("kernel: reconcile: attestation binds another provider")
		}
		if a.ParamsDigest == "" || a.ParamsDigest != DigestParams(in.Params) {
			return fmt.Errorf("kernel: reconcile: attestation params mismatch (amount/recipient drift?)")
		}
		if a.MaxAttempts < 1 {
			return fmt.Errorf("kernel: reconcile: attestation authorizes no attempts")
		}
		if in.CurrentAttempt < a.FirstAttempt || in.CurrentAttempt-a.FirstAttempt >= a.MaxAttempts {
			return fmt.Errorf("kernel: reconcile: attestation attempt window exhausted")
		}
		if strings.TrimSpace(a.AttestedBy) == "" {
			return fmt.Errorf("kernel: reconcile: attestation lacks an attestor")
		}
		return nil
	default:
		return fmt.Errorf("kernel: reconcile: unknown evidence type %d", e.Type)
	}
}

// Evaluate decides what one evidence transcript authorizes. It
// returns the reconciliation record (verbatim transcript plus the
// marking) or a refusal. Refusals keep the operation UNKNOWN —
// callers never retry on refusal. Owner approval alone authorizes
// NOTHING here: approval selects the reconciliation path, only
// qualifying evidence authorizes the retry.
func (e ReconcileEvidence) Evaluate(in ReconcileInput) (record string, err error) {
	if err := e.Precheck(in); err != nil {
		return "", err
	}
	switch e.Type {
	case EvidenceIdempotentSafe:
		return "idempotent-safe retry authorized; transcript: " + e.Transcript, nil
	case EvidenceAuthoritativeAbsent:
		if !in.FenceAdvanced || !in.LeaseExpired {
			return "", fmt.Errorf("kernel: reconcile: quiescence not established (need fence advancement + grant expiry)")
		}
		return "authoritative-absent retry authorized; transcript: " + e.Transcript, nil
	case EvidenceOwnerAttested:
		a := e.Attestation
		return fmt.Sprintf("duplicate-risk-accepted by %s (attempt %d of %d+%d); transcript: %s",
			a.AttestedBy, in.CurrentAttempt, a.FirstAttempt, a.MaxAttempts, e.Transcript), nil
	default:
		return "", fmt.Errorf("kernel: reconcile: unknown evidence type %d", e.Type)
	}
}

// record is one Memory entry.
type record struct {
	completed  bool
	failed     bool
	result     []byte
	errText    string
	generation int64
	leaseUntil time.Time
	claimedAt  time.Time
}

// Memory is a concurrency-safe in-memory Store for tests.
type Memory struct {
	mu      sync.Mutex
	records map[Key]*record
	now     func() time.Time
}

// NewMemory returns an empty Store on the wall clock.
func NewMemory() *Memory {
	return &Memory{records: map[Key]*record{}, now: time.Now}
}

// NewMemoryWithClock returns an empty Store on an injected clock
// (clock-skew suites drive expiry deterministically through this).
func NewMemoryWithClock(now func() time.Time) *Memory {
	if now == nil {
		now = time.Now
	}
	return &Memory{records: map[Key]*record{}, now: now}
}

func outcomeOf(r *record) Outcome {
	return Outcome{
		Completed: r.completed, Result: append([]byte(nil), r.result...),
		Failed: r.failed, ErrText: r.errText,
		Generation: r.generation, LeaseUntil: r.leaseUntil, ClaimedAt: r.claimedAt,
	}
}

func (m *Memory) Claim(_ context.Context, k Key, ttl time.Duration) (bool, Outcome, error) {
	var zero Outcome
	if err := k.Validate(); err != nil {
		return false, zero, err
	}
	if ttl <= 0 {
		return false, zero, fmt.Errorf("kernel: idempotency ttl must be positive")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.records[k]; ok {
		return false, outcomeOf(r), nil
	}
	now := m.now().UTC()
	r := &record{generation: 1, leaseUntil: now.Add(ttl), claimedAt: now}
	m.records[k] = r
	return true, outcomeOf(r), nil
}

func (m *Memory) Complete(_ context.Context, k Key, result []byte) error {
	if err := k.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[k]
	if !ok {
		return ErrNoClaim
	}
	if r.completed || r.failed {
		return fmt.Errorf("kernel: idempotency result already recorded")
	}
	r.completed = true
	r.result = append([]byte(nil), result...)
	return nil
}

func (m *Memory) Fail(_ context.Context, k Key, errText string) error {
	if err := k.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[k]
	if !ok {
		return ErrNoClaim
	}
	if r.completed || r.failed {
		return fmt.Errorf("kernel: idempotency result already recorded")
	}
	r.failed = true
	r.errText = errText
	return nil
}

func (m *Memory) Lookup(_ context.Context, k Key) (Outcome, error) {
	var zero Outcome
	if err := k.Validate(); err != nil {
		return zero, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[k]
	if !ok {
		return zero, ErrNoClaim
	}
	return outcomeOf(r), nil
}

func (m *Memory) Adopt(_ context.Context, k Key, ttl time.Duration) (Outcome, error) {
	var zero Outcome
	if err := k.Validate(); err != nil {
		return zero, err
	}
	if ttl <= 0 {
		return zero, fmt.Errorf("kernel: idempotency ttl must be positive")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[k]
	if !ok {
		return zero, ErrNoClaim
	}
	now := m.now().UTC()
	if r.completed || r.failed {
		return outcomeOf(r), ErrAlreadyDecided
	}
	if r.leaseUntil.After(now) {
		return zero, ErrLeaseHeld
	}
	r.generation++
	r.leaseUntil = now.Add(ttl)
	return outcomeOf(r), nil
}

func (m *Memory) Renew(_ context.Context, k Key, generation int64, ttl time.Duration) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if ttl <= 0 {
		return fmt.Errorf("kernel: idempotency ttl must be positive")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[k]
	if !ok {
		return ErrNoClaim
	}
	if r.completed || r.failed {
		return ErrAlreadyDecided
	}
	if r.generation != generation {
		return ErrFenced
	}
	r.leaseUntil = m.now().UTC().Add(ttl)
	return nil
}

// SnapshotEntry is one claim's observable state (results included —
// dry-run goldens prove payloads, not just key presence).
type SnapshotEntry struct {
	Key        Key
	Completed  bool
	Failed     bool
	Result     []byte
	ErrText    string
	Generation int64
}

// Snapshot returns every claim with its result (dev/dry-run
// observability; not part of the Store contract).
func (m *Memory) Snapshot() []SnapshotEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SnapshotEntry, 0, len(m.records))
	for k, r := range m.records {
		out = append(out, SnapshotEntry{
			Key: k, Completed: r.completed, Failed: r.failed,
			Result: append([]byte(nil), r.result...), ErrText: r.errText,
			Generation: r.generation,
		})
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
