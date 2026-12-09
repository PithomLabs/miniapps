package agentapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// contextDTO is the full run context served to a claimed agent:
// conversation slice, pinned knowledge + policy content, remaining
// budgets (advisory — Core enforces), generation fencing facts, and
// the durable checkpoint (turns + completed tool results) for resume.
type contextDTO struct {
	Run          runDTO          `json:"run"`
	Conversation convoDTO        `json:"conversation"`
	Knowledge    blobDTO         `json:"knowledge"`
	Policy       blobDTO         `json:"policy"`
	Budgets      []budgetDTO     `json:"budgets"`
	Checkpoint   []checkpointDTO `json:"checkpoint"`
	ToolResults  []toolResultDTO `json:"tool_results"`
	Messages     messagesDTO     `json:"messages"`
}

type runDTO struct {
	ID                string `json:"id"`
	Status            string `json:"status"`
	GenerationAtStart int    `json:"generation_at_start"`
	Usage             string `json:"usage"`
	StopReason        string `json:"stop_reason"`
}

type convoDTO struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	State      string `json:"state"`
	Generation int    `json:"generation"`
}

type blobDTO struct {
	Digest  string `json:"digest"`
	Content string `json:"content"`
}

type budgetDTO struct {
	Scope      string `json:"scope"`
	CapMinor   int64  `json:"cap_minor"`
	SpentMinor int64  `json:"spent_minor"`
	Found      bool   `json:"found"`
}

type checkpointDTO struct {
	TurnSeq    int64  `json:"turn_seq"`
	ToolIdx    int    `json:"tool_idx"`
	ToolCallID string `json:"tool_call_id"`
	Tool       string `json:"tool"`
	Input      string `json:"input"`
	Intent     string `json:"intent"`
	AttemptKey string `json:"attempt_key"`
}

type toolResultDTO struct {
	ToolCallID string `json:"tool_call_id"`
	Tool       string `json:"tool"`
	Outcome    string `json:"outcome"`
	ReceiptID  string `json:"receipt_id"`
}

type messageDTO struct {
	ID        string `json:"id"`
	Direction string `json:"direction"`
	Channel   string `json:"channel"`
	ThreadRef string `json:"thread_ref"`
	Body      string `json:"body"`
}

type messagesDTO struct {
	Recent    []messageDTO `json:"recent"`
	Total     int          `json:"total"`
	Truncated bool         `json:"truncated"`
}

// handleContext serves one claimed run's context (fresh verification;
// read-only, so no tx lock — see verifyFresh's TOCTOU note). Tenant
// comes from the path; a mismatched bearer fails uniformly fenced
// (no tenant oracle: wrong tenant and bad token are one 403).
func (s *Server) handleContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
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
	if _, err := verifyFresh(r.Context(), s.store, tenant, runID, epoch, rand); err != nil {
		writeError(w, http.StatusForbidden, ErrCodeFenced, "fenced")
		return
	}
	dto, err := s.buildContext(r.Context(), s.store, tenant, runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// buildContext assembles one run's context on any store binding
// (pool for reads; the drain tx for atomic claim+read).
func (s *Server) buildContext(ctx context.Context, st *store.Store, tenant, runID string) (*contextDTO, error) {
	rn, err := st.GetAgentRun(ctx, tenant, runID)
	if err != nil {
		return nil, err
	}
	conv, err := st.GetConversation(ctx, tenant, rn.ConversationID)
	if err != nil {
		return nil, err
	}
	kb, err := s.resolvePinned(ctx, st, deref(rn.KnowledgeDigest), "knowledge")
	if err != nil {
		return nil, err
	}
	pol, err := s.resolvePinned(ctx, st, deref(rn.PolicyDigest), "policy")
	if err != nil {
		return nil, err
	}
	dto := &contextDTO{
		Run: runDTO{ID: rn.ID, Status: rn.Status, GenerationAtStart: rn.GenerationAtStart,
			Usage: string(rn.Usage), StopReason: rn.StopReason},
		Conversation: convoDTO{ID: conv.ID, ProjectID: conv.ProjectID, State: conv.State, Generation: conv.Generation},
		Knowledge:    kb,
		Policy:       pol,
	}
	dto.Budgets = s.budgetSnapshot(ctx, st, tenant, rn)
	cp, err := st.GetCheckpoint(ctx, tenant, runID)
	if err != nil {
		return nil, err
	}
	for _, c := range cp {
		dto.Checkpoint = append(dto.Checkpoint, checkpointDTO{
			TurnSeq: c.TurnSeq, ToolIdx: c.ToolIdx, ToolCallID: c.ToolCallID,
			Tool: c.Tool, Input: string(c.Input), Intent: string(c.Intent),
			AttemptKey: c.AttemptKey,
		})
	}
	trs, err := st.ListRunToolCalls(ctx, tenant, runID)
	if err != nil {
		return nil, err
	}
	for _, t := range trs {
		id, err := parseToolRowID(runID, t.ID)
		if err != nil {
			return nil, err
		}
		dto.ToolResults = append(dto.ToolResults, toolResultDTO{
			ToolCallID: id, Tool: t.Tool, Outcome: t.Outcome, ReceiptID: t.ReceiptID,
		})
	}
	msgs, err := st.ListMessages(ctx, tenant, rn.ConversationID)
	if err != nil {
		return nil, err
	}
	dto.Messages.Total = len(msgs)
	start := 0
	if len(msgs) > s.msgCap {
		start = len(msgs) - s.msgCap
		dto.Messages.Truncated = true
	}
	for _, m := range msgs[start:] {
		dto.Messages.Recent = append(dto.Messages.Recent, messageDTO{
			ID: m.ID, Direction: m.Direction, Channel: m.Channel,
			ThreadRef: m.ThreadRef, Body: m.Body,
		})
	}
	return dto, nil
}

// parseToolRowID recovers the stable tool_call_id from a callback row
// ID (`tc/<runID>/<escaped tool_call_id>`). Unparseable rows fail
// the context loudly: silent mis-correlation would be worse.
func parseToolRowID(runID, rowID string) (string, error) {
	rest, ok := strings.CutPrefix(rowID, "tc/"+runID+"/")
	if !ok || rest == "" {
		return "", errors.New("agentapi: tool row outside run")
	}
	rest = strings.ReplaceAll(rest, "%2F", "/")
	rest = strings.ReplaceAll(rest, "%25", "%")
	return rest, nil
}

// resolvePinned serves verified content for a run-pinned digest.
// Empty digest = explicitly no pack (omitted, not an error).
// Missing/corrupt content fails the whole context (fail-closed:
// serving a run with unverifiable knowledge would silently
// unground it).
func (s *Server) resolvePinned(ctx context.Context, st *store.Store, digest, kind string) (blobDTO, error) {
	if digest == "" {
		return blobDTO{}, nil
	}
	var blobRef string
	if kind == "knowledge" {
		pack, err := st.GetKnowledgePackByDigest(ctx, digest)
		if err != nil {
			return blobDTO{}, err
		}
		blobRef = pack.BlobRef
	} else {
		pack, err := st.GetPolicyBundleByDigest(ctx, digest)
		if err != nil {
			return blobDTO{}, err
		}
		blobRef = pack.BlobRef
	}
	content, err := resolveBlob(blobRef, digest)
	if err != nil {
		return blobDTO{}, err
	}
	return blobDTO{Digest: digest, Content: string(content)}, nil
}

func (s *Server) budgetSnapshot(ctx context.Context, st *store.Store, tenant string, rn *store.AgentRun) []budgetDTO {
	out := []budgetDTO{}
	for _, id := range []string{"lg_" + rn.ConversationID, "lg_run_" + rn.ID} {
		lg, err := st.GetLedger(ctx, tenant, id)
		if err != nil {
			out = append(out, budgetDTO{Scope: id, Found: false})
			continue
		}
		out = append(out, budgetDTO{Scope: id, CapMinor: lg.CapMinor, SpentMinor: lg.SpentMinor, Found: true})
	}
	return out
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
