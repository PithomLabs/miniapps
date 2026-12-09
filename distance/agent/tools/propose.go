package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
)

// Proposal input mirrors (pinned against v1.DecodeInput by the
// alignment test — same required keys, same unknown-field refusal).
type (
	bookInput struct {
		Slot           string `json:"slot"`
		ContactRef     string `json:"contact_ref"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	escalateInput struct {
		Reason          string `json:"reason"`
		DestinationHint string `json:"destination_hint"`
	}
	respondInput struct {
		Channel        string `json:"channel"`
		ThreadRef      string `json:"thread_ref"`
		Body           string `json:"body"`
		IdempotencyKey string `json:"idempotency_key"`
	}
)

// EffectKey derives the stable effect idempotency key
// ("p5:"+runID+":"+toolCallID). SHARED FORMAT with Core
// (agentapi.effectKey): Core verifies the envelope key against its
// own derivation, so any drift here 409s every proposal LOUDLY
// (never silent corruption). D-P5-06's live-API tests pin the
// alignment end to end; until then this comment is the contract.
func EffectKey(runID, toolCallID string) string {
	return "p5:" + runID + ":" + toolCallID
}

// claimMargin is the local fail-fast horizon: proposals refused
// without sending when the claim dies within this window (a send
// now would race expiry and lose).
const claimMargin = 5 * time.Second

// propose strict-validates one effect-tool input, builds the v1
// envelope, submits it through the write seam, and decodes +
// required-checks the receipt. Agent-side NOTHING executes: no
// booking, no transition, no message is created here — Core
// intake decides, and the receipt is only recorded.
func (r *Runner) propose(ctx context.Context, call Call, tool v1.Tool, required []string) (*Receipt, error) {
	if err := checkProposalInput(tool, call.Input); err != nil {
		return nil, err
	}
	now := r.now()
	if r.bind.ClaimExpiresAt.Before(now.Add(claimMargin)) {
		return nil, fmt.Errorf("%w: claim expires %v", ErrClaimExpiring, r.bind.ClaimExpiresAt.UTC().Format(time.RFC3339))
	}
	if call.TurnsLeft < 0 {
		return nil, fmt.Errorf("%w: turns_left must be >= 0", ErrBadInput)
	}
	if r.writer == nil {
		return nil, fmt.Errorf("%w: no Core writer configured", ErrUnavailable)
	}
	env := v1.Envelope{
		Contract:       v1.ContractID,
		Tenant:         r.bind.Tenant,
		Project:        r.bind.Project,
		ConversationID: r.bind.ConversationID,
		RunID:          r.bind.RunID,
		Generation:     r.bind.Generation,
		ToolCallID:     call.ToolCallID,
		IdempotencyKey: EffectKey(r.bind.RunID, call.ToolCallID),
		ExpiresAt:      r.bind.ClaimExpiresAt,
		Budget:         v1.Budgets{Turns: call.TurnsLeft, WallDeadline: r.bind.ClaimExpiresAt},
		Digests:        v1.Digests{Knowledge: r.bind.KnowledgeDigest, Policy: r.bind.PolicyDigest},
		Tool:           tool,
		Input:          call.Input,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("%w: envelope: %v", ErrBadInput, err)
	}
	got, err := r.writer.Submit(ctx, call.ToolCallID, raw)
	if err != nil {
		return nil, err
	}
	return decodeReceipt(tool, required, got)
}

// checkProposalInput strict-decodes + required-checks one proposal
// input against the v1-mirror schema for its tool.
func checkProposalInput(tool v1.Tool, raw json.RawMessage) error {
	switch tool {
	case v1.ToolBook:
		var in bookInput
		if err := decodeStrict(raw, &in); err != nil {
			return fmt.Errorf("%w: book: %v", ErrBadInput, err)
		}
		if in.Slot == "" || in.ContactRef == "" || in.IdempotencyKey == "" {
			return fmt.Errorf("%w: book.slot/contact_ref/idempotency_key: required", ErrBadInput)
		}
	case v1.ToolEscalate:
		var in escalateInput
		if err := decodeStrict(raw, &in); err != nil {
			return fmt.Errorf("%w: escalate: %v", ErrBadInput, err)
		}
		if in.Reason == "" {
			return fmt.Errorf("%w: escalate.reason: required", ErrBadInput)
		}
	case v1.ToolRespond:
		var in respondInput
		if err := decodeStrict(raw, &in); err != nil {
			return fmt.Errorf("%w: respond: %v", ErrBadInput, err)
		}
		if in.Channel == "" || in.Body == "" || in.IdempotencyKey == "" {
			return fmt.Errorf("%w: respond.channel/body/idempotency_key: required", ErrBadInput)
		}
	default:
		return fmt.Errorf("%w: %q", ErrUnknownTool, string(tool))
	}
	return nil
}

// decodeReceipt lenient-decodes a Core receipt and enforces the
// tool's required fields. Lenient SHAPE (Core owns its response
// vocabulary — new fields must not break the agent) but strict
// REQUIREMENTS (a receipt missing its IDs is a malformed refusal,
// never assumed success).
func decodeReceipt(tool v1.Tool, required []string, raw []byte) (*Receipt, error) {
	var rc Receipt
	if err := json.Unmarshal(raw, &rc); err != nil {
		return nil, fmt.Errorf("%w: %q: %v", ErrMalformedReceipt, string(tool), err)
	}
	have := map[string]string{
		"effect_id": rc.EffectID, "receipt_id": rc.ReceiptID,
		"message_id": rc.MessageID, "proposal_ref": rc.ProposalRef,
		"state": rc.State, "status": rc.Status,
	}
	for _, k := range required {
		if have[k] == "" {
			return nil, fmt.Errorf("%w: %q misses %q", ErrMalformedReceipt, string(tool), k)
		}
	}
	return &rc, nil
}
