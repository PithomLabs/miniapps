// Package receipts implements Kernel K8: durable evidence of each
// effect attempt. A receipt is the immutable record that attempt N
// of an operation ran and produced an outcome with provider
// references; the journal (K5) owns lifecycle transitions, receipts
// own the per-attempt paper trail. Write-once per (operation,
// attempt): replays read, never rewrite.
package receipts

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Limits (engineering bounds).
const MaxKeyLen = 256

// Key identifies one attempt's receipt slot: the journaled
// operation plus the 1-based attempt number.
type Key struct {
	Tenant    string
	Namespace string
	Op        string
	Attempt   int
}

// Validate rejects malformed keys (attempt numbering starts at 1).
func (k Key) Validate() error {
	for _, f := range []struct {
		name, value string
	}{{"tenant", k.Tenant}, {"namespace", k.Namespace}, {"op", k.Op}} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("kernel: receipt %s required", f.name)
		}
		if len(f.value) > MaxKeyLen || strings.ContainsRune(f.value, 0) {
			return fmt.Errorf("kernel: receipt %s malformed", f.name)
		}
	}
	if k.Attempt < 1 {
		return fmt.Errorf("kernel: receipt attempt must be >= 1")
	}
	return nil
}

// Receipt is one immutable attempt record: Actor attributes the
// decision; Digest is the canonical content digest
// (op→attempt→outcome→evidence) the audit cross-links.
type Receipt struct {
	Outcome  string
	Evidence map[string]string
	At       time.Time
	Actor    string
	Digest   string
}

// isHex64 reports whether s is a 64-char lowercase hex digest.
func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Validate rejects malformed receipts. Outcome is required;
// evidence carries provider references and outcome data only; actor
// and digest validate by shape when present.
func (r Receipt) Validate() error {
	if strings.TrimSpace(r.Outcome) == "" {
		return fmt.Errorf("kernel: receipt outcome required")
	}
	if len(r.Outcome) > MaxKeyLen || strings.ContainsRune(r.Outcome, 0) {
		return fmt.Errorf("kernel: receipt outcome malformed")
	}
	if len(r.Actor) > MaxKeyLen || strings.ContainsRune(r.Actor, 0) {
		return fmt.Errorf("kernel: receipt actor malformed")
	}
	if r.Digest != "" && !isHex64(r.Digest) {
		return fmt.Errorf("kernel: receipt digest must be 64-hex")
	}
	for k, v := range r.Evidence {
		if len(k) > MaxKeyLen || len(v) > 16384 ||
			strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
			return fmt.Errorf("kernel: receipt evidence %q malformed", k)
		}
	}
	if r.At.IsZero() {
		return fmt.Errorf("kernel: receipt timestamp required")
	}
	return nil
}

// Store is the K8 contract. Implementations: the canonical Postgres
// store (pgstore, same adapter as K4/K5/K6) for production; Memory
// for tests.
type Store interface {
	// Append records one attempt's receipt. Write-once: a second
	// append for the same key fails (replays must read, and
	// divergent rewrites indicate a fencing bug upstream).
	Append(ctx context.Context, k Key, r Receipt) error
	// List returns an operation's receipts in attempt order.
	List(ctx context.Context, tenant, namespace, op string) ([]Receipt, error)
}

// ErrDuplicateReceipt reports a second append for one attempt.
var ErrDuplicateReceipt = fmt.Errorf("kernel: receipt already recorded")

// Memory is a concurrency-safe in-memory Store for tests.
type Memory struct {
	mu      sync.Mutex
	records map[Key]Receipt
}

// NewMemory returns an empty Store.
func NewMemory() *Memory {
	return &Memory{records: map[Key]Receipt{}}
}

func (m *Memory) Append(_ context.Context, k Key, r Receipt) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[k]; ok {
		return ErrDuplicateReceipt
	}
	cp := r
	cp.Evidence = make(map[string]string, len(r.Evidence))
	for ek, ev := range r.Evidence {
		cp.Evidence[ek] = ev
	}
	m.records[k] = cp
	return nil
}

func (m *Memory) List(_ context.Context, tenant, namespace, op string) ([]Receipt, error) {
	type pair struct {
		n int
		r Receipt
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var found []pair
	for k, r := range m.records {
		if k.Tenant == tenant && k.Namespace == namespace && k.Op == op {
			found = append(found, pair{k.Attempt, r})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].n < found[j].n })
	out := make([]Receipt, 0, len(found))
	for _, p := range found {
		cp := p.r
		cp.Evidence = make(map[string]string, len(p.r.Evidence))
		for k, v := range p.r.Evidence {
			cp.Evidence[k] = v
		}
		out = append(out, cp)
	}
	return out, nil
}

// SnapshotEntry is one recorded receipt with its slot.
type SnapshotEntry struct {
	Key     Key
	Receipt Receipt
}

// Snapshot returns every receipt (dev/dry-run observability; not
// part of the Store contract).
func (m *Memory) Snapshot() []SnapshotEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SnapshotEntry
	for k, r := range m.records {
		out = append(out, SnapshotEntry{Key: k, Receipt: r})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key.Tenant != out[j].Key.Tenant {
			return out[i].Key.Tenant < out[j].Key.Tenant
		}
		if out[i].Key.Namespace != out[j].Key.Namespace {
			return out[i].Key.Namespace < out[j].Key.Namespace
		}
		if out[i].Key.Op != out[j].Key.Op {
			return out[i].Key.Op < out[j].Key.Op
		}
		return out[i].Key.Attempt < out[j].Key.Attempt
	})
	return out
}
