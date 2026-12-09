package store

import (
	"context"
	"errors"
)

// Tx-safe convergent writes (P5 D-P5-02). The agent API serves every
// request inside an explicit transaction (fencing checks + mutation
// must be atomic), and in Postgres a unique-violation error ABORTS
// its transaction — so the classic "insert, tolerate
// ErrAlreadyExists, read the winner" pattern returns 500 on every
// duplicate inside a tx. These methods never raise a conflict error:
// INSERT ... ON CONFLICT DO NOTHING (+ read-back to distinguish a
// duplicate from a refused write), so duplicates converge in the
// SAME tx with no abort, no retry, and no spare rows. P4's raising
// methods are untouched; P5 paths use only these.
//
// Locking: callers hold the conversation + run + claim locks
// (verifyLocked) or the claim lock (verifyClaimOnly) before these
// writes, so the guarded writes below cannot race a takeover.

// EnsureEffect inserts one pending effect, converging on the
// original when the idempotency key already exists. applied=false
// returns the winner's row. A missing winner means the guarded
// write itself was refused (closed/missing conversation).
func (s *Store) EnsureEffect(ctx context.Context, tenantID, id, conversationID, kind, idempotencyKey string, generation int) (bool, *Effect, error) {
	now := nowUTC()
	var created, updated = now, now
	err := s.db.QueryRow(ctx, `INSERT INTO effects
		(id, tenant_id, conversation_id, kind, idempotency_key, generation,
		 status, outcome_ref, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, 'pending', '', $7, $7 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, kind, idempotencyKey, generation,
		now).Scan(&created, &updated)
	if err == nil {
		return true, &Effect{ID: id, TenantID: tenantID,
			ConversationID: conversationID, Kind: kind,
			IdempotencyKey: idempotencyKey, Generation: generation,
			Status: EffectPending, CreatedAt: created,
			UpdatedAt: updated}, nil
	}
	if !isNoRows(err) {
		return false, nil, err
	}
	ef, rerr := s.GetEffectByKey(ctx, tenantID, idempotencyKey)
	if rerr == nil {
		return false, ef, nil
	}
	if errors.Is(rerr, ErrNotFound) {
		return false, nil, s.classifyConvWrite(ctx, tenantID, conversationID)
	}
	return false, nil, rerr
}

// RecordToolOutcome records one tool outcome idempotently: the first
// outcome wins, repeats return the recorded values with
// applied=false. Never raises on duplicates (tx-safe by
// construction).
func (s *Store) RecordToolOutcome(ctx context.Context, tenantID, rowID, runID, tool, outcome, receiptID string) (applied bool, existingOutcome, existingReceipt string, err error) {
	now := nowUTC()
	if _, err := s.db.Exec(ctx, `INSERT INTO tool_calls
		(id, tenant_id, run_id, tool, envelope, outcome, receipt_id,
		 created_at, updated_at)
		SELECT $1, $2, $3, $4, '{}', '', NULL, $5, $5 WHERE EXISTS
		(SELECT 1 FROM agent_runs r JOIN conversations c
			ON c.id = r.conversation_id
			WHERE r.id = $3 AND r.tenant_id = $2 AND c.state != 'closed')
		ON CONFLICT (id) DO NOTHING`,
		rowID, tenantID, runID, tool, now); err != nil {
		return false, "", "", err
	}
	tag, err := s.db.Exec(ctx, `UPDATE tool_calls SET outcome = $1,
		receipt_id = NULLIF($2, ''), updated_at = $3
		WHERE id = $4 AND tenant_id = $5 AND outcome = ''`,
		outcome, receiptID, nowUTC(), rowID, tenantID)
	if err != nil {
		return false, "", "", err
	}
	var receipt *string
	err = s.db.QueryRow(ctx, `SELECT outcome, receipt_id FROM tool_calls
		WHERE id = $1 AND tenant_id = $2`,
		rowID, tenantID).Scan(&existingOutcome, &receipt)
	if err != nil {
		return false, "", "", notFound(err)
	}
	if receipt != nil {
		existingReceipt = *receipt
	}
	return tag.RowsAffected() == 1, existingOutcome, existingReceipt, nil
}

// RecordRunEventApplied appends one run-scoped agent event
// idempotently (applied=false on repeats). Never raises on
// duplicates; a missing row with no duplicate means the
// conversation write was refused.
func (s *Store) RecordRunEventApplied(ctx context.Context, tenantID, rowID, conversationID, kind string, payload []byte) (bool, error) {
	now := nowUTC()
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	var got string
	err := s.db.QueryRow(ctx, `INSERT INTO interaction_events
		(id, tenant_id, conversation_id, kind, payload, at, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $6, $6 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		ON CONFLICT (id) DO NOTHING
		RETURNING id`,
		rowID, tenantID, conversationID, kind, payload, now).Scan(&got)
	if err == nil {
		return true, nil
	}
	if !isNoRows(err) {
		return false, err
	}
	var one int
	if err := s.db.QueryRow(ctx, `SELECT 1 FROM interaction_events
		WHERE id = $1 AND tenant_id = $2`,
		rowID, tenantID).Scan(&one); err == nil {
		return false, nil
	} else if !isNoRows(err) {
		return false, err
	}
	return false, s.classifyConvWrite(ctx, tenantID, conversationID)
}

// EnsureReceipt records one audit receipt idempotently (repeats are
// no-ops, never errors). Callers know the stable ID, so no
// read-back is needed; a missing tenant still fails closed.
func (s *Store) EnsureReceipt(ctx context.Context, tenantID, id, kind, mode string, digests []byte, actor string) error {
	now := nowUTC()
	if len(digests) == 0 {
		digests = []byte("{}")
	}
	var got string
	err := s.db.QueryRow(ctx, `INSERT INTO audit_receipts
		(id, tenant_id, kind, mode, digests, actor, at)
		SELECT $1, $2::text, $3, $4, $5, $6, $7 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		ON CONFLICT (id) DO NOTHING
		RETURNING id`,
		id, tenantID, kind, mode, digests, actor, now).Scan(&got)
	if err == nil {
		return nil
	}
	if !isNoRows(err) {
		return err
	}
	var one int
	if err := s.db.QueryRow(ctx, `SELECT 1 FROM audit_receipts
		WHERE id = $1`, id).Scan(&one); err == nil {
		return nil
	} else if !isNoRows(err) {
		return err
	}
	return ErrNotFound
}
