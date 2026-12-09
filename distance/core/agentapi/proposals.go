package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
)

// Proposals submit agent tool calls as durable Core work. Every
// proposal arrives as a full v1 envelope (strict-decoded +
// validated), cross-checked against the claimed run, and bound to a
// checkpointed tool-call identity. Resubmits converge on stable
// references; conflicting content is refused, never forked.

// proposalRequest wraps one v1 tool envelope with its checkpoint identity.
type proposalRequest struct {
	ToolCallID string          `json:"tool_call_id"`
	Envelope   json.RawMessage `json:"envelope"`
}

func (s *Server) handleProposal(w http.ResponseWriter, r *http.Request) {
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
	var req proposalRequest
	if err := decodeStrict(w, r, s.maxBody, &req); err != nil || req.ToolCallID == "" || len(req.Envelope) == 0 {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "tool_call_id + envelope required")
		return
	}
	env, err := v1.DecodeEnvelope(req.Envelope)
	if err != nil {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "malformed envelope")
		return
	}
	switch env.Tool {
	case v1.ToolBook, v1.ToolEscalate, v1.ToolRespond:
	default:
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "proposals accept effect tools only")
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
	// Envelope cross-checks: the agent asserts run/conv/generation/
	// digests/key; Core verifies every field against locked truth.
	// Wall clock for envelope expiry is the claim expiry (a proposal
	// cannot outlive its own claim).
	if env.Tenant != tenant || env.RunID != runID ||
		env.ConversationID != acc.Run.ConversationID ||
		env.ToolCallID != req.ToolCallID ||
		env.Generation != acc.Run.GenerationAtStart ||
		env.Digests.Knowledge != deref(acc.Run.KnowledgeDigest) ||
		env.Digests.Policy != deref(acc.Run.PolicyDigest) ||
		env.IdempotencyKey != effectKey(runID, req.ToolCallID) {
		writeError(w, http.StatusConflict, ErrCodeConflict, "envelope disagrees with run")
		return
	}
	if err := env.ValidateAt(time.Now().UTC(), acc.Claim.ExpiresAt); err != nil {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "envelope invalid")
		return
	}
	typed, err := env.DecodeInput()
	if err != nil {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "tool input invalid")
		return
	}
	if err := ts.CheckToolContent(ctx, tenant, runID, req.ToolCallID, string(env.Tool), env.Input); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, ErrCodeNotFound, "unknown tool call")
			return
		}
		writeError(w, http.StatusConflict, ErrCodeConflict, "tool content conflict")
		return
	}
	var resp any
	switch in := typed.(type) {
	case v1.BookInput:
		resp, err = s.proposeBook(ctx, tx, ts, tenant, acc, req.ToolCallID, in)
	case v1.EscalateInput:
		resp, err = s.proposeEscalate(ctx, ts, tenant, acc, req.ToolCallID, in)
	case v1.RespondInput:
		resp, err = s.proposeRespond(ctx, ts, tenant, acc, req.ToolCallID, in)
	default:
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "unsupported tool")
		return
	}
	if err != nil {
		var coded *proposalError
		if errors.As(err, &coded) {
			writeError(w, coded.status, coded.code, coded.msg)
			return
		}
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "unavailable")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// effectKey derives the stable effect idempotency key from run +
// checkpoint tool-call identity (never trusts agent minting).
func effectKey(runID, toolCallID string) string {
	return "p5:" + runID + ":" + toolCallID
}

// receiptID derives the stable proposal receipt ID the same way.
func receiptID(runID, toolCallID string) string {
	return "rcp_" + runID + "_" + toolCallID
}

type proposalError struct {
	status int
	code   string
	msg    string
}

func (e *proposalError) Error() string { return e.code + ": " + e.msg }

func perr(status int, code, msg string) *proposalError {
	return &proposalError{status: status, code: code, msg: msg}
}

// Slots are `resource@RFC3339` (strict P5-local rule, documented):
// resource charset-bound, instant future-dated, fixed 60-minute
// duration. Anything else is refused, never guessed.
var resourceRe = regexp.MustCompile(`^[A-Za-z0-9 _-]{1,64}$`)

func parseSlot(slot string, now time.Time) (resource string, start time.Time, err error) {
	at := strings.LastIndex(slot, "@")
	if at < 0 {
		return "", time.Time{}, errors.New("slot: want resource@RFC3339")
	}
	resource, ts := slot[:at], slot[at+1:]
	if !resourceRe.MatchString(resource) {
		return "", time.Time{}, errors.New("slot: bad resource")
	}
	start, err = time.Parse(time.RFC3339, ts)
	if err != nil {
		return "", time.Time{}, errors.New("slot: bad timestamp")
	}
	if !start.After(now) {
		return "", time.Time{}, errors.New("slot: must be future-dated")
	}
	return resource, start, nil
}

func (s *Server) proposeBook(ctx context.Context, tx pgx.Tx, ts *store.Store, tenant string, acc *runAccess, toolCallID string, in v1.BookInput) (any, error) {
	resource, start, err := parseSlot(in.Slot, time.Now().UTC())
	if err != nil {
		return nil, perr(http.StatusBadRequest, ErrCodeValidation, err.Error())
	}
	conv, err := ts.GetConversation(ctx, tenant, acc.Run.ConversationID)
	if err != nil {
		return nil, err
	}
	if in.ContactRef != conv.ContactID {
		return nil, perr(http.StatusBadRequest, ErrCodeValidation, "contact_ref mismatch")
	}
	key := effectKey(acc.Run.ID, toolCallID)
	// Effect FIRST: the idempotency key gates the whole proposal.
	// applied=false means a prior identical tx committed — return
	// the ORIGINAL effect + receipt without creating a second
	// booking, subject, job, or receipt row. (Booking-first would
	// leak a spare booking row per duplicate; error-tolerance here
	// would abort the tx — EnsureEffect does neither.)
	efID, err := store.NewID("ef")
	if err != nil {
		return nil, err
	}
	applied, ef, err := ts.EnsureEffect(ctx, tenant, efID, conv.ID, "book", key, acc.Run.GenerationAtStart)
	if err != nil {
		return nil, err
	}
	rc := receiptID(acc.Run.ID, toolCallID)
	if !applied {
		if ef.ConversationID != conv.ID {
			return nil, perr(http.StatusConflict, ErrCodeConflict, "key collision")
		}
		return map[string]any{"effect_id": ef.ID, "receipt_id": rc, "status": "pending"}, nil
	}
	end := start.Add(time.Hour)
	holdExpiry := time.Now().UTC().Add(15 * time.Minute)
	bkID, err := store.NewID("bk")
	if err != nil {
		return nil, err
	}
	if _, err := ts.CreateBooking(ctx, tenant, bkID, conv.ID, resource, start, end, holdExpiry); err != nil {
		return nil, err
	}
	if err := ts.AttachEffectSubject(ctx, tenant, efID, "booking", bkID); err != nil {
		return nil, err
	}
	args := &jobs.ExecuteArgs{
		TenantArgs:     &t1river.TenantArgs{},
		EffectID:       efID,
		RunID:          acc.Run.ID,
		ConversationID: conv.ID,
	}
	if _, err := t1river.EnqueueTx(ctx, tx, s.river, s.t1auth, tenant, args, nil); err != nil {
		return nil, err
	}
	dig := []byte(`{"run":` + jsonQuote(acc.Run.ID) + `,"tool_call":` + jsonQuote(toolCallID) + `}`)
	if err := ts.EnsureReceipt(ctx, tenant, rc, store.ReceiptDecision, store.ReceiptLive, dig, "agentapi"); err != nil {
		return nil, err
	}
	return map[string]any{"effect_id": efID, "receipt_id": rc, "status": "pending"}, nil
}

func (s *Server) proposeEscalate(ctx context.Context, ts *store.Store, tenant string, acc *runAccess, toolCallID string, in v1.EscalateInput) (any, error) {
	rc := receiptID(acc.Run.ID, toolCallID)
	if existing, err := ts.GetReceipt(ctx, tenant, rc); err == nil {
		return map[string]any{"receipt_id": existing.ID, "state": acc.Conv.State}, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	moved, err := s.mach.TransitionWithStore(ctx, ts, tenant, acc.Run.ConversationID, machine.Escalate, in.Reason)
	if err != nil {
		// Lost a race with a duplicate escalate? Converge instead
		// of failing: a present receipt proves the duplicate won.
		if existing, rerr := ts.GetReceipt(ctx, tenant, rc); rerr == nil {
			return map[string]any{"receipt_id": existing.ID, "state": acc.Conv.State}, nil
		}
		return nil, perr(http.StatusConflict, ErrCodeConflict, "escalation not allowed from this state")
	}
	dig := []byte(`{"run":` + jsonQuote(acc.Run.ID) + `,"tool_call":` + jsonQuote(toolCallID) + `}`)
	if err := ts.EnsureReceipt(ctx, tenant, rc, store.ReceiptDecision, store.ReceiptLive, dig, "agentapi"); err != nil {
		return nil, err
	}
	return map[string]any{"receipt_id": rc, "state": moved.State}, nil
}

func (s *Server) proposeRespond(ctx context.Context, ts *store.Store, tenant string, acc *runAccess, toolCallID string, in v1.RespondInput) (any, error) {
	ref := "pr_" + acc.Run.ID + "_" + toolCallID
	msgID, err := store.NewID("ms")
	if err != nil {
		return nil, err
	}
	m, err := ts.ProposeResponseMessage(ctx, tenant, msgID, acc.Run.ConversationID, in.Channel, in.ThreadRef, in.Body, ref)
	if err != nil {
		if errors.Is(err, store.ErrCheckpointConflict) {
			return nil, perr(http.StatusConflict, ErrCodeConflict, "message content conflict")
		}
		return nil, err
	}
	rc := receiptID(acc.Run.ID, toolCallID)
	dig := []byte(`{"run":` + jsonQuote(acc.Run.ID) + `,"tool_call":` + jsonQuote(toolCallID) + `}`)
	if err := ts.EnsureReceipt(ctx, tenant, rc, store.ReceiptDecision, store.ReceiptLive, dig, "agentapi"); err != nil {
		return nil, err
	}
	// NOTE: nothing here enqueues delivery. The message stays
	// explicitly pending + undelivered; P6 owns the channel path.
	return map[string]any{"message_id": m.ID, "proposal_ref": *m.ProposalRef, "receipt_id": rc}, nil
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
