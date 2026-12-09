// Package lead implements Golden Path slice A: validated lead
// lookup. Reads run under the caller's identity (tenant-scoped)
// and record audit evidence. Storage is a narrow interface:
// MemoryStore for tests/dev, app-owned Postgres in production.
package lead

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
)

// Lead is one validated customer lead.
type Lead struct {
	ID      string
	Tenant  string
	Name    string
	Address string
	Phone   string
	Email   string
}

// ErrNotFound reports unknown IDs (tenant-scoped: foreign IDs
// are indistinguishable from missing ones).
var ErrNotFound = errors.New("lead: not found")

// Store persists leads per tenant. Tenant always derives from
// the ambient identity (single source of truth); there is no
// tenant parameter to get wrong.
type Store interface {
	Create(ctx context.Context, l Lead) (Lead, error)
	Get(ctx context.Context, id string) (Lead, error)
	// List returns up to limit leads for the ambient tenant, in
	// creation order. Non-positive limits fail.
	List(ctx context.Context, limit int) ([]Lead, error)
}

// MemoryStore is the reference in-process Store.
type MemoryStore struct {
	mu   sync.Mutex
	rows map[string]Lead
	seq  int64
}

// NewMemoryStore returns an empty reference store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{rows: map[string]Lead{}}
}

func (m *MemoryStore) Create(ctx context.Context, l Lead) (Lead, error) {
	if err := ctx.Err(); err != nil {
		return Lead{}, err
	}
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return Lead{}, err
	}
	if l.Name == "" {
		return Lead{}, errors.New("lead: name required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	l.ID = tenant + "/lead-" + itoa(m.seq)
	l.Tenant = tenant
	m.rows[l.ID] = l
	return l, nil
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// List returns the ambient tenant's leads in creation order (IDs
// embed the creation sequence, so ID order is creation order).
func (m *MemoryStore) List(ctx context.Context, limit int) ([]Lead, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, errors.New("lead: positive limit required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Lead
	for _, l := range m.rows {
		if l.Tenant == tenant {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) Get(ctx context.Context, id string) (Lead, error) {
	if err := ctx.Err(); err != nil {
		return Lead{}, err
	}
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return Lead{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.rows[id]
	if !ok || l.Tenant != tenant {
		return Lead{}, ErrNotFound
	}
	return l, nil
}

// GetLead is the slice-A use case: tenant-scoped validated read
// with an audit evidence record. Every ingress adapter (CLI,
// webhook, UI) calls this function — adapter convergence point.
func GetLead(ctx context.Context, leads Store, ev evidence.Store, id string) (Lead, error) {
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return Lead{}, err
	}
	if id == "" {
		return Lead{}, ErrNotFound
	}
	got, err := leads.Get(ctx, id)
	if err != nil {
		return Lead{}, err
	}
	_ = ev.Append(ctx, evidence.Record{
		Tenant: tenant, Key: id, Layer: evidence.LayerAudit,
		Decision: "read", Reason: "lead-lookup",
		At: time.Now().UTC(),
	})
	return got, nil
}
