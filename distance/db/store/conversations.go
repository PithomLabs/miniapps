package store

import (
	"context"
	"fmt"
	"time"
)

// Conversation states (A-10 closed set; failed is the single stored
// failure value).
const (
	ConvNew         = "new"
	ConvActiveAgent = "active_agent"
	ConvActiveHuman = "active_human"
	ConvNeedsOwner  = "needs_owner"
	ConvResolved    = "resolved"
	ConvClosed      = "closed"
	ConvFailed      = "failed"
)

// Conversation is the durable A-10 state machine row. State changes
// go through the machine (distance/core/machine), never raw updates:
// this store exposes Create/Get only, plus ListByProject for reads.
type Conversation struct {
	ID              string
	TenantID        string
	ProjectID       string
	ContactID       string
	State           string
	Generation      int
	PolicyDigest    string
	KnowledgeDigest string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Message directions.
const (
	MsgIn  = "in"
	MsgOut = "out"
)

// Message is one inbound/outbound utterance on a conversation.
// Status/ProposalRef are the P5 proposal markers: agent-proposed
// replies are stored pending + undelivered with a stable proposal
// reference (P6 owns channel delivery). NULL status = legacy or
// traffic message, never a proposal.
type Message struct {
	ID             string
	TenantID       string
	ConversationID string
	Direction      string
	Channel        string
	ThreadRef      string
	Body           string
	SentAt         time.Time
	Status         *string
	ProposalRef    *string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// InteractionEvent is the comms + audit trail entry (payload is raw
// JSON; interpretation belongs to readers, not the store).
type InteractionEvent struct {
	ID             string
	TenantID       string
	ConversationID string
	Kind           string
	Payload        []byte
	At             time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CreateConversation inserts a `new` conversation. Project and contact
// must both belong to the same tenant (verified inline, atomically).
func (s *Store) CreateConversation(ctx context.Context, tenantID, id, projectID, contactID string) (*Conversation, error) {
	c := &Conversation{ID: id, TenantID: tenantID, ProjectID: projectID,
		ContactID: contactID, State: ConvNew}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO conversations
		(id, tenant_id, project_id, contact_id, state, generation,
		 policy_digest, knowledge_digest, created_at, updated_at)
		SELECT $1, $2, $3, $4, 'new', 0, '', '', $5, $5 WHERE EXISTS
		(SELECT 1 FROM projects WHERE id = $3 AND tenant_id = $2)
		AND EXISTS (SELECT 1 FROM contacts WHERE id = $4 AND tenant_id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, projectID, contactID, now).Scan(&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return c, nil
}

// GetConversation reads one conversation; cross-tenant is NotFound.
func (s *Store) GetConversation(ctx context.Context, tenantID, id string) (*Conversation, error) {
	c := &Conversation{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, project_id, contact_id,
		state, generation, policy_digest, knowledge_digest, created_at, updated_at
		FROM conversations WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&c.ID, &c.TenantID, &c.ProjectID, &c.ContactID, &c.State,
		&c.Generation, &c.PolicyDigest, &c.KnowledgeDigest,
		&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}

// PinConversationDigests binds the policy/knowledge versions a run may
// serve from. Called once per binding; re-pinning overwrites (each run
// records what it actually used). Cross-tenant is NotFound; closed is
// ErrClosed (the archive is sealed).
func (s *Store) PinConversationDigests(ctx context.Context, tenantID, id, policyDigest, knowledgeDigest string) error {
	tag, err := s.db.Exec(ctx, `UPDATE conversations
		SET policy_digest = $1, knowledge_digest = $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5 AND state != 'closed'`,
		policyDigest, knowledgeDigest, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.classifyConvWrite(ctx, tenantID, id)
	}
	return nil
}

// classifyConvWrite maps a zero-row conversation-child write to its
// honest cause: missing/foreign (NotFound) or sealed (ErrClosed).
func (s *Store) classifyConvWrite(ctx context.Context, tenantID, convID string) error {
	c, err := s.GetConversation(ctx, tenantID, convID)
	if err != nil {
		return err
	}
	if c.State == ConvClosed {
		return ErrClosed
	}
	return ErrNotFound
}

// LockConversation reads one conversation holding a row lock (FOR
// UPDATE). Tx-only: call on a WithTx store inside the transition that
// owns the lock scope (A-10 serialization).
func (s *Store) LockConversationSkipLocked(ctx context.Context, tenantID, id string) (*Conversation, error) {
	c := &Conversation{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, project_id, contact_id,
		state, generation, policy_digest, knowledge_digest, created_at, updated_at
		FROM conversations WHERE id = $1 AND tenant_id = $2 FOR UPDATE SKIP LOCKED`,
		id, tenantID).Scan(
		&c.ID, &c.TenantID, &c.ProjectID, &c.ContactID, &c.State,
		&c.Generation, &c.PolicyDigest, &c.KnowledgeDigest,
		&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}

func (s *Store) LockConversation(ctx context.Context, tenantID, id string) (*Conversation, error) {
	c := &Conversation{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, project_id, contact_id,
		state, generation, policy_digest, knowledge_digest, created_at, updated_at
		FROM conversations WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		id, tenantID).Scan(
		&c.ID, &c.TenantID, &c.ProjectID, &c.ContactID, &c.State,
		&c.Generation, &c.PolicyDigest, &c.KnowledgeDigest,
		&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}

// SetConversationState moves one locked conversation to a new state,
// optionally bumping the fencing generation. Legality is the
// machine's job; this is the atomic write. Expected-from is enforced
// (fail-closed under lock misuse). Machine-only by convention.
func (s *Store) SetConversationState(ctx context.Context, tenantID, id, from, to string, bumpGeneration bool) (*Conversation, error) {
	inc := 0
	if bumpGeneration {
		inc = 1
	}
	c := &Conversation{}
	err := s.db.QueryRow(ctx, `UPDATE conversations
		SET state = $1, generation = generation + $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5 AND state = $6
		RETURNING id, tenant_id, project_id, contact_id, state, generation,
			policy_digest, knowledge_digest, created_at, updated_at`,
		to, inc, nowUTC(), id, tenantID, from).Scan(
		&c.ID, &c.TenantID, &c.ProjectID, &c.ContactID, &c.State,
		&c.Generation, &c.PolicyDigest, &c.KnowledgeDigest,
		&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if isNoRows(err) {
			// Under the machine's row lock this is unreachable;
			// classify honestly anyway.
			cur, gerr := s.GetConversation(ctx, tenantID, id)
			if gerr != nil {
				return nil, gerr
			}
			if cur.State != from {
				return nil, ErrConflict
			}
			return nil, ErrConflict
		}
		return nil, err
	}
	return c, nil
}

// ReassignConversation re-links a conversation to another same-tenant
// contact. A domain update, NOT a state transition (A-10): state and
// generation are untouched, in-flight runs keep their scope and are
// fenced, not migrated. Closed conversations refuse (ErrClosed).
func (s *Store) ReassignConversation(ctx context.Context, tenantID, convID, contactID string) error {
	tag, err := s.db.Exec(ctx, `UPDATE conversations SET contact_id = $1,
		updated_at = $2 WHERE id = $3 AND tenant_id = $4
		AND state != 'closed' AND EXISTS
		(SELECT 1 FROM contacts WHERE id = $1 AND tenant_id = $4)`,
		contactID, nowUTC(), convID, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.classifyConvWrite(ctx, tenantID, convID)
	}
	return nil
}

// ListConversationIDs returns one tenant's conversation IDs (powers
// projector full-rebuilds; tenant-scoped, ordered for determinism).
func (s *Store) ListConversationIDs(ctx context.Context, tenantID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM conversations
		WHERE tenant_id = $1 ORDER BY id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// CurrentGeneration returns the fencing counter (the P4 stale-work
// check compares run.generation_at_start against this; P3 provides
// the read, P4 owns the stand-down behavior).
func (s *Store) CurrentGeneration(ctx context.Context, tenantID, convID string) (int, error) {
	c, err := s.GetConversation(ctx, tenantID, convID)
	if err != nil {
		return 0, err
	}
	return c.Generation, nil
}

// AppendMessage stores one message on a same-tenant conversation.
func (s *Store) AppendMessage(ctx context.Context, tenantID, id, conversationID, direction, channel, threadRef, body string) (*Message, error) {
	m := &Message{ID: id, TenantID: tenantID, ConversationID: conversationID,
		Direction: direction, Channel: channel, ThreadRef: threadRef, Body: body}
	now := nowUTC()
	m.SentAt = now
	err := s.db.QueryRow(ctx, `INSERT INTO messages
		(id, tenant_id, conversation_id, direction, channel, thread_ref,
		 body, sent_at, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8, $8, $8 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, direction, channel, threadRef, body, now).Scan(
		&m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return m, nil
}

// ProposeResponseMessage stores one agent-proposed reply as an
// explicitly pending, undelivered proposal with a stable reference.
// Convergent: same proposal_ref returns the recorded row (identical
// body required — conflicting content is ErrCheckpointConflict, never
// a second message). Nothing here enqueues delivery (P6 owns it).
func (s *Store) ProposeResponseMessage(ctx context.Context, tenantID, id, conversationID, channel, threadRef, body, proposalRef string) (*Message, error) {
	m := &Message{ID: id, TenantID: tenantID, ConversationID: conversationID,
		Direction: MsgOut, Channel: channel, ThreadRef: threadRef, Body: body}
	now := nowUTC()
	m.SentAt = now
	pending := "pending"
	m.Status = &pending
	m.ProposalRef = &proposalRef
	err := s.db.QueryRow(ctx, `INSERT INTO messages
		(id, tenant_id, conversation_id, direction, channel, thread_ref,
		 body, sent_at, status, proposal_ref, created_at, updated_at)
		SELECT $1, $2, $3, 'out', $4, NULLIF($5, ''), $6, $7, 'pending', $8, $7, $7
		WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		ON CONFLICT (proposal_ref) DO NOTHING
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, channel, threadRef, body, now,
		proposalRef).Scan(&m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return s.resolveProposalRef(ctx, tenantID, conversationID, proposalRef, body)
		}
		return nil, err
	}
	return m, nil
}

// resolveProposalRef converges a duplicate proposal submission: same
// reference + identical body returns the recorded row; differing
// body is a content conflict. A missing row with no conflicting
// reference means the conversation write itself was refused.
func (s *Store) resolveProposalRef(ctx context.Context, tenantID, conversationID, proposalRef, body string) (*Message, error) {
	m := &Message{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id,
		direction, channel, COALESCE(thread_ref, ''), body, sent_at,
		status, proposal_ref, created_at, updated_at FROM messages
		WHERE proposal_ref = $1 AND tenant_id = $2`,
		proposalRef, tenantID).Scan(&m.ID, &m.TenantID, &m.ConversationID,
		&m.Direction, &m.Channel, &m.ThreadRef, &m.Body, &m.SentAt,
		&m.Status, &m.ProposalRef, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	if m.Body != body {
		return nil, fmt.Errorf("%w: %s", ErrCheckpointConflict, proposalRef)
	}
	return m, nil
}

// GetMessage reads one message by ID; cross-tenant is NotFound.
func (s *Store) GetMessage(ctx context.Context, tenantID, id string) (*Message, error) {
	m := &Message{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id,
		direction, channel, COALESCE(thread_ref, ''), body, sent_at,
		status, proposal_ref, created_at, updated_at FROM messages
		WHERE id = $1 AND tenant_id = $2`,
		id, tenantID).Scan(&m.ID, &m.TenantID, &m.ConversationID,
		&m.Direction, &m.Channel, &m.ThreadRef, &m.Body, &m.SentAt,
		&m.Status, &m.ProposalRef, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return m, nil
}

// ListMessages returns a conversation's messages in insertion order.
func (s *Store) ListMessages(ctx context.Context, tenantID, conversationID string) ([]Message, error) {
	rows, err := s.db.Query(ctx, `SELECT id, tenant_id, conversation_id,
		direction, channel, COALESCE(thread_ref, ''), body, sent_at,
		status, proposal_ref, created_at, updated_at FROM messages
		WHERE conversation_id = $1 AND tenant_id = $2 ORDER BY created_at, id`,
		conversationID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.TenantID, &m.ConversationID,
			&m.Direction, &m.Channel, &m.ThreadRef, &m.Body, &m.SentAt,
			&m.Status, &m.ProposalRef,
			&m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListMessagesAfter reads messages newer than (afterCreated,
// afterID) in (created_at, id) order for the UI event projection
// (row comparison keeps the resume cursor exact; limit bounds one
// SSE batch). Cross-tenant rows never match.
func (s *Store) ListMessagesAfter(ctx context.Context, tenantID, conversationID string, afterCreated time.Time, afterID string, limit int) ([]Message, error) {
	rows, err := s.db.Query(ctx, `SELECT id, tenant_id, conversation_id,
		direction, channel, COALESCE(thread_ref, ''), body, sent_at,
		status, proposal_ref, created_at, updated_at FROM messages
		WHERE conversation_id = $1 AND tenant_id = $2
		AND (created_at, id) > ($3, $4)
		ORDER BY created_at, id LIMIT $5`,
		conversationID, tenantID, afterCreated, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.TenantID, &m.ConversationID,
			&m.Direction, &m.Channel, &m.ThreadRef, &m.Body, &m.SentAt,
			&m.Status, &m.ProposalRef,
			&m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RecordEvent appends an interaction event (payload must be valid JSON).
// Closed conversations refuse (ErrClosed); the machine's own markers
// use RecordTransitionMark instead.
func (s *Store) RecordEvent(ctx context.Context, tenantID, id, conversationID, kind string, payload []byte) (*InteractionEvent, error) {
	return s.recordEvent(ctx, tenantID, id, conversationID, kind, payload, true)
}

// RecordTransitionMark is the machine's marker writer: identical to
// RecordEvent except the closed guard is lifted. The seal writes its
// own seal (sweep archived-marker, reopened-marker); all business
// writes stay guarded. Machine-only by convention.
func (s *Store) RecordTransitionMark(ctx context.Context, tenantID, id, conversationID, kind string, payload []byte) (*InteractionEvent, error) {
	return s.recordEvent(ctx, tenantID, id, conversationID, kind, payload, false)
}

func (s *Store) recordEvent(ctx context.Context, tenantID, id, conversationID, kind string, payload []byte, checkOpen bool) (*InteractionEvent, error) {
	e := &InteractionEvent{ID: id, TenantID: tenantID,
		ConversationID: conversationID, Kind: kind, Payload: payload}
	now := nowUTC()
	e.At = now
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	open := ""
	if checkOpen {
		open = "AND state != 'closed'"
	}
	err := s.db.QueryRow(ctx, `INSERT INTO interaction_events
		(id, tenant_id, conversation_id, kind, payload, at, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $6, $6 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 `+open+`)
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, kind, payload, now).Scan(
		&e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			if !checkOpen {
				return nil, ErrNotFound
			}
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return e, nil
}
