package store

import (
	"context"
	"errors"
	"fmt"
)

// ErrDigestConflict covers a second digest snapshot disagreeing with
// the recorded pins (digests are write-once per run).
var ErrDigestConflict = errors.New("store: run digest conflict")

// DigestPins carries caller-built default pins (digests + validated
// blob refs, e.g. from the versioned corpus). The store never
// invents content identifiers: validation lives with the corpus,
// persistence here.
type DigestPins struct {
	Policy       string
	Knowledge    string
	PolicyRef    string
	KnowledgeRef string
	PolicyID     string
	KnowledgeID  string
	Version      string
}

// PinDefaultsAndSnapshot pins an unpinned conversation to the given
// defaults (ensuring their pack rows idempotently) and snapshots the
// run's digests — all on the caller's tx, which must already hold
// the conversation lock. Partial pins keep their values; only empty
// fields adopt defaults.
func (s *Store) PinDefaultsAndSnapshot(ctx context.Context, tenantID, convID, runID string, pins DigestPins) error {
	conv, err := s.GetConversation(ctx, tenantID, convID)
	if err != nil {
		return err
	}
	policyDigest, knowledgeDigest := conv.PolicyDigest, conv.KnowledgeDigest
	if policyDigest == "" {
		if err := s.EnsurePolicyBundle(ctx, tenantID, pins.PolicyID, conv.ProjectID, pins.Version, pins.Policy, pins.PolicyRef); err != nil {
			return err
		}
		policyDigest = pins.Policy
	}
	if knowledgeDigest == "" {
		if err := s.EnsureKnowledgePack(ctx, tenantID, pins.KnowledgeID, conv.ProjectID, pins.Version, pins.Knowledge, pins.KnowledgeRef); err != nil {
			return err
		}
		knowledgeDigest = pins.Knowledge
	}
	if policyDigest != conv.PolicyDigest || knowledgeDigest != conv.KnowledgeDigest {
		if err := s.PinConversationDigests(ctx, tenantID, convID, policyDigest, knowledgeDigest); err != nil {
			return err
		}
	}
	return s.SnapshotRunDigests(ctx, tenantID, runID, policyDigest, knowledgeDigest)
}

// SnapshotRunDigests pins a run's policy + knowledge digests. Call in
// the creation transaction (intake + replay paths). Only-if-null:
// identical re-snapshots converge, differing ones fail loudly.
// Empty string means explicitly no pack at creation; NULL (legacy
// rows) fails drain closed.
func (s *Store) SnapshotRunDigests(ctx context.Context, tenantID, runID, policyDigest, knowledgeDigest string) error {
	tag, err := s.db.Exec(ctx, `UPDATE agent_runs
		SET policy_digest = $1, knowledge_digest = $2, updated_at = $3
		WHERE id = $4 AND tenant_id = $5
		AND policy_digest IS NULL AND knowledge_digest IS NULL`,
		policyDigest, knowledgeDigest, nowUTC(), runID, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	rn, err := s.GetAgentRun(ctx, tenantID, runID)
	if err != nil {
		return err
	}
	if rn.PolicyDigest != nil && rn.KnowledgeDigest != nil &&
		*rn.PolicyDigest == policyDigest && *rn.KnowledgeDigest == knowledgeDigest {
		return nil
	}
	return fmt.Errorf("%w: run %s", ErrDigestConflict, runID)
}
