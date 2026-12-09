// Package audit implements Kernel K4: a structured local audit/
// evidence sink for Miniapp actions. Events are append-only facts
// about what the Miniapp did; the sink never updates or deletes.
// This is the Miniapp's own authority domain — distinct from
// Studio's control-plane audit, with no shared tables or services.
package audit

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Limits (engineering bounds).
const (
	MaxFieldLen  = 1024
	MaxDetailLen = 16384
)

// Event is one attributable Miniapp fact: tenant/actor/action/
// outcome/at stay required; Object names what the event is about,
// CorrelationID traces it across retries and adoptions, Provenance
// names the recording code path, and Digest cross-references the
// content digest (e.g. the K8 receipt digest for effect decisions).
type Event struct {
	Tenant        string
	Actor         string
	Action        string
	Outcome       string
	Details       map[string]string
	At            time.Time
	Object        string
	CorrelationID string
	Provenance    string
	Digest        string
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

// Validate rejects malformed events. Tenant/actor/action/outcome/at
// stay required; details keys and values are bounded (identities and
// outcome data only — never token bytes; callers own that rule and
// kerneltest pins it). The M5 fields validate by shape when present:
// digest must be 64-hex (never a truncated or decorated hash),
// object/correlation/provenance bounded and NUL-free.
func (e Event) Validate() error {
	for _, f := range []struct {
		name, value string
	}{{"tenant", e.Tenant}, {"actor", e.Actor}, {"action", e.Action}, {"outcome", e.Outcome}} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("kernel: audit %s required", f.name)
		}
		if len(f.value) > MaxFieldLen || strings.ContainsRune(f.value, 0) {
			return fmt.Errorf("kernel: audit %s malformed", f.name)
		}
	}
	for _, f := range []struct {
		name, value string
	}{{"object", e.Object}, {"correlation", e.CorrelationID}, {"provenance", e.Provenance}} {
		if len(f.value) > MaxFieldLen || strings.ContainsRune(f.value, 0) {
			return fmt.Errorf("kernel: audit %s malformed", f.name)
		}
	}
	if e.Digest != "" && !isHex64(e.Digest) {
		return fmt.Errorf("kernel: audit digest must be 64-hex")
	}
	total := 0
	for k, v := range e.Details {
		if len(k) > MaxFieldLen || len(v) > MaxDetailLen ||
			strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
			return fmt.Errorf("kernel: audit detail %q malformed", k)
		}
		total += len(k) + len(v)
	}
	if total > 65536 {
		return fmt.Errorf("kernel: audit details too large")
	}
	if e.At.IsZero() {
		return fmt.Errorf("kernel: audit timestamp required")
	}
	return nil
}

// Sink appends events. Implementations: the canonical Postgres sink
// (pgstore) for production; Memory for tests and CLIs without a DB.
type Sink interface {
	Append(ctx context.Context, e Event) error
}

// Memory is a concurrency-safe in-memory Sink for tests. Events
// returns a copy in append order.
type Memory struct {
	mu     sync.Mutex
	events []Event
}

// Append implements Sink (validates first — invalid events are
// programming errors and fail loudly, never half-recorded).
func (m *Memory) Append(_ context.Context, e Event) error {
	if err := e.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := e
	cp.Details = make(map[string]string, len(e.Details))
	for k, v := range e.Details {
		cp.Details[k] = v
	}
	m.events = append(m.events, cp)
	return nil
}

// Events returns appended events in order. Each Details map is a
// fresh copy: callers can never mutate the sink through a returned
// event (M3 alias pin — pg returns fresh rows by construction).
func (m *Memory) Events() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Event, len(m.events))
	for i, e := range m.events {
		cp := e
		cp.Details = make(map[string]string, len(e.Details))
		for k, v := range e.Details {
			cp.Details[k] = v
		}
		out[i] = cp
	}
	return out
}

// SortedKeys renders detail keys deterministically (evidence helper).
func SortedKeys(details map[string]string) []string {
	keys := make([]string, 0, len(details))
	for k := range details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
