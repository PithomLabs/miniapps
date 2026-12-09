package persist

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// InboxEntry points at one approval request for an estimate. The
// verdict is NOT stored here — readers resolve it live from the
// approvals store, so the inbox can only list, never contradict,
// the decision truth.
type InboxEntry struct {
	ApprovalID  string
	EstimateKey string
	CreatedAt   time.Time
}

// RecordApproval files one inbox pointer. Duplicate approval IDs
// fail loudly (surfacing double-Start bugs, never silently merging).
func (s *Store) RecordApproval(ctx context.Context, tenant, estimateKey, approvalID string) error {
	if strings.TrimSpace(tenant) == "" || strings.TrimSpace(estimateKey) == "" || strings.TrimSpace(approvalID) == "" {
		return fmt.Errorf("inbox: tenant, estimate key, and approval ID required")
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO approval_inbox (approval_id, tenant, estimate_key) VALUES ($1, $2, $3)`,
		approvalID, tenant, estimateKey); err != nil {
		return fmt.Errorf("inbox: record: %w", err)
	}
	return nil
}

// ListApprovals returns up to limit inbox pointers for tenant,
// newest first. Non-positive limits fail; unknown tenants yield
// zero rows.
func (s *Store) ListApprovals(ctx context.Context, tenant string, limit int) ([]InboxEntry, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("inbox: positive limit required")
	}
	rows, err := s.pool.Query(ctx,
		`SELECT approval_id, estimate_key, created_at FROM approval_inbox
		 WHERE tenant = $1 ORDER BY created_at DESC, approval_id DESC LIMIT $2`,
		tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboxEntry
	for rows.Next() {
		var e InboxEntry
		if err := rows.Scan(&e.ApprovalID, &e.EstimateKey, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
