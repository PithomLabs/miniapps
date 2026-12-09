package v1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ContractID is the only accepted contract version. Negotiation is
// explicitly out of scope (A-11 open point): stale versions are
// refused, never adapted.
const ContractID = "distance-agent-runtime/v1"

// Digests pins the knowledge + policy versions a message was built
// under. Stale digests are refused Core-side (P4); P3 validates shape.
type Digests struct {
	Knowledge string `json:"knowledge"`
	Policy    string `json:"policy"`
}

func (d Digests) validate() error {
	if d.Knowledge == "" {
		return errors.New("digests.knowledge: required")
	}
	if d.Policy == "" {
		return errors.New("digests.policy: required")
	}
	return nil
}

// Envelope wraps every tool call and run message (A-11). Timeouts:
// ExpiresAt is the call deadline (must be future-dated and within the
// run's wall deadline); fencing travels in Generation + ToolCallID +
// IdempotencyKey.
type Envelope struct {
	Contract       string          `json:"contract"`
	Tenant         string          `json:"tenant"`
	Project        string          `json:"project"`
	ConversationID string          `json:"conversation_id"`
	RunID          string          `json:"run_id"`
	Generation     int             `json:"generation"`
	ToolCallID     string          `json:"tool_call_id"`
	IdempotencyKey string          `json:"idempotency_key"`
	ExpiresAt      time.Time       `json:"expires_at"`
	Budget         Budgets         `json:"budget_remaining"`
	Digests        Digests         `json:"digests"`
	Tool           Tool            `json:"tool"`
	Input          json.RawMessage `json:"input"`
}

// DecodeEnvelope strict-decodes one envelope (unknown fields rejected
// at every level, like ValidateReceipt).
func DecodeEnvelope(raw []byte) (*Envelope, error) {
	var e Envelope
	if err := decodeStrict(raw, &e); err != nil {
		return nil, err
	}
	return &e, nil
}

// ValidateAt checks envelope shape at time now against the run's wall
// deadline: required IDs, version pin, generation floor, expiry window.
// Tool input validation is separate (DecodeInput) so callers can route
// on the tool first.
func (e *Envelope) ValidateAt(now time.Time, wallDeadline time.Time) error {
	if e.Contract != ContractID {
		return fmt.Errorf("contract: want exactly %q", ContractID)
	}
	for _, f := range []struct {
		name, val string
	}{
		{"tenant", e.Tenant},
		{"project", e.Project},
		{"conversation_id", e.ConversationID},
		{"run_id", e.RunID},
		{"tool_call_id", e.ToolCallID},
		{"idempotency_key", e.IdempotencyKey},
	} {
		if f.val == "" {
			return fmt.Errorf("%s: required", f.name)
		}
	}
	if e.Generation < 0 {
		return errors.New("generation: must be >= 0")
	}
	if e.ExpiresAt.IsZero() {
		return errors.New("expires_at: required")
	}
	if !e.ExpiresAt.After(now) {
		return errors.New("expires_at: must be future-dated")
	}
	if wallDeadline.IsZero() {
		return errors.New("run wall deadline: required")
	}
	if e.ExpiresAt.After(wallDeadline) {
		return errors.New("expires_at: beyond run wall deadline")
	}
	if err := e.Digests.validate(); err != nil {
		return err
	}
	if err := e.Budget.Validate(); err != nil {
		return err
	}
	if !e.Tool.known() {
		return fmt.Errorf("tool: unknown %q", string(e.Tool))
	}
	return nil
}

func decodeStrict(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("strict decode: %w", err)
	}
	if dec.More() {
		return errors.New("strict decode: trailing data")
	}
	return nil
}
