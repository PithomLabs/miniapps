// Package evidence: implementation. Layered run/decision/refusal
// records with tamper-evident digests; see doc.go.
package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Layer separates audit (K4-anchored), receipts (K8-anchored), and
// diagnostics (telemetry). Queries match layers exactly: telemetry
// can never satisfy an audit query, by construction.
type Layer string

const (
	LayerAudit      Layer = "audit"
	LayerReceipt    Layer = "receipt"
	LayerDiagnostic Layer = "diagnostic"
)

// Record is one evidence entry. Digest is assigned on Append.
type Record struct {
	Tenant   string
	Key      string
	Layer    Layer
	Decision string
	Reason   string
	At       time.Time
	Digest   string
}

func (r Record) validate() error {
	if r.Tenant == "" {
		return errors.New("evidence: tenant required")
	}
	if r.Key == "" {
		return errors.New("evidence: key required")
	}
	switch r.Layer {
	case LayerAudit, LayerReceipt, LayerDiagnostic:
		return nil
	default:
		return fmt.Errorf("evidence: invalid layer %q", r.Layer)
	}
}

// normTime pins timestamps to microsecond UTC: PostgreSQL
// timestamptz cannot round-trip Go nanoseconds, so every backend
// stores (and digests) the truncated instant — digests stay
// identical across backends and Verify holds after a PG round-trip.
func normTime(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

// digestOf computes the tamper-evidence digest (all fields).
func digestOf(r Record) string {
	sum := sha256.Sum256([]byte(
		string(r.Layer) + "\x00" + r.Tenant + "\x00" + r.Key + "\x00" +
			r.Decision + "\x00" + r.Reason + "\x00" + normTime(r.At).Format(time.RFC3339Nano)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Verify reports whether r's digest matches its content.
func Verify(r Record) bool {
	if r.Digest == "" {
		return false
	}
	return r.Digest == digestOf(r)
}

// Filter selects records (tenant always required; layer selects
// exactly; empty key matches all keys).
type Filter struct {
	Tenant string
	Layer  Layer
	Key    string
}

// Store persists evidence records. Apps implement this over their
// own database and prove parity via Conformance.
type Store interface {
	Append(ctx context.Context, r Record) error
	Query(ctx context.Context, f Filter) ([]Record, error)
}

// Memory is the reference in-process Store (tests, dev, and the
// conformance baseline — never production evidence).
type Memory struct {
	mu   sync.Mutex
	rows []Record
}

// NewMemory returns an empty reference store.
func NewMemory() *Memory { return &Memory{} }

func (m *Memory) Append(ctx context.Context, r Record) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.validate(); err != nil {
		return err
	}
	if r.At.IsZero() {
		r.At = time.Now().UTC()
	}
	r.At = normTime(r.At)
	r.Digest = digestOf(r)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, r)
	return nil
}

func (m *Memory) Query(ctx context.Context, f Filter) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Tenant == "" {
		return nil, errors.New("evidence: filter tenant required")
	}
	if f.Layer != "" {
		switch f.Layer {
		case LayerAudit, LayerReceipt, LayerDiagnostic:
		default:
			return nil, fmt.Errorf("evidence: invalid filter layer %q", f.Layer)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Record
	for _, r := range m.rows {
		if r.Tenant != f.Tenant {
			continue
		}
		if f.Layer != "" && r.Layer != f.Layer {
			continue
		}
		if f.Key != "" && r.Key != f.Key {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// Conformance proves a Store behaves like the reference: append/
// query round-trip, exact layer fencing, digest verification,
// fail-closed validation. Apps run this against their own
// adapters (callers: name the subtest after the backend). Tag
// namespaces tenants so reruns against a persistent backend never
// see older rows.
func Conformance(t interface {
	Helper()
	Fatalf(string, ...any)
}, tag string, fresh func() Store,
) {
	t.Helper()
	ctx := context.Background()
	st := fresh()
	tn := "c-" + tag
	must := func(err error, what string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s failed: %v", what, err)
		}
	}
	must(st.Append(ctx, Record{Tenant: tn, Key: "a1", Layer: LayerAudit, Decision: "allow"}), "append audit")
	must(st.Append(ctx, Record{Tenant: tn, Key: "d1", Layer: LayerDiagnostic, Decision: "info"}), "append diagnostic")
	got, err := st.Query(ctx, Filter{Tenant: tn, Layer: LayerAudit})
	must(err, "query audit")
	if len(got) != 1 || got[0].Key != "a1" || !Verify(got[0]) {
		t.Fatalf("audit query = %+v", got)
	}
	if err := st.Append(ctx, Record{Tenant: tn, Key: "x"}); err == nil {
		t.Fatalf("invalid record accepted")
	}
	if _, err := st.Query(ctx, Filter{}); err == nil {
		t.Fatalf("empty filter accepted")
	}
}
