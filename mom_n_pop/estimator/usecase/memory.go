package usecase

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/persist"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

// MemoryEstimates is the hermetic EstimateStore: deterministic
// pricing via pricing.Price, per-tenant idempotency replay,
// gap-free test numbering. Concurrency-safe.
type MemoryEstimates struct {
	mu   sync.Mutex
	rows map[string]persist.ListRow // tenant/key
	seq  int
}

var _ EstimateStore = (*MemoryEstimates)(nil)

// NewMemoryEstimates returns an empty fake.
func NewMemoryEstimates() *MemoryEstimates {
	return &MemoryEstimates{rows: map[string]persist.ListRow{}}
}

func (m *MemoryEstimates) Submit(_ context.Context, sub persist.Submission, card pricing.RateCard, _ string, now time.Time) (persist.Outcome, error) {
	if sub.Tenant == "" || sub.IdempotencyKey == "" {
		return persist.Outcome{}, fmt.Errorf("usecase: tenant and key required")
	}
	k := sub.Tenant + "/" + sub.IdempotencyKey
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.rows[k]; ok {
		prev.Duplicate = true
		return prev.Outcome, nil
	}
	priced, err := pricing.Price(sub.Request, card)
	if err != nil {
		return persist.Outcome{}, err
	}
	m.seq++
	out := persist.Outcome{
		EstimateID:  fmt.Sprintf("mem-%06d", m.seq),
		Number:      fmt.Sprintf("EST-TEST-%04d", m.seq),
		Lines:       priced.Lines,
		Subtotal:    priced.Subtotal,
		Total:       priced.Total,
		RangeLow:    priced.RangeLow,
		RangeHigh:   priced.RangeHigh,
		Confidence:  priced.Confidence,
		Assumptions: priced.Assumptions,
		ValidDays:   card.ValidDays,
		Draft:       true,
	}
	m.rows[k] = persist.ListRow{Outcome: out, Key: sub.IdempotencyKey, CreatedAt: now}
	return out, nil
}

func (m *MemoryEstimates) GetByKey(_ context.Context, tenant, key string) (persist.Outcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[tenant+"/"+key]
	if !ok {
		return persist.Outcome{}, persist.ErrNoSuchKey
	}
	return r.Outcome, nil
}

func (m *MemoryEstimates) List(_ context.Context, tenant string, limit int) ([]persist.ListRow, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("usecase: positive limit required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []persist.ListRow
	for k, r := range m.rows {
		if len(k) > len(tenant) && k[:len(tenant)] == tenant && k[len(tenant)] == '/' {
			out = append(out, r)
		}
	}
	// Newest first (EstimateID embeds a zero-padded sequence).
	sort.Slice(out, func(i, j int) bool { return out[i].EstimateID > out[j].EstimateID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MemoryInbox is the hermetic InboxStore.
type MemoryInbox struct {
	mu   sync.Mutex
	rows []inboxRow
	seen map[string]bool
}

type inboxRow struct {
	tenant string
	entry  persist.InboxEntry
}

var _ InboxStore = (*MemoryInbox)(nil)

// NewMemoryInbox returns an empty fake.
func NewMemoryInbox() *MemoryInbox {
	return &MemoryInbox{seen: map[string]bool{}}
}

func (m *MemoryInbox) RecordApproval(_ context.Context, tenant, estimateKey, approvalID string) error {
	if tenant == "" || estimateKey == "" || approvalID == "" {
		return fmt.Errorf("usecase: tenant, estimate key, and approval ID required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen[approvalID] {
		return fmt.Errorf("usecase: duplicate approval ID %q", approvalID)
	}
	m.seen[approvalID] = true
	m.rows = append(m.rows, inboxRow{tenant: tenant,
		entry: persist.InboxEntry{ApprovalID: approvalID, EstimateKey: estimateKey}})
	return nil
}

func (m *MemoryInbox) ListApprovals(_ context.Context, tenant string, limit int) ([]persist.InboxEntry, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("usecase: positive limit required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []persist.InboxEntry
	for i := len(m.rows) - 1; i >= 0 && len(out) < limit; i-- {
		if m.rows[i].tenant == tenant {
			out = append(out, m.rows[i].entry)
		}
	}
	return out, nil
}
