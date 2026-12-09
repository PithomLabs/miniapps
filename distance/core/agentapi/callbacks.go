package agentapi

import (
	"encoding/json"
	"net/http"

	"github.com/PithomLabs/miniapps/distance/core/callbacks"
	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
)

// History-append endpoints (tool results, events) verify the CLAIM
// only (token + epoch + expiry): they record already-authorized
// facts and are structurally incapable of new business actions (no
// effect, job, ledger, or transition writes anywhere on these
// paths). Epoch fencing still kills duplicate/superseded agents;
// expiry still bounds the window. Progress/heartbeat EXTEND agency
// (claim renewal), so they take the full fenced path instead.

// toolResultRequest reports one tool outcome against a checkpointed
// tool-call identity.
type toolResultRequest struct {
	ToolCallID string `json:"tool_call_id"`
	Outcome    string `json:"outcome"`
	ReceiptID  string `json:"receipt_id"`
}

var knownOutcomes = map[string]bool{
	string(v1.OutcomeOK): true, string(v1.OutcomeRefused): true,
	string(v1.OutcomeUnknown): true, string(v1.OutcomeExpired): true,
	string(v1.OutcomeBudgetExhausted): true, string(v1.OutcomeStaleGeneration): true,
}

func (s *Server) handleToolResult(w http.ResponseWriter, r *http.Request) {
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
	var req toolResultRequest
	if err := decodeStrict(w, r, s.maxBody, &req); err != nil ||
		req.ToolCallID == "" || !knownOutcomes[req.Outcome] || len(req.ReceiptID) > 256 {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "tool_call_id + known outcome required")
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
	if _, err := verifyClaimOnly(ctx, ts, tenant, runID, epoch, rand); err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	cp, err := ts.GetToolCheckpoint(ctx, tenant, runID, req.ToolCallID)
	if err != nil {
		writeError(w, http.StatusNotFound, ErrCodeNotFound, "unknown tool call")
		return
	}
	// Convergent writer (never raises on duplicates): the raising
	// P4 receiver would abort this tx on every repeat.
	applied, outcome, receipt, err := ts.RecordToolOutcome(ctx, tenant,
		callbacks.ToolCallKey(runID, req.ToolCallID), runID, cp.Tool, req.Outcome, req.ReceiptID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": applied, "outcome": outcome, "receipt_id": receipt})
}

// eventRequest appends one agent telemetry event. Kinds are closed:
// note (annotation) and stopped (terminal self-report — recorded,
// never transitions the run; Core owns lifecycle).
type eventRequest struct {
	EventID string          `json:"event_id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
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
	var req eventRequest
	if err := decodeStrict(w, r, s.maxBody, &req); err != nil ||
		req.EventID == "" || (req.Kind != "note" && req.Kind != "stopped") ||
		!isJSONObject(req.Payload) {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "event_id + kind(note|stopped) + JSON payload required")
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
	acc, err := verifyClaimOnly(ctx, ts, tenant, runID, epoch, rand)
	if err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	// Convergent writer (same tx-abort note as tool results).
	applied, err := ts.RecordRunEventApplied(ctx, tenant,
		callbacks.RunEventKey(runID, req.EventID), acc.Conv.ID, req.Kind, []byte(req.Payload))
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": applied})
}

// usageReport is the agent's cumulative usage counters (single
// writer per claim epoch; replace semantics).
type usageReport struct {
	ModelCalls   int64 `json:"model_calls"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	ToolCalls    int64 `json:"tool_calls"`
	USDMicro     int64 `json:"usd_micro"`
}

func (u usageReport) valid() bool {
	return u.ModelCalls >= 0 && u.InputTokens >= 0 && u.OutputTokens >= 0 &&
		u.ToolCalls >= 0 && u.USDMicro >= 0
}

// handleProgress records cumulative usage AND renews the claim
// atomically: progress extends agency, so it takes the full fenced
// path (a fenced agent's renewal fails and it must stop).
func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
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
	var rep usageReport
	if err := decodeStrict(w, r, s.maxBody, &rep); err != nil || !rep.valid() {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "non-negative usage counters required")
		return
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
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
	acc, err := verifyLocked(ctx, ts, tenant, runID, epoch, rand)
	if err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	if err := ts.UpdateAgentRun(ctx, tenant, runID, acc.Run.Status, raw, acc.Run.StopReason); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	next, err := ts.RenewClaim(ctx, tenant, runID, epoch, rand, s.claimTTL)
	if err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"expires_at": next.UTC().Format("2006-01-02T15:04:05Z")})
}
