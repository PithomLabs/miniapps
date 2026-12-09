package store

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"
)

// Agent-claim errors (D-P5-02). The API maps these to typed HTTP
// failures; none is retryable by the same token.
var (
	// ErrClaimDenied covers missing/expired/mismatched claims and
	// ineligible runs (wrong status, stale generation, inactive
	// conversation, past deadline, never snapshotted).
	ErrClaimDenied = errors.New("store: agent claim denied")
	// ErrClaimConflict covers a live claim held by another epoch
	// (duplicate drain loses; reclaim only past expiry).
	ErrClaimConflict = errors.New("store: agent claim live elsewhere")
)

// AgentClaim is one run's process-ownership record: exactly one live
// claim per run, epoch strictly increasing across reclaims. Only the
// token SHA-256 is stored; the token itself travels once (drain
// response) and thereafter as a bearer the server re-hashes.
type AgentClaim struct {
	RunID     string
	TenantID  string
	Epoch     int64
	TokenHash []byte
	ExpiresAt time.Time
	ClaimedBy string
}

// HashClaimToken hashes a bearer token for storage/compare.
func HashClaimToken(token []byte) []byte {
	sum := sha256.Sum256(token)
	return sum[:]
}

// ClaimRun atomically drains one run to the caller: it locks the
// conversation (serializing against takeover) and the run (serializing
// concurrent drains), verifies drain eligibility, then mints or
// advances the claim epoch. Call on a tx-bound store; the caller
// commits. Eligible: status running (dispatched + gated — never
// pre-gate pending), no live claim, pre-deadline, snapshotted
// digests, generation current, conversation active_agent.
func (s *Store) ClaimRun(ctx context.Context, tenantID, runID string, tokenHash []byte, ttl time.Duration, claimedBy string) (*AgentClaim, error) {
	// Conversation lock first (global order: conversations before
	// everything else — takeover takes only this lock, so no cycle).
	// The unlocked run read below fetches only the immutable
	// conversation ID; everything decided comes from locked re-reads.
	probe, err := s.GetAgentRun(ctx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	conv, err := s.LockConversation(ctx, tenantID, probe.ConversationID)
	if err != nil {
		return nil, err
	}
	var rn AgentRun
	err = s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id,
		generation_at_start, status, budget_snapshot, usage, stop_reason,
		lease_until, deadline, policy_digest, knowledge_digest,
		created_at, updated_at FROM agent_runs
		WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, runID, tenantID).Scan(
		&rn.ID, &rn.TenantID, &rn.ConversationID, &rn.GenerationAtStart,
		&rn.Status, &rn.BudgetSnapshot, &rn.Usage, &rn.StopReason,
		&rn.LeaseUntil, &rn.Deadline, &rn.PolicyDigest, &rn.KnowledgeDigest,
		&rn.CreatedAt, &rn.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	if rn.Status != RunRunning {
		return nil, fmt.Errorf("%w: run %s is %s", ErrClaimDenied, runID, rn.Status)
	}
	if rn.GenerationAtStart != conv.Generation || conv.State != ConvActiveAgent {
		return nil, fmt.Errorf("%w: run stale (gen %d vs %d, conv %s)",
			ErrClaimDenied, rn.GenerationAtStart, conv.Generation, conv.State)
	}
	if rn.Deadline != nil && !time.Now().UTC().Before(*rn.Deadline) {
		return nil, fmt.Errorf("%w: run past deadline", ErrClaimDenied)
	}
	if rn.PolicyDigest == nil || rn.KnowledgeDigest == nil {
		return nil, fmt.Errorf("%w: run never snapshotted", ErrClaimDenied)
	}
	var cur AgentClaim
	err = s.db.QueryRow(ctx, `SELECT run_id, tenant_id, epoch, token_hash,
		expires_at, claimed_by FROM agent_claims
		WHERE run_id = $1 AND tenant_id = $2 FOR UPDATE`,
		runID, tenantID).Scan(&cur.RunID, &cur.TenantID, &cur.Epoch,
		&cur.TokenHash, &cur.ExpiresAt, &cur.ClaimedBy)
	now := time.Now().UTC()
	switch {
	case err != nil && !isNoRows(err):
		return nil, err
	case err == nil && now.Before(cur.ExpiresAt):
		return nil, fmt.Errorf("%w: epoch %d live", ErrClaimConflict, cur.Epoch)
	}
	next := int64(1)
	if err == nil {
		next = cur.Epoch + 1
	}
	out := &AgentClaim{RunID: runID, TenantID: tenantID, Epoch: next,
		TokenHash: tokenHash, ExpiresAt: now.Add(ttl), ClaimedBy: claimedBy}
	if _, err := s.db.Exec(ctx, `INSERT INTO agent_claims
		(run_id, tenant_id, epoch, token_hash, expires_at, claimed_by,
		 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (run_id) DO UPDATE SET epoch = $3, token_hash = $4,
		expires_at = $5, claimed_by = $6, updated_at = $7`,
		runID, tenantID, next, tokenHash, out.ExpiresAt, claimedBy, now); err != nil {
		return nil, err
	}
	return out, nil
}

// VerifyClaim checks epoch + token + expiry against a fresh read (no
// lock: for read paths and as the prelude to locked writes, which
// re-verify under lock themselves).
func (s *Store) VerifyClaim(ctx context.Context, tenantID, runID string, epoch int64, token []byte) error {
	var stored AgentClaim
	err := s.db.QueryRow(ctx, `SELECT run_id, tenant_id, epoch, token_hash,
		expires_at, claimed_by FROM agent_claims
		WHERE run_id = $1 AND tenant_id = $2`,
		runID, tenantID).Scan(&stored.RunID, &stored.TenantID, &stored.Epoch,
		&stored.TokenHash, &stored.ExpiresAt, &stored.ClaimedBy)
	if err != nil {
		if isNoRows(err) {
			return fmt.Errorf("%w: no claim", ErrClaimDenied)
		}
		return err
	}
	if stored.Epoch != epoch ||
		subtle.ConstantTimeCompare(stored.TokenHash, HashClaimToken(token)) != 1 {
		return fmt.Errorf("%w: epoch/token mismatch", ErrClaimDenied)
	}
	if !time.Now().UTC().Before(stored.ExpiresAt) {
		return fmt.Errorf("%w: expired", ErrClaimDenied)
	}
	return nil
}

// RenewClaim extends a verified claim (call on a tx-bound store
// inside the operation the renewal rides with, e.g. progress write).
func (s *Store) RenewClaim(ctx context.Context, tenantID, runID string, epoch int64, token []byte, ttl time.Duration) (time.Time, error) {
	var stored AgentClaim
	err := s.db.QueryRow(ctx, `SELECT run_id, tenant_id, epoch, token_hash,
		expires_at, claimed_by FROM agent_claims
		WHERE run_id = $1 AND tenant_id = $2 FOR UPDATE`,
		runID, tenantID).Scan(&stored.RunID, &stored.TenantID, &stored.Epoch,
		&stored.TokenHash, &stored.ExpiresAt, &stored.ClaimedBy)
	if err != nil {
		if isNoRows(err) {
			return time.Time{}, fmt.Errorf("%w: no claim", ErrClaimDenied)
		}
		return time.Time{}, err
	}
	if stored.Epoch != epoch ||
		subtle.ConstantTimeCompare(stored.TokenHash, HashClaimToken(token)) != 1 {
		return time.Time{}, fmt.Errorf("%w: epoch/token mismatch", ErrClaimDenied)
	}
	if !time.Now().UTC().Before(stored.ExpiresAt) {
		return time.Time{}, fmt.Errorf("%w: expired", ErrClaimDenied)
	}
	next := time.Now().UTC().Add(ttl)
	if _, err := s.db.Exec(ctx, `UPDATE agent_claims SET expires_at = $1,
		updated_at = $1 WHERE run_id = $2 AND tenant_id = $3`,
		next, runID, tenantID); err != nil {
		return time.Time{}, err
	}
	return next, nil
}

// LockClaim reads one claim holding the row lock (FOR UPDATE).
// Tx-only: serializes mutating ops against concurrent renew/reclaim
// of the same run. Never returns the token (hash only).
func (s *Store) LockClaim(ctx context.Context, tenantID, runID string) (*AgentClaim, error) {
	c := &AgentClaim{}
	err := s.db.QueryRow(ctx, `SELECT run_id, tenant_id, epoch, token_hash,
		expires_at, claimed_by FROM agent_claims
		WHERE run_id = $1 AND tenant_id = $2 FOR UPDATE`,
		runID, tenantID).Scan(&c.RunID, &c.TenantID, &c.Epoch,
		&c.TokenHash, &c.ExpiresAt, &c.ClaimedBy)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}

// FindDrainableRun returns one claimable run: dispatched (running),
// digest-snapshotted, pre-deadline, generation-current, on an
// active_agent conversation, with no live claim. SKIP LOCKED lets
// concurrent drains race safely (exactly one wins each run). Call on
// a tx-bound store; the caller claims the winner in the same tx.
func (s *Store) FindDrainableRun(ctx context.Context, tenantID string) (string, error) {
	var runID string
	err := s.db.QueryRow(ctx, `SELECT r.id FROM agent_runs r
		JOIN conversations c ON c.id = r.conversation_id AND c.tenant_id = r.tenant_id
		LEFT JOIN agent_claims k ON k.run_id = r.id AND k.tenant_id = r.tenant_id
		WHERE r.tenant_id = $1
		AND r.status = 'running'
		AND r.policy_digest IS NOT NULL AND r.knowledge_digest IS NOT NULL
		AND (r.deadline IS NULL OR r.deadline > now())
		AND r.generation_at_start = c.generation
		AND c.state = 'active_agent'
		AND (k.run_id IS NULL OR k.expires_at <= now())
		ORDER BY r.created_at, r.id LIMIT 1
		FOR UPDATE OF r SKIP LOCKED`, tenantID).Scan(&runID)
	if err != nil {
		return "", notFound(err)
	}
	return runID, nil
}

// FinishRun transitions a running run to terminal (succeeded +
// stop reason, "" for done). Call on a tx-bound store AFTER
// verifyLocked (claim + generation + state proven in-tx).
// Idempotent first-wins: an already-non-running run returns
// applied=false with its recorded status/reason (a lost finish
// response replays safely; a second outcome never overwrites the
// first). The claim row is left to expire (one row per run ever —
// reclaims update in place, so no sweep is needed; drain only
// takes running runs, so terminal runs never re-drain).
func (s *Store) FinishRun(ctx context.Context, tenantID, id, reason string) (applied bool, status, stopReason string, err error) {
	var cur, curReason string
	err = s.db.QueryRow(ctx, `SELECT status, stop_reason FROM agent_runs
		WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(&cur, &curReason)
	if err != nil {
		return false, "", "", notFound(err)
	}
	if cur != RunRunning {
		return false, cur, curReason, nil
	}
	tag, err := s.db.Exec(ctx, `UPDATE agent_runs SET status = $1,
		stop_reason = $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5 AND status = $6`,
		RunSucceeded, reason, nowUTC(), id, tenantID, RunRunning)
	if err != nil {
		return false, "", "", err
	}
	if tag.RowsAffected() == 0 {
		// Lost a race with a concurrent finish: read the winner.
		if rerr := s.db.QueryRow(ctx, `SELECT status, stop_reason FROM agent_runs
			WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(&cur, &curReason); rerr != nil {
			return false, "", "", notFound(rerr)
		}
		return false, cur, curReason, nil
	}
	return true, RunSucceeded, reason, nil
}

// GetClaim reads one claim (observability/tests; never returns the token).
func (s *Store) GetClaim(ctx context.Context, tenantID, runID string) (*AgentClaim, error) {
	c := &AgentClaim{}
	err := s.db.QueryRow(ctx, `SELECT run_id, tenant_id, epoch, token_hash,
		expires_at, claimed_by FROM agent_claims
		WHERE run_id = $1 AND tenant_id = $2`,
		runID, tenantID).Scan(&c.RunID, &c.TenantID, &c.Epoch,
		&c.TokenHash, &c.ExpiresAt, &c.ClaimedBy)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}
