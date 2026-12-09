package store

import (
	"context"
	"encoding/json"
	"time"
)

// ProjectionItem is one items_projection row: the UI read-model for a
// conversation. Written ONLY by the projector (distance/db/projector)
// from domain rows; NEVER read back as domain truth (enforced by
// import direction: this package never imports the projector).
type ProjectionItem struct {
	ConversationID string
	TenantID       string
	Bucket         string
	Title          string
	Subtitle       string
	ReceiptRefs    []string
	UpdatedAt      time.Time
}

// WriteProjection upserts one projection row. The conversation must
// belong to the same tenant; cross-tenant writes are NotFound (the
// ON CONFLICT guard can never overwrite a foreign row).
func (s *Store) WriteProjection(ctx context.Context, tenantID, conversationID, bucket, title, subtitle string, receiptRefs []string) (*ProjectionItem, error) {
	if receiptRefs == nil {
		receiptRefs = []string{}
	}
	raw, err := json.Marshal(receiptRefs)
	if err != nil {
		return nil, err
	}
	it := &ProjectionItem{ConversationID: conversationID, TenantID: tenantID,
		Bucket: bucket, Title: title, Subtitle: subtitle, ReceiptRefs: receiptRefs}
	now := nowUTC()
	err = s.db.QueryRow(ctx, `INSERT INTO items_projection AS p
		(conversation_id, tenant_id, bucket, title, subtitle, receipt_refs, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $7 WHERE EXISTS
		(SELECT 1 FROM conversations WHERE id = $1 AND tenant_id = $2)
		ON CONFLICT (conversation_id) DO UPDATE SET
			bucket = EXCLUDED.bucket, title = EXCLUDED.title,
			subtitle = EXCLUDED.subtitle, receipt_refs = EXCLUDED.receipt_refs,
			updated_at = EXCLUDED.updated_at
		WHERE p.tenant_id = $2
		RETURNING updated_at`,
		conversationID, tenantID, bucket, title, subtitle, raw, now).Scan(&it.UpdatedAt)
	if err != nil {
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return it, nil
}

// GetProjection reads one projection row; cross-tenant is NotFound.
func (s *Store) GetProjection(ctx context.Context, tenantID, conversationID string) (*ProjectionItem, error) {
	it := &ProjectionItem{}
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT conversation_id, tenant_id, bucket,
		title, subtitle, receipt_refs, updated_at FROM items_projection
		WHERE conversation_id = $1 AND tenant_id = $2`,
		conversationID, tenantID).Scan(
		&it.ConversationID, &it.TenantID, &it.Bucket, &it.Title,
		&it.Subtitle, &raw, &it.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	if err := json.Unmarshal(raw, &it.ReceiptRefs); err != nil {
		return nil, err
	}
	if it.ReceiptRefs == nil {
		it.ReceiptRefs = []string{}
	}
	return it, nil
}

// ListProjectionsByBucket lists one tenant's items in a bucket,
// freshest first.
func (s *Store) ListProjectionsByBucket(ctx context.Context, tenantID, bucket string) ([]ProjectionItem, error) {
	rows, err := s.db.Query(ctx, `SELECT conversation_id, tenant_id, bucket,
		title, subtitle, receipt_refs, updated_at FROM items_projection
		WHERE tenant_id = $1 AND bucket = $2
		ORDER BY updated_at DESC, conversation_id`, tenantID, bucket)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectionItem
	for rows.Next() {
		var it ProjectionItem
		var raw []byte
		if err := rows.Scan(&it.ConversationID, &it.TenantID, &it.Bucket,
			&it.Title, &it.Subtitle, &raw, &it.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &it.ReceiptRefs); err != nil {
			return nil, err
		}
		if it.ReceiptRefs == nil {
			it.ReceiptRefs = []string{}
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
