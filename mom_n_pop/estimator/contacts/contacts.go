// Package contacts implements Golden Path slice C: bounded contact
// import over minirun batch. Stable per-record IDs give
// per-record idempotency; the durable cursor gives
// resume-without-reprocessing; the input digest binds the batch
// to its evidence record.
package contacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
)

// Contact is one importable record (stable ID within the tenant).
type Contact struct {
	ID    string
	Name  string
	Email string
	Phone string
}

// Sink persists committed contacts (app-owned).
type Sink interface {
	Put(ctx context.Context, tenant string, c Contact) error
	// List returns up to limit contacts for tenant, in ID order.
	// Empty tenants and non-positive limits fail.
	List(ctx context.Context, tenant string, limit int) ([]Contact, error)
}

// MemorySink is the reference in-process Sink.
type MemorySink struct {
	mu   sync.Mutex
	rows map[string]Contact
}

// NewMemorySink returns an empty reference sink.
func NewMemorySink() *MemorySink {
	return &MemorySink{rows: map[string]Contact{}}
}

// Put stores one contact (validates ID presence).
func (m *MemorySink) Put(ctx context.Context, tenant string, c Contact) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if tenant == "" || c.ID == "" {
		return errors.New("contacts: tenant and contact ID required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[tenant+"/"+c.ID] = c
	return nil
}

// List returns the tenant's contacts in ID order.
func (m *MemorySink) List(ctx context.Context, tenant string, limit int) ([]Contact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tenant == "" {
		return nil, errors.New("contacts: tenant required")
	}
	if limit <= 0 {
		return nil, errors.New("contacts: positive limit required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Contact
	for k, c := range m.rows {
		if len(k) > len(tenant) && k[:len(tenant)] == tenant && k[len(tenant)] == '/' {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Count reports stored contacts for tenant (test/ops introspection).
func (m *MemorySink) Count(tenant string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k := range m.rows {
		if len(k) > len(tenant) && k[:len(tenant)] == tenant && k[len(tenant)] == '/' {
			n++
		}
	}
	return n
}

// digestOf binds the batch input (canonical JSON over the ordered
// records — same input always yields the same digest).
func digestOf(contacts []Contact) string {
	raw, _ := json.Marshal(contacts)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Import runs one bounded import batch: items carry stable contact
// IDs (per-record idempotency across resumes) under caller batchID
// in the contacts namespace; on terminal completion an audit
// evidence record binds batchID to the input digest. Tenant
// derives from identity (single source of truth).
func Import(ctx context.Context, s *minirun.Stores, sink Sink, ev evidence.Store, actor, batchID string, contacts []Contact, pol minirun.BatchPolicy) (minirun.BatchReport, error) {
	var zero minirun.BatchReport
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return zero, err
	}
	if actor == "" || batchID == "" {
		return zero, errors.New("contacts: actor and batch ID required")
	}
	items := make([]minirun.Item, 0, len(contacts))
	byID := make(map[string]Contact, len(contacts))
	for i, c := range contacts {
		if c.ID == "" {
			// Fail closed before anything runs (minirun also
			// refuses empty IDs; we name the record).
			return zero, fmt.Errorf("contacts: record %d has empty ID", i)
		}
		if _, dup := byID[c.ID]; dup {
			return zero, fmt.Errorf("contacts: duplicate ID %q", c.ID)
		}
		byID[c.ID] = c
		payload, _ := json.Marshal(c)
		items = append(items, minirun.Item{ID: c.ID, Payload: payload})
	}
	rep, _, err := minirun.RunBatch(ctx, s, tenant, "contacts", batchID, items, pol, actor,
		func(_ minirun.HandlerCtx, it minirun.Item) error {
			c, ok := byID[it.ID]
			if !ok {
				return fmt.Errorf("contacts: unknown item %q", it.ID)
			}
			return sink.Put(ctx, tenant, c)
		})
	if err != nil {
		return rep, err
	}
	digest := digestOf(contacts)
	if aerr := ev.Append(ctx, evidence.Record{
		Tenant: tenant, Key: batchID, Layer: evidence.LayerAudit,
		Decision: fmt.Sprintf("completed=%d failed=%d", rep.Completed, rep.Failed),
		Reason:   digest, At: time.Now().UTC(),
	}); aerr != nil {
		return rep, aerr
	}
	return rep, nil
}
