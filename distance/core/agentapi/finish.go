package agentapi

import (
	"errors"
	"net/http"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// finishRequest closes one run: done (no reason) or stopped (reason
// required, bounded). Terminal runs never re-drain; the first
// outcome wins (lost responses replay safely).
type finishRequest struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

func (s *Server) handleFinish(w http.ResponseWriter, r *http.Request) {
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
	var req finishRequest
	if err := decodeStrict(w, r, s.maxBody, &req); err != nil {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "outcome + reason required")
		return
	}
	var reason string
	switch req.Outcome {
	case "done":
		if req.Reason != "" {
			writeError(w, http.StatusBadRequest, ErrCodeValidation, "done carries no reason")
			return
		}
	case "stopped":
		if req.Reason == "" || len(req.Reason) > 256 {
			writeError(w, http.StatusBadRequest, ErrCodeValidation, "stopped needs a reason (1..256)")
			return
		}
		reason = req.Reason
	default:
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "outcome must be done|stopped")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := s.store.WithTx(tx)
	// Finish gating (token + epoch + expiry + generation + state,
	// all under lock — but NO running-status gate): a stale agent
	// cannot finish another generation's run, and a live claim on
	// an already-terminal run converges below (first outcome wins).
	if _, err := verifyLockedForFinish(ctx, ts, tenant, runID, epoch, rand); err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	applied, status, stopReason, err := ts.FinishRun(ctx, tenant, runID, reason)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, ErrCodeNotFound, "unknown run")
			return
		}
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"applied": applied, "status": status, "stop_reason": stopReason,
	})
}
