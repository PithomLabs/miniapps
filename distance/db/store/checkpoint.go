package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
)

// canonJSON canonicalizes JSON for semantic comparison (Postgres
// JSONB normalizes whitespace/key order on round-trip, so raw bytes
// never compare equal reliably).
func canonJSON(b []byte) []byte {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return b
	}
	out, err := json.Marshal(v)
	if err != nil {
		return b
	}
	return out
}

// ErrCheckpointConflict covers resubmitted turns/tool calls whose
// content differs from the recorded logical identity: the checkpoint
// never silently accepts a second meaning for one ID, and replays
// never mint fresh effects merely because a provider ID changed.
var ErrCheckpointConflict = errors.New("store: checkpoint content conflict")

// AgentTurn is one Core-sequenced turn: the normalized model response
// persisted BEFORE any consequential proposal executes. AttemptKey
// makes turn submission idempotent (same key returns the recorded
// turn instead of minting a new sequence number).
type AgentTurn struct {
	RunID      string
	TurnSeq    int64
	AttemptKey string
	TenantID   string
	Intent     []byte
	ModelRef   string
}

// ToolCheckpoint is one tool call's stable identity + normalized
// input, assigned by Core at turn open. ToolCallID is deterministic
// in (turn_seq, tool_idx); input_hash pins the CANONICAL content
// the ID was issued for (sha256 over canonJSON, never raw bytes:
// the input column is JSONB, which normalizes whitespace and key
// order on write, so a raw-bytes hash would false-conflict on
// reclaim when bytes round-trip through the column).
type ToolCheckpoint struct {
	RunID      string
	TurnSeq    int64
	ToolIdx    int
	ToolCallID string
	TenantID   string
	Tool       string
	InputHash  []byte
	Input      []byte
	Intent     []byte
	AttemptKey string
}

// TurnCall is one proposed tool invocation inside a turn submission.
type TurnCall struct {
	Tool  string
	Input []byte
}

// GetCheckpoint returns every recorded tool call of a run (attempt
// key + intent + inputs, turn order) for reclaim resume: a
// replacement agent replays open turns with their recorded keys.
// Outcomes live in the P4 tool_calls table (converged by the
// callbacks receiver); proposal references live on
// effects/receipts/messages.
func (s *Store) GetCheckpoint(ctx context.Context, tenantID, runID string) ([]ToolCheckpoint, error) {
	rows, err := s.db.Query(ctx, `SELECT c.run_id, c.turn_seq, c.tool_idx,
		c.tool_call_id, c.tenant_id, c.tool, c.input_hash, c.input, c.intent,
		t.attempt_key
		FROM turn_checkpoints c
		JOIN agent_turns t ON t.run_id = c.run_id AND t.tenant_id = c.tenant_id
			AND t.turn_seq = c.turn_seq
		WHERE c.run_id = $1 AND c.tenant_id = $2
		ORDER BY c.turn_seq, c.tool_idx`, runID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToolCheckpoint
	for rows.Next() {
		var c ToolCheckpoint
		if err := rows.Scan(&c.RunID, &c.TurnSeq, &c.ToolIdx,
			&c.ToolCallID, &c.TenantID, &c.Tool, &c.InputHash,
			&c.Input, &c.Intent, &c.AttemptKey); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AssignedCall is Core's stable identity for one submitted call.
type AssignedCall struct {
	ToolCallID string
	ToolIdx    int
}

// OpenTurn persists one turn's normalized intent and assigns stable
// tool-call identities. Call on a tx-bound store with the run row
// already locked by the caller (turn sequences serialize per run).
// Resubmission with the same attempt key converges: identical intent
// returns the recorded assignments; differing intent is a conflict.
func (s *Store) OpenTurn(ctx context.Context, tenantID, runID, attemptKey string, intent []byte, modelRef string, calls []TurnCall) (int64, []AssignedCall, error) {
	var turn AgentTurn
	err := s.db.QueryRow(ctx, `SELECT run_id, turn_seq, attempt_key,
		tenant_id, intent, model_ref FROM agent_turns
		WHERE run_id = $1 AND tenant_id = $2 AND attempt_key = $3`,
		runID, tenantID, attemptKey).Scan(&turn.RunID, &turn.TurnSeq,
		&turn.AttemptKey, &turn.TenantID, &turn.Intent, &turn.ModelRef)
	if err == nil {
		if !bytes.Equal(canonJSON(turn.Intent), canonJSON(intent)) {
			return 0, nil, fmt.Errorf("%w: attempt %s", ErrCheckpointConflict, attemptKey)
		}
		// Same key + same intent but different calls is a conflict,
		// not a convergence: the recorded tool-call identities keep
		// their original content, and silently ignoring the new
		// calls would fork agent belief from Core truth. (model_ref
		// is provenance, not identity: same content replayed under
		// a different model tag still converges.)
		recorded, err := s.turnCalls(ctx, tenantID, runID, turn.TurnSeq)
		if err != nil {
			return 0, nil, err
		}
		if len(recorded) != len(calls) {
			return 0, nil, fmt.Errorf("%w: attempt %s call count", ErrCheckpointConflict, attemptKey)
		}
		for i := range calls {
			if recorded[i].Tool != calls[i].Tool ||
				!bytes.Equal(canonJSON(recorded[i].Input), canonJSON(calls[i].Input)) {
				return 0, nil, fmt.Errorf("%w: attempt %s call %d", ErrCheckpointConflict, attemptKey, i)
			}
		}
		_, assigned, err := s.toolAssignments(ctx, tenantID, runID, turn.TurnSeq)
		return turn.TurnSeq, assigned, err
	}
	if err != nil && !isNoRows(err) {
		return 0, nil, err
	}
	var seq int64
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(MAX(turn_seq), 0) + 1
		FROM agent_turns WHERE run_id = $1 AND tenant_id = $2`,
		runID, tenantID).Scan(&seq); err != nil {
		return 0, nil, err
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO agent_turns
		(run_id, turn_seq, attempt_key, tenant_id, intent, model_ref,
		 created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		runID, seq, attemptKey, tenantID, intent, modelRef,
		nowUTC()); err != nil {
		return 0, nil, err
	}
	assigned := make([]AssignedCall, 0, len(calls))
	for idx, c := range calls {
		id := fmt.Sprintf("tc_%d_%d", seq, idx)
		sum := sha256.Sum256(canonJSON(c.Input))
		if _, err := s.db.Exec(ctx, `INSERT INTO turn_checkpoints
			(run_id, turn_seq, tool_idx, tool_call_id, tenant_id, tool,
			 input_hash, input, intent, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			runID, seq, idx, id, tenantID, c.Tool, sum[:], c.Input,
			intent, nowUTC()); err != nil {
			return 0, nil, err
		}
		assigned = append(assigned, AssignedCall{ToolCallID: id, ToolIdx: idx})
	}
	return seq, assigned, nil
}

// turnCalls reads one turn's recorded calls in position order (for
// resubmit content comparison).
func (s *Store) turnCalls(ctx context.Context, tenantID, runID string, seq int64) ([]TurnCall, error) {
	rows, err := s.db.Query(ctx, `SELECT tool, input FROM turn_checkpoints
		WHERE run_id = $1 AND tenant_id = $2 AND turn_seq = $3
		ORDER BY tool_idx`, runID, tenantID, seq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnCall
	for rows.Next() {
		var c TurnCall
		if err := rows.Scan(&c.Tool, &c.Input); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) toolAssignments(ctx context.Context, tenantID, runID string, seq int64) (int64, []AssignedCall, error) {
	rows, err := s.db.Query(ctx, `SELECT tool_call_id, tool_idx
		FROM turn_checkpoints
		WHERE run_id = $1 AND tenant_id = $2 AND turn_seq = $3
		ORDER BY tool_idx`, runID, tenantID, seq)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var out []AssignedCall
	for rows.Next() {
		var a AssignedCall
		if err := rows.Scan(&a.ToolCallID, &a.ToolIdx); err != nil {
			return 0, nil, err
		}
		out = append(out, a)
	}
	return seq, out, rows.Err()
}

// GetToolCheckpoint reads one recorded tool call by stable identity
// (NotFound for unknown IDs — membership gate for result reports).
func (s *Store) GetToolCheckpoint(ctx context.Context, tenantID, runID, toolCallID string) (*ToolCheckpoint, error) {
	c := &ToolCheckpoint{}
	err := s.db.QueryRow(ctx, `SELECT run_id, turn_seq, tool_idx,
		tool_call_id, tenant_id, tool, input_hash, input, intent
		FROM turn_checkpoints
		WHERE run_id = $1 AND tenant_id = $2 AND tool_call_id = $3`,
		runID, tenantID, toolCallID).Scan(&c.RunID, &c.TurnSeq,
		&c.ToolIdx, &c.ToolCallID, &c.TenantID, &c.Tool,
		&c.InputHash, &c.Input, &c.Intent)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}

// CheckToolContent verifies a proposal references a recorded logical
// tool call with canonically identical input: unknown IDs are
// NotFound, differing content is a conflict (never a fresh effect).
// Both sides hash canonJSON (the stored hash is canonical too):
// cosmetic byte differences (whitespace, key order — including
// JSONB's own normalization on round-trip) never false-conflict.
func (s *Store) CheckToolContent(ctx context.Context, tenantID, runID, toolCallID, tool string, input []byte) error {
	var storedTool string
	var storedHash []byte
	err := s.db.QueryRow(ctx, `SELECT tool, input_hash FROM turn_checkpoints
		WHERE run_id = $1 AND tenant_id = $2 AND tool_call_id = $3`,
		runID, tenantID, toolCallID).Scan(&storedTool, &storedHash)
	if err != nil {
		return notFound(err)
	}
	sum := sha256.Sum256(canonJSON(input))
	if storedTool != tool || string(storedHash) != string(sum[:]) {
		return fmt.Errorf("%w: %s", ErrCheckpointConflict, toolCallID)
	}
	return nil
}

// ListRunToolCalls returns a run's recorded tool outcomes
// (insertion order) for reclaim resume. Pairs with GetCheckpoint:
// intent from the checkpoint, outcomes from here, proposals from
// effects/receipts/messages.
func (s *Store) ListRunToolCalls(ctx context.Context, tenantID, runID string) ([]ToolCall, error) {
	rows, err := s.db.Query(ctx, `SELECT id, tenant_id, run_id, tool,
		envelope, outcome, receipt_id, created_at, updated_at
		FROM tool_calls WHERE run_id = $1 AND tenant_id = $2
		ORDER BY created_at, id`, runID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToolCall
	for rows.Next() {
		var t ToolCall
		if err := rows.Scan(&t.ID, &t.TenantID, &t.RunID, &t.Tool,
			&t.Envelope, &t.Outcome, &t.ReceiptID, &t.CreatedAt,
			&t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
