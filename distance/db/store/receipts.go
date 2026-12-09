package store

import (
	"context"
	"time"
)

// Receipt kinds (A-11 vocabulary).
const (
	ReceiptDecision = "decision"
	ReceiptRefusal  = "refusal"
	ReceiptEffect   = "effect"
	ReceiptError    = "error"
)

// Receipt modes (A-11 vocabulary).
const (
	ReceiptLive           = "live"
	ReceiptMock           = "mock"
	ReceiptScriptedDouble = "scripted-double"
)

// AuditReceipt is one immutable A-11 receipt row. TenantID is empty
// for system-level receipts (nullable column).
type AuditReceipt struct {
	ID       string
	TenantID string
	Kind     string
	Mode     string
	Digests  []byte
	Actor    string
	At       time.Time
}

// RecordReceipt appends one immutable receipt (explicit ID, no update
// API by design). An empty tenantID records a system-level receipt.
func (s *Store) RecordReceipt(ctx context.Context, tenantID, id, kind, mode string, digests []byte, actor string) (*AuditReceipt, error) {
	r := &AuditReceipt{ID: id, TenantID: tenantID, Kind: kind, Mode: mode,
		Digests: digests, Actor: actor}
	now := nowUTC()
	r.At = now
	if len(digests) == 0 {
		digests = []byte("{}")
	}
	var tID any
	if tenantID != "" {
		tID = tenantID
	}
	var got string
	err := s.db.QueryRow(ctx, `INSERT INTO audit_receipts
		(id, tenant_id, kind, mode, digests, actor, at)
		SELECT $1, $2::text, $3, $4, $5, $6, $7 WHERE $2 IS NULL OR EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING id`,
		id, tID, kind, mode, digests, actor, now).Scan(&got)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return r, nil
}

// GetReceipt reads one receipt. Tenant-scoped receipts require the
// tenant; system receipts (empty tenant) are readable with any
// verified tenant... — NO: system receipts carry no tenant, so the
// store refuses to scope them and returns them only to the empty
// tenant ("system" reader). There is no mixed-scope read.
func (s *Store) GetReceipt(ctx context.Context, tenantID, id string) (*AuditReceipt, error) {
	r := &AuditReceipt{}
	var tID *string
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, kind, mode, digests,
		actor, at FROM audit_receipts
		WHERE id = $1 AND COALESCE(tenant_id, '') = $2`, id, tenantID).Scan(
		&r.ID, &tID, &r.Kind, &r.Mode, &r.Digests, &r.Actor, &r.At)
	if err != nil {
		return nil, notFound(err)
	}
	if tID != nil {
		r.TenantID = *tID
	}
	return r, nil
}
