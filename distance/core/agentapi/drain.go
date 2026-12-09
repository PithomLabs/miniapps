package agentapi

import (
	"crypto/rand"
	"errors"
	"net/http"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// drainRequest asks for one runnable run. Tenant scopes the search;
// claimedBy tags the agent instance (observability only).
type drainRequest struct {
	Tenant    string `json:"tenant"`
	ClaimedBy string `json:"claimed_by"`
}

type drainResponse struct {
	RunID          string      `json:"run_id"`
	Tenant         string      `json:"tenant"`
	ConversationID string      `json:"conversation_id"`
	Epoch          int64       `json:"epoch"`
	Token          string      `json:"token"`
	ExpiresAt      string      `json:"expires_at"`
	Context        *contextDTO `json:"context"`
	ClaimedBy      string      `json:"claimed_by"`
}

// handleDrain atomically finds + claims one eligible run and returns
// its full context (single round trip, consistent read). Bootstrap
// credential only (supervisor-issued, per-boot); the response token
// authorizes everything after. No eligible run is a 404 with a
// stable code (poll again), never an error.
func (s *Server) handleDrain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	raw, ok := bearerTokenRaw(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, ErrCodeAuth, "bootstrap credential required")
		return
	}
	if err := verifyBootstrap(s.bootstrapHash, raw); err != nil {
		writeError(w, http.StatusUnauthorized, ErrCodeAuth, "bootstrap credential required")
		return
	}
	var req drainRequest
	if err := decodeStrict(w, r, s.maxBody, &req); err != nil || req.Tenant == "" {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "tenant required")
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
	runID, err := ts.FindDrainableRun(ctx, req.Tenant)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			_ = tx.Rollback(ctx)
			writeError(w, http.StatusNotFound, ErrCodeGone, "no drainable run")
			return
		}
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	claim, err := ts.ClaimRun(ctx, req.Tenant, runID, store.HashClaimToken(tok), s.claimTTL, req.ClaimedBy)
	if err != nil {
		// Lost a drain race or the run moved: the agent retries.
		// Conflict (live claim) vs denied (ineligible) both mean
		// "not this run" — but stay distinguishable for tests.
		if errors.Is(err, store.ErrClaimConflict) {
			writeError(w, http.StatusConflict, ErrCodeConflict, "run claimed")
			return
		}
		writeError(w, http.StatusNotFound, ErrCodeGone, "run not drainable")
		return
	}
	dto, err := s.buildContext(ctx, ts, req.Tenant, runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, drainResponse{
		RunID: runID, Tenant: req.Tenant, ConversationID: dto.Conversation.ID,
		Epoch: claim.Epoch, Token: MintClaimToken(tok, claim.Epoch),
		ExpiresAt: claim.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z"),
		Context:   dto, ClaimedBy: req.ClaimedBy,
	})
}

// bearerTokenRaw extracts the raw bootstrap bearer (opaque bytes,
// hashed before compare; never logged, never echoed).
func bearerTokenRaw(r *http.Request) ([]byte, bool) {
	raw, ok := bearerRaw(r)
	if !ok {
		return nil, false
	}
	return []byte(raw), true
}
