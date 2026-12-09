package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Effect statuses (A-12 closed set).
const (
	EffectPending    = "pending"
	EffectAuthorized = "authorized"
	EffectExecuted   = "executed"
	EffectRefused    = "refused"
	EffectUnknown    = "unknown"
	EffectDone       = "done"
	EffectFailed     = "failed"
)

// Effect is a proposed/authorized/executed consequential outcome. The
// idempotency key is globally unique (K6 claim key); generation is the
// fencing scope observed at proposal time.
type Effect struct {
	ID             string
	TenantID       string
	ConversationID string
	Kind           string
	IdempotencyKey string
	Generation     int
	Status         string
	OutcomeRef     string
	// Subject names the domain row the effect acts on (P4 D-P4-07;
	// e.g. booking/<id>); empty means none. Attached post-create.
	SubjectType string
	SubjectID   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// LockEffect reads one effect holding a row lock (FOR UPDATE).
// Tx-only: call on a WithTx store inside the operation that owns the
// lock scope. The R1 recovery fast path uses it to serialize against
// in-flight authorization transactions (which row-lock the effect via
// the conditional pending→authorized flip): the re-read under lock
// observes post-commit truth, never a torn authorization. Lock only
// the effect row here — never nest the conversation lock inside (see
// SpendTx's global lock order).
func (s *Store) LockEffect(ctx context.Context, tenantID, id string) (*Effect, error) {
	e := &Effect{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id, kind,
		idempotency_key, generation, status, outcome_ref, subject_type,
		subject_id, created_at, updated_at
		FROM effects WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		id, tenantID).Scan(
		&e.ID, &e.TenantID, &e.ConversationID, &e.Kind, &e.IdempotencyKey,
		&e.Generation, &e.Status, &e.OutcomeRef, &e.SubjectType,
		&e.SubjectID, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return e, nil
}

// CreateEffect proposes an effect on a same-tenant conversation. A
// duplicate idempotency key returns ErrAlreadyExists (callers load the
// winner via GetEffectByKey for K6 replay).
func (s *Store) CreateEffect(ctx context.Context, tenantID, id, conversationID, kind, idempotencyKey string, generation int) (*Effect, error) {
	e := &Effect{ID: id, TenantID: tenantID, ConversationID: conversationID,
		Kind: kind, IdempotencyKey: idempotencyKey, Generation: generation,
		Status: EffectPending}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO effects
		(id, tenant_id, conversation_id, kind, idempotency_key, generation,
		 status, outcome_ref, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, 'pending', '', $7, $7 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, kind, idempotencyKey, generation,
		now).Scan(&e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return e, nil
}

// RefusePendingEffects marks a conversation's pending/authorized
// effects refused (owner cancel revocation, A-10). Returns the revoked
// count. Machine-only by convention; cross-tenant matches zero rows
// (count 0, nil error — the machine already scoped the conversation).
func (s *Store) RefusePendingEffects(ctx context.Context, tenantID, conversationID, outcomeRef string) (int, error) {
	tag, err := s.db.Exec(ctx, `UPDATE effects SET status = 'refused',
		outcome_ref = $1, updated_at = $2
		WHERE tenant_id = $3 AND conversation_id = $4
		AND status IN ('pending', 'authorized')`,
		outcomeRef, nowUTC(), tenantID, conversationID)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// GetEffectByKey loads the winner row for an idempotency key.
// Cross-tenant is NotFound even though the key is global.
func (s *Store) GetEffectByKey(ctx context.Context, tenantID, idempotencyKey string) (*Effect, error) {
	e := &Effect{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id, kind,
		idempotency_key, generation, status, outcome_ref, subject_type,
		subject_id, created_at, updated_at
		FROM effects WHERE idempotency_key = $1 AND tenant_id = $2`,
		idempotencyKey, tenantID).Scan(
		&e.ID, &e.TenantID, &e.ConversationID, &e.Kind, &e.IdempotencyKey,
		&e.Generation, &e.Status, &e.OutcomeRef, &e.SubjectType,
		&e.SubjectID, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return e, nil
}

// ClaimInbox inserts the (channel, event_id) dedup row, or returns the
// existing conversation on conflict. Returns (conversationID, isNew).
// The conversation must belong to the same tenant.
func (s *Store) ClaimInbox(ctx context.Context, tenantID, channel, eventID, conversationID string) (string, bool, error) {
	now := nowUTC()
	var conv string
	err := s.db.QueryRow(ctx, `INSERT INTO inbox_dedup
		(channel, event_id, tenant_id, conversation_id, at, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $5, $5 WHERE EXISTS
		(SELECT 1 FROM conversations WHERE id = $4 AND tenant_id = $3)
		ON CONFLICT DO NOTHING
		RETURNING conversation_id`,
		channel, eventID, tenantID, conversationID, now).Scan(&conv)
	if err == nil {
		return conv, true, nil
	}
	if !isNoRows(err) {
		return "", false, err
	}
	// Conflict (duplicate) or missing parent: load the winner row to
	// distinguish. A duplicate converges to the ORIGINAL conversation,
	// never the re-claimed one.
	err = s.db.QueryRow(ctx, `SELECT conversation_id FROM inbox_dedup
		WHERE channel = $1 AND event_id = $2 AND tenant_id = $3`,
		channel, eventID, tenantID).Scan(&conv)
	if err != nil {
		return "", false, notFound(err)
	}
	return conv, false, nil
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
