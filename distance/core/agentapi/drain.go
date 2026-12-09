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

// drainCandidateLimit bounds one drain's candidate scan (oldest
// first): enough to skip contended/stale rows without scanning the
// table; exhaustion 404s and the supervisor redrains.
const drainCandidateLimit = 16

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
	// Candidates first (lock-free pool read): selection takes no
	// locks, so drains never invert the global conv → run → claim
	// order against writers (a run-first lock here used to deadlock
	// reclaim-vs-write races). Each candidate attempt runs in its
	// own tx (skip rolls back, releasing its locks); the winning
	// tx also builds the context (consistent read under the held
	// conv+run locks) before committing.
	cands, err := s.store.FindDrainCandidates(ctx, req.Tenant, drainCandidateLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	for _, cand := range cands {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
			return
		}
		ts := s.store.WithTx(tx)
		claim, err := ts.TryClaimCandidate(ctx, req.Tenant, cand, store.HashClaimToken(tok), s.claimTTL, req.ClaimedBy)
		if err != nil {
			_ = tx.Rollback(ctx)
			if errors.Is(err, store.ErrClaimSkip) {
				continue
			}
			writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
			return
		}
		dto, err := s.buildContext(ctx, ts, req.Tenant, cand.RunID)
		if err != nil {
			_ = tx.Rollback(ctx)
			writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
			return
		}
		if err := tx.Commit(ctx); err != nil {
			writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
			return
		}
		writeJSON(w, http.StatusOK, drainResponse{
			RunID: cand.RunID, Tenant: req.Tenant, ConversationID: dto.Conversation.ID,
			Epoch: claim.Epoch, Token: MintClaimToken(tok, claim.Epoch),
			ExpiresAt: claim.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z"),
			Context:   dto, ClaimedBy: req.ClaimedBy,
		})
		return
	}
	// Nothing won (empty, contended, ineligible, or live-claimed):
	// uniform 404 — the supervisor redrains. (Drain is best-effort
	// discovery, not a reservation API: no 409.)
	writeError(w, http.StatusNotFound, ErrCodeGone, "no drainable run")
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
