package store

import (
	"context"
	"time"
)

// AgentRun is the run lifecycle row (A-12). Status vocabulary is owned
// by P4 (Run* constants in core.go); LeaseUntil/Deadline are P4
// sweepable lease columns (nil = none). PolicyDigest/KnowledgeDigest
// are the P5 pinned digests snapshotted at creation (nil = never
// snapshotted: legacy rows, undrainable by the agent; empty string =
// explicitly no pack at creation).
type AgentRun struct {
	ID                string
	TenantID          string
	ConversationID    string
	GenerationAtStart int
	Status            string
	BudgetSnapshot    []byte
	Usage             []byte
	StopReason        string
	LeaseUntil        *time.Time
	Deadline          *time.Time
	PolicyDigest      *string
	KnowledgeDigest   *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// RunAttempt is one numbered attempt of a run (unique per run).
type RunAttempt struct {
	ID        string
	TenantID  string
	RunID     string
	N         int
	Outcome   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ToolCall records one agent tool invocation (A-11 envelope in JSON).
// ReceiptID is empty until the call completes with a receipt.
type ToolCall struct {
	ID        string
	TenantID  string
	RunID     string
	Tool      string
	Envelope  []byte
	Outcome   string
	ReceiptID string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateAgentRun opens a run on a same-tenant conversation, recording
// the generation the run starts under (fencing scope).
func (s *Store) CreateAgentRun(ctx context.Context, tenantID, id, conversationID string, generationAtStart int, budgetSnapshot []byte) (*AgentRun, error) {
	r := &AgentRun{ID: id, TenantID: tenantID, ConversationID: conversationID,
		GenerationAtStart: generationAtStart, Status: "pending",
		BudgetSnapshot: budgetSnapshot, Usage: []byte("{}")}
	now := nowUTC()
	if len(budgetSnapshot) == 0 {
		budgetSnapshot = []byte("{}")
	}
	err := s.db.QueryRow(ctx, `INSERT INTO agent_runs
		(id, tenant_id, conversation_id, generation_at_start, status,
		 budget_snapshot, usage, stop_reason, created_at, updated_at)
		SELECT $1, $2, $3, $4, 'pending', $5, '{}', '', $6, $6 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, generationAtStart, budgetSnapshot,
		now).Scan(&r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return r, nil
}

// classifyRunWrite maps a zero-row run-child write through the run's
// conversation (missing/foreign -> NotFound, sealed -> Closed).
func (s *Store) classifyRunWrite(ctx context.Context, tenantID, runID string) error {
	r, err := s.GetAgentRun(ctx, tenantID, runID)
	if err != nil {
		return err
	}
	return s.classifyConvWrite(ctx, tenantID, r.ConversationID)
}

// LockAgentRun reads one run holding the row lock (FOR UPDATE).
// Tx-only: serializes per-run sequences (turn numbering) and
// read-modify-write cycles against concurrent holders.
func (s *Store) LockAgentRunSkipLocked(ctx context.Context, tenantID, id string) (*AgentRun, error) {
	r := &AgentRun{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id,
		generation_at_start, status, budget_snapshot, usage, stop_reason,
		lease_until, deadline, policy_digest, knowledge_digest,
		created_at, updated_at FROM agent_runs
		WHERE id = $1 AND tenant_id = $2 FOR UPDATE SKIP LOCKED`, id, tenantID).Scan(
		&r.ID, &r.TenantID, &r.ConversationID, &r.GenerationAtStart,
		&r.Status, &r.BudgetSnapshot, &r.Usage, &r.StopReason,
		&r.LeaseUntil, &r.Deadline, &r.PolicyDigest, &r.KnowledgeDigest,
		&r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return r, nil
}

func (s *Store) LockAgentRun(ctx context.Context, tenantID, id string) (*AgentRun, error) {
	r := &AgentRun{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id,
		generation_at_start, status, budget_snapshot, usage, stop_reason,
		lease_until, deadline, policy_digest, knowledge_digest,
		created_at, updated_at FROM agent_runs
		WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, id, tenantID).Scan(
		&r.ID, &r.TenantID, &r.ConversationID, &r.GenerationAtStart,
		&r.Status, &r.BudgetSnapshot, &r.Usage, &r.StopReason,
		&r.LeaseUntil, &r.Deadline, &r.PolicyDigest, &r.KnowledgeDigest,
		&r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return r, nil
}

// GetAgentRun reads one run; cross-tenant is NotFound.
func (s *Store) GetAgentRun(ctx context.Context, tenantID, id string) (*AgentRun, error) {
	r := &AgentRun{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id,
		generation_at_start, status, budget_snapshot, usage, stop_reason,
		lease_until, deadline, policy_digest, knowledge_digest,
		created_at, updated_at FROM agent_runs
		WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&r.ID, &r.TenantID, &r.ConversationID, &r.GenerationAtStart,
		&r.Status, &r.BudgetSnapshot, &r.Usage, &r.StopReason,
		&r.LeaseUntil, &r.Deadline, &r.PolicyDigest, &r.KnowledgeDigest,
		&r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return r, nil
}

// ListAgentRunsByConversation reads one conversation's runs,
// oldest-update first (cursor-compatible with (updated_at, id)
// for the UI event projection). Cross-tenant rows never match.
func (s *Store) ListAgentRunsByConversation(ctx context.Context, tenantID, conversationID string) ([]AgentRun, error) {
	rows, err := s.db.Query(ctx, `SELECT id, tenant_id, conversation_id,
		generation_at_start, status, budget_snapshot, usage, stop_reason,
		lease_until, deadline, policy_digest, knowledge_digest,
		created_at, updated_at FROM agent_runs
		WHERE conversation_id = $1 AND tenant_id = $2 ORDER BY updated_at, id`,
		conversationID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentRun
	for rows.Next() {
		var r AgentRun
		if err := rows.Scan(&r.ID, &r.TenantID, &r.ConversationID, &r.GenerationAtStart,
			&r.Status, &r.BudgetSnapshot, &r.Usage, &r.StopReason,
			&r.LeaseUntil, &r.Deadline, &r.PolicyDigest, &r.KnowledgeDigest,
			&r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListAgentRunsAfter reads runs newer than (afterUpdated, afterID)
// in (updated_at, id) order for the UI event projection (same
// resume-cursor contract as messages). Cross-tenant rows never match.
func (s *Store) ListAgentRunsAfter(ctx context.Context, tenantID, conversationID string, afterUpdated time.Time, afterID string, limit int) ([]AgentRun, error) {
	rows, err := s.db.Query(ctx, `SELECT id, tenant_id, conversation_id,
		generation_at_start, status, budget_snapshot, usage, stop_reason,
		lease_until, deadline, policy_digest, knowledge_digest,
		created_at, updated_at FROM agent_runs
		WHERE conversation_id = $1 AND tenant_id = $2
		AND (updated_at, id) > ($3, $4)
		ORDER BY updated_at, id LIMIT $5`,
		conversationID, tenantID, afterUpdated, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentRun
	for rows.Next() {
		var r AgentRun
		if err := rows.Scan(&r.ID, &r.TenantID, &r.ConversationID, &r.GenerationAtStart,
			&r.Status, &r.BudgetSnapshot, &r.Usage, &r.StopReason,
			&r.LeaseUntil, &r.Deadline, &r.PolicyDigest, &r.KnowledgeDigest,
			&r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateRunAttempt records attempt n of a same-tenant run.
func (s *Store) CreateRunAttempt(ctx context.Context, tenantID, id, runID string, n int) (*RunAttempt, error) {
	a := &RunAttempt{ID: id, TenantID: tenantID, RunID: runID, N: n}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO run_attempts
		(id, tenant_id, run_id, n, outcome, created_at, updated_at)
		SELECT $1, $2, $3, $4, '', $5, $5 WHERE EXISTS
		(SELECT 1 FROM agent_runs r JOIN conversations c
			ON c.id = r.conversation_id
			WHERE r.id = $3 AND r.tenant_id = $2 AND c.state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, runID, n, now).Scan(&a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyRunWrite(ctx, tenantID, runID)
		}
		return nil, err
	}
	return a, nil
}

// RecordToolCall stores one tool invocation on a same-tenant run.
func (s *Store) RecordToolCall(ctx context.Context, tenantID, id, runID, tool string, envelope []byte) (*ToolCall, error) {
	c := &ToolCall{ID: id, TenantID: tenantID, RunID: runID, Tool: tool,
		Envelope: envelope}
	now := nowUTC()
	if len(envelope) == 0 {
		envelope = []byte("{}")
	}
	err := s.db.QueryRow(ctx, `INSERT INTO tool_calls
		(id, tenant_id, run_id, tool, envelope, outcome, receipt_id,
		 created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, '', NULL, $6, $6 WHERE EXISTS
		(SELECT 1 FROM agent_runs r JOIN conversations c
			ON c.id = r.conversation_id
			WHERE r.id = $3 AND r.tenant_id = $2 AND c.state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, runID, tool, envelope, now).Scan(
		&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyRunWrite(ctx, tenantID, runID)
		}
		return nil, err
	}
	return c, nil
}

// ListRunReceiptRefs returns the distinct non-empty tool-call receipt
// IDs across a conversation's runs, ordered (projector receipt_refs;
// tenant-scoped).
func (s *Store) ListRunReceiptRefs(ctx context.Context, tenantID, conversationID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT tc.receipt_id
		FROM tool_calls tc JOIN agent_runs r ON r.id = tc.run_id
		WHERE r.conversation_id = $1 AND tc.tenant_id = $2
		AND tc.receipt_id IS NOT NULL AND tc.receipt_id != ''
		ORDER BY tc.receipt_id`, conversationID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

// CompleteToolCall attaches the outcome + receipt to a tool call.
// Cross-tenant is NotFound (zero rows). Deliberately NOT closed-guarded:
// outcome recording is audit (P4 UNKNOWN reconciliation must land even
// if the conversation sealed mid-flight).
func (s *Store) CompleteToolCall(ctx context.Context, tenantID, id, outcome, receiptID string) error {
	tag, err := s.db.Exec(ctx, `UPDATE tool_calls SET outcome = $1,
		receipt_id = NULLIF($2, ''), updated_at = $3
		WHERE id = $4 AND tenant_id = $5`,
		outcome, receiptID, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
