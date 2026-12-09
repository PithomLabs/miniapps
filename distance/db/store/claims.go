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
	// ErrClaimDenied covers missing/expired/mismatched claims.
	ErrClaimDenied = errors.New("store: agent claim denied")
	// ErrClaimSkip is internal drain control flow: this candidate
	// is contended, ineligible, or live-claimed — try the next one.
	// Callers must not surface it (drain maps exhaustion to 404).
	ErrClaimSkip = errors.New("store: drain candidate skipped")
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

// DrainCandidate is one maybe-claimable run (IDs only; everything
// decided comes from locked re-reads inside TryClaimCandidate).
type DrainCandidate struct {
	RunID  string
	ConvID string
}

// TryClaimCandidate attempts one drain candidate inside the caller's
// tx (the caller commits on success, rolls back on skip/failure —
// rollback releases the skipped candidate's locks). Lock order is
// the global conv → run → claim (SKIP LOCKED throughout, so drains
// never block behind writers and never deadlock against them —
// see FindDrainCandidates): contended or ineligible candidates
// return ErrClaimSkip (try next), infrastructure failures return
// raw errors. Eligible: status running, generation current,
// conversation active_agent, pre-deadline, snapshotted digests, no
// live claim. The claim write is a single atomic upsert (insert,
// or reclaim-iff-expired): it never raises on conflicts, so the
// tx stays clean for the caller's next candidate.
func (s *Store) TryClaimCandidate(ctx context.Context, tenantID string, cand DrainCandidate, tokenHash []byte, ttl time.Duration, claimedBy string) (*AgentClaim, error) {
	conv, err := s.LockConversationSkipLocked(ctx, tenantID, cand.ConvID)
	if err != nil {
		return nil, fmt.Errorf("%w: conversation: %v", ErrClaimSkip, err)
	}
	rn, err := s.LockAgentRunSkipLocked(ctx, tenantID, cand.RunID)
	if err != nil {
		return nil, fmt.Errorf("%w: run: %v", ErrClaimSkip, err)
	}
	if rn.Status != RunRunning {
		return nil, fmt.Errorf("%w: run %s is %s", ErrClaimSkip, cand.RunID, rn.Status)
	}
	if rn.GenerationAtStart != conv.Generation || conv.State != ConvActiveAgent {
		return nil, fmt.Errorf("%w: run stale (gen %d vs %d, conv %s)",
			ErrClaimSkip, rn.GenerationAtStart, conv.Generation, conv.State)
	}
	if rn.Deadline != nil && !time.Now().UTC().Before(*rn.Deadline) {
		return nil, fmt.Errorf("%w: run past deadline", ErrClaimSkip)
	}
	if rn.PolicyDigest == nil || rn.KnowledgeDigest == nil {
		return nil, fmt.Errorf("%w: run never snapshotted", ErrClaimSkip)
	}
	now := time.Now().UTC()
	out := &AgentClaim{RunID: cand.RunID, TenantID: tenantID,
		TokenHash: tokenHash, ExpiresAt: now.Add(ttl), ClaimedBy: claimedBy}
	err = s.db.QueryRow(ctx, `INSERT INTO agent_claims
		(run_id, tenant_id, epoch, token_hash, expires_at, claimed_by,
		 created_at, updated_at)
		VALUES ($1, $2, 1, $3, $4, $5, $6, $6)
		ON CONFLICT (run_id) DO UPDATE SET epoch = agent_claims.epoch + 1,
		token_hash = $3, expires_at = $4, claimed_by = $5, updated_at = $6
		WHERE agent_claims.expires_at <= now()
		RETURNING epoch`,
		cand.RunID, tenantID, tokenHash, out.ExpiresAt, claimedBy, now).Scan(&out.Epoch)
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("%w: live claim elsewhere", ErrClaimSkip)
		}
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

// FindDrainCandidates lists maybe-claimable runs, oldest first:
// dispatched (running), digest-snapshotted,
// pre-deadline, generation-current, on an active_agent conversation,
// with no live claim. Deliberately lock-free: selection takes NO
// locks (a run-first lock here inverted the global conv → run →
// claim order against writers and could deadlock reclaim-vs-write
// races). Every candidate re-validates under conv → run → claim
// locks inside TryClaimCandidate, so staleness only ever skips —
// never mis-claims. Empty (not an error) when nothing qualifies.
func (s *Store) FindDrainCandidates(ctx context.Context, tenantID string, limit int) ([]DrainCandidate, error) {
	rows, err := s.db.Query(ctx, `SELECT r.id, r.conversation_id FROM agent_runs r
		JOIN conversations c ON c.id = r.conversation_id AND c.tenant_id = r.tenant_id
		LEFT JOIN agent_claims k ON k.run_id = r.id AND k.tenant_id = r.tenant_id
		WHERE r.tenant_id = $1
		AND r.status = 'running'
		AND r.policy_digest IS NOT NULL AND r.knowledge_digest IS NOT NULL
		AND (r.deadline IS NULL OR r.deadline > now())
		AND r.generation_at_start = c.generation
		AND c.state = 'active_agent'
		AND (k.run_id IS NULL OR k.expires_at <= now())
		ORDER BY r.created_at, r.id LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DrainCandidate
	for rows.Next() {
		var c DrainCandidate
		if err := rows.Scan(&c.RunID, &c.ConvID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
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
