package uiapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/intake"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// messageRequest is the UI wire for one browser message.
// client_ref is caller-generated idempotency (resubmits converge);
// conversation_id empty routes to the contact's open conversation.
type messageRequest struct {
	ConversationID string `json:"conversation_id"`
	Body           string `json:"body"`
	ClientRef      string `json:"client_ref"`
}

type messageResponse struct {
	ConversationID string `json:"conversation_id"`
	MessageID      string `json:"message_id"`
	RunID          string `json:"run_id"`
	IsNew          bool   `json:"is_new"`
	Dispatched     bool   `json:"dispatched"`
}

// handlePostMessage durably accepts one browser message through
// intake (dedup + message + run creation + dispatch enqueue).
// Same client_ref twice returns the ORIGINAL acceptance shape
// (intake converges; IsNew=false, no new work).
func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	if !s.authorize(w, r) {
		return
	}
	var req messageRequest
	if err := decodeStrict(w, r, maxBodyBytes, &req); err != nil {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "body")
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" || len(req.Body) > maxMsgBytes {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "body required, <= 8KB")
		return
	}
	if req.ClientRef == "" || len(req.ClientRef) > 128 {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "client_ref required, <= 128 chars")
		return
	}
	acc, err := s.intake.Accept(r.Context(), intake.Inbound{
		TenantID: s.tenant, ProjectID: s.project, Channel: WebChannel,
		EventID: req.ClientRef, ContactID: s.contact,
		ConversationID: req.ConversationID, Body: body,
	})
	if err != nil {
		// Intake errors are caller-caused (unknown conversation,
		// closed conversation, bad contact) or internal; never
		// leak store internals — map closed/unknown to gone.
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrClosed) {
			writeError(w, http.StatusGone, ErrCodeGone, "conversation unavailable")
			return
		}
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, messageResponse{
		ConversationID: acc.ConversationID, MessageID: acc.MessageID,
		RunID: acc.RunID, IsNew: acc.IsNew, Dispatched: acc.Dispatched,
	})
}

// currentResponse names the demo contact's current open
// conversation (empty id when none exists yet).
type currentResponse struct {
	ConversationID string `json:"conversation_id"`
	State          string `json:"state"`
	Generation     int    `json:"generation"`
}

// handleCurrent returns the newest open conversation (same
// newest-first order intake routes by — first open wins).
func (s *Server) handleCurrent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	if !s.authorize(w, r) {
		return
	}
	ids, err := s.store.ListConversationsByContact(r.Context(), s.tenant, s.contact)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	for _, id := range ids {
		conv, err := s.store.GetConversation(r.Context(), s.tenant, id)
		if err != nil {
			continue
		}
		if intake.IsOpenState(conv.State) {
			writeJSON(w, http.StatusOK, currentResponse{
				ConversationID: conv.ID, State: conv.State, Generation: conv.Generation,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, currentResponse{})
}

type messageDTO struct {
	ID          string  `json:"id"`
	Direction   string  `json:"direction"`
	Body        string  `json:"body"`
	SentAt      string  `json:"sent_at"`
	Status      *string `json:"status,omitempty"`
	ProposalRef *string `json:"proposal_ref,omitempty"`
	CreatedAt   string  `json:"created_at"`
}

type runDTO struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	UpdatedAt string `json:"updated_at"`
}

type conversationResponse struct {
	Conversation struct {
		ID         string `json:"id"`
		State      string `json:"state"`
		Generation int    `json:"generation"`
	} `json:"conversation"`
	Messages []messageDTO `json:"messages"`
	Runs     []runDTO     `json:"runs"`
}

// readMessageCap bounds one conversation read (oldest trimmed —
// the POC view shows recent history; full scrollback is out of
// scope, never silently partial: the cap is fixed + tested).
const readMessageCap = 100

// handleGetConversation serves one conversation with its messages
// (oldest first, last-100 window) and run summaries. Cross-tenant
// ids 404 uniformly (no existence oracle).
func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	if !s.authorize(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "conversation required")
		return
	}
	conv, err := s.store.GetConversation(r.Context(), s.tenant, id)
	if err != nil {
		writeError(w, http.StatusNotFound, ErrCodeNotFound, "no such conversation")
		return
	}
	msgs, err := s.store.ListMessages(r.Context(), s.tenant, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if len(msgs) > readMessageCap {
		msgs = msgs[len(msgs)-readMessageCap:]
	}
	runs, err := s.store.ListAgentRunsByConversation(r.Context(), s.tenant, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	var out conversationResponse
	out.Conversation.ID, out.Conversation.State, out.Conversation.Generation =
		conv.ID, conv.State, conv.Generation
	for _, m := range msgs {
		out.Messages = append(out.Messages, messageDTO{
			ID: m.ID, Direction: m.Direction, Body: m.Body,
			SentAt:      m.SentAt.UTC().Format(time.RFC3339Nano),
			Status:      m.Status,
			ProposalRef: m.ProposalRef,
			CreatedAt:   m.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	for _, rn := range runs {
		out.Runs = append(out.Runs, runDTO{
			ID: rn.ID, Status: rn.Status, Reason: rn.StopReason,
			UpdatedAt: rn.UpdatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	if out.Messages == nil {
		out.Messages = []messageDTO{}
	}
	if out.Runs == nil {
		out.Runs = []runDTO{}
	}
	writeJSON(w, http.StatusOK, out)
}
