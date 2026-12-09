package agentapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/PithomLabs/miniapps/distance/core/runtime/v1"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// turnRequest opens one agent turn: a caller attempt key (retry
// convergence), the normalized model response, and the proposed tool
// calls. Core assigns the turn sequence + stable tool-call IDs.
type turnRequest struct {
	AttemptKey string          `json:"attempt_key"`
	Intent     json.RawMessage `json:"intent"`
	ModelRef   string          `json:"model_ref"`
	Calls      []turnCall      `json:"calls"`
}

type turnCall struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

type turnResponse struct {
	TurnSeq     int64 `json:"turn_seq"`
	Assignments []struct {
		ToolCallID string `json:"tool_call_id"`
		ToolIdx    int    `json:"tool_idx"`
	} `json:"assignments"`
}

// handleOpenTurn persists intent + assigns stable identities in one
// tx (claim + generation + state verified under lock first). New
// business arming — full fencing, never claim-only.
func (s *Server) handleOpenTurn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	epoch, rand, err := bearerToken(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, ErrCodeAuth, "claim credential required")
		return
	}
	tenant, runID := r.PathValue("tenant"), r.PathValue("id")
	if tenant == "" || runID == "" {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "tenant and run required")
		return
	}
	var req turnRequest
	if err := decodeStrict(w, r, s.maxBody, &req); err != nil ||
		req.AttemptKey == "" || len(req.AttemptKey) > 128 ||
		!isJSONObject(req.Intent) || req.ModelRef == "" || len(req.ModelRef) > 128 {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "attempt_key, intent object, model_ref required")
		return
	}
	calls := make([]store.TurnCall, 0, len(req.Calls))
	for _, c := range req.Calls {
		if _, err := v1.Tool(c.Tool).Class(); err != nil {
			writeError(w, http.StatusBadRequest, ErrCodeValidation, "unknown tool")
			return
		}
		if !isJSONObject(c.Input) {
			writeError(w, http.StatusBadRequest, ErrCodeValidation, "tool input must be a JSON object")
			return
		}
		calls = append(calls, store.TurnCall{Tool: c.Tool, Input: []byte(c.Input)})
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := s.store.WithTx(tx)
	if _, err := verifyLocked(ctx, ts, tenant, runID, epoch, rand); err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	seq, assigned, err := ts.OpenTurn(ctx, tenant, runID, req.AttemptKey, []byte(req.Intent), req.ModelRef, calls)
	if err != nil {
		if errors.Is(err, store.ErrCheckpointConflict) {
			writeError(w, http.StatusConflict, ErrCodeConflict, "attempt key reused with different intent")
			return
		}
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	var resp turnResponse
	resp.TurnSeq = seq
	for _, a := range assigned {
		resp.Assignments = append(resp.Assignments, struct {
			ToolCallID string `json:"tool_call_id"`
			ToolIdx    int    `json:"tool_idx"`
		}{ToolCallID: a.ToolCallID, ToolIdx: a.ToolIdx})
	}
	writeJSON(w, http.StatusOK, resp)
}

func isJSONObject(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var v map[string]any
	return json.Unmarshal(raw, &v) == nil
}
