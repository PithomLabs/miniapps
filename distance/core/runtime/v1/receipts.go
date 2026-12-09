package v1

import (
	"errors"
	"fmt"
	"time"
)

// Receipt kinds + modes mirror studio-receipt/v1 (A-11): kinds
// decision/refusal/effect/error (no 'void' — A-11 binds four), modes
// live/mock + scripted-double in evals.
const (
	ReceiptDecision = "decision"
	ReceiptRefusal  = "refusal"
	ReceiptEffect   = "effect"
	ReceiptError    = "error"

	ReceiptLive           = "live"
	ReceiptMock           = "mock"
	ReceiptScriptedDouble = "scripted-double"
)

// ReceiptDigests binds the run + policy + knowledge versions behind a
// receipt (mirrors studio-receipt/v1's required non-empty digests).
type ReceiptDigests struct {
	Run       string `json:"run"`
	Policy    string `json:"policy"`
	Knowledge string `json:"knowledge"`
}

// Receipt is one distance-agent-runtime/v1 receipt. Mirrors the
// studio-receipt/v1 spine (contract/version, id, correlation, kind,
// actor, timestamp, digests, typed detail, mode) with Distance-native
// correlation (run_id + conversation_id). Never carries credentials:
// no credential-shaped field exists, and the compat suite asserts the
// wire bytes contain no banned keys.
type Receipt struct {
	Contract       string         `json:"contract"`
	ReceiptID      string         `json:"receipt_id"`
	RunID          string         `json:"run_id"`
	ConversationID string         `json:"conversation_id"`
	Kind           string         `json:"kind"`
	Actor          string         `json:"actor"`
	At             time.Time      `json:"at"`
	Digests        ReceiptDigests `json:"digests"`
	Detail         map[string]any `json:"detail"`
	Mode           string         `json:"mode"`
}

// DecodeReceipt strict-decodes one receipt.
func DecodeReceipt(raw []byte) (*Receipt, error) {
	var r Receipt
	if err := decodeStrict(raw, &r); err != nil {
		return nil, err
	}
	return &r, r.Validate()
}

// Validate enforces the receipt invariants.
func (r *Receipt) Validate() error {
	if r.Contract != ContractID {
		return fmt.Errorf("contract: want exactly %q", ContractID)
	}
	for _, f := range []struct {
		name, val string
	}{
		{"receipt_id", r.ReceiptID},
		{"run_id", r.RunID},
		{"conversation_id", r.ConversationID},
		{"actor", r.Actor},
		{"digests.run", r.Digests.Run},
		{"digests.policy", r.Digests.Policy},
		{"digests.knowledge", r.Digests.Knowledge},
	} {
		if f.val == "" {
			return fmt.Errorf("%s: required", f.name)
		}
	}
	switch r.Kind {
	case ReceiptDecision, ReceiptRefusal, ReceiptEffect, ReceiptError:
	default:
		return fmt.Errorf("kind: unknown %q", r.Kind)
	}
	switch r.Mode {
	case ReceiptLive, ReceiptMock, ReceiptScriptedDouble:
	default:
		return fmt.Errorf("mode: unknown %q", r.Mode)
	}
	if r.At.IsZero() {
		return errors.New("at: required")
	}
	// Mirrors ValidateReceipt: detail is a typed (non-empty) object,
	// never a bare string.
	if len(r.Detail) == 0 {
		return errors.New("detail: want non-empty object")
	}
	return nil
}
