package v1

import (
	"errors"
	"fmt"
	"time"
)

// Outcome statuses (A-11). Blind retry on unknown is a contract
// violation: reconcile via ReconcileRef instead.
type OutcomeStatus string

const (
	OutcomeOK              OutcomeStatus = "ok"
	OutcomeRefused         OutcomeStatus = "refused"
	OutcomeUnknown         OutcomeStatus = "unknown"
	OutcomeExpired         OutcomeStatus = "expired"
	OutcomeBudgetExhausted OutcomeStatus = "budget_exhausted"
	OutcomeStaleGeneration OutcomeStatus = "stale_generation"
)

// Outcome is one tool-call result. Refused carries a machine-readable
// Code; Unknown ALWAYS carries a ReconcileRef (constructor-enforced).
type Outcome struct {
	Status       OutcomeStatus `json:"status"`
	Code         string        `json:"code,omitempty"`
	ReconcileRef string        `json:"reconcile_ref,omitempty"`
	ReceiptID    string        `json:"receipt_id,omitempty"`
}

// Refusal codes (machine-readable; the set grows only by versioned
// contract change).
const (
	CodePolicy          = "policy"
	CodeStaleDigest     = "stale_digest"
	CodeLoopGuard       = "loop_guard"
	CodeUnauthorized    = "unauthorized"
	CodeInvalidInput    = "invalid_input"
	CodeRateLimited     = "rate_limited"
	CodeTextPolicy      = "text_policy"
	CodeChannelScope    = "channel_scope"
	CodeConsentRequired = "consent_required"
)

// Ok builds a success outcome.
func Ok(receiptID string) Outcome {
	return Outcome{Status: OutcomeOK, ReceiptID: receiptID}
}

// Refused builds a refusal outcome (code required).
func Refused(code, receiptID string) Outcome {
	return Outcome{Status: OutcomeRefused, Code: code, ReceiptID: receiptID}
}

// Unknown builds an ambiguous outcome. An empty ref produces an
// INVALID outcome (Validate refuses it): unknown without a reconcile
// reference must be unrepresentable on the wire.
func Unknown(reconcileRef, receiptID string) Outcome {
	return Outcome{Status: OutcomeUnknown, ReconcileRef: reconcileRef, ReceiptID: receiptID}
}

// Expired builds an expiry outcome.
func Expired(receiptID string) Outcome {
	return Outcome{Status: OutcomeExpired, ReceiptID: receiptID}
}

// BudgetExhausted builds an exhaustion outcome.
func BudgetExhausted(receiptID string) Outcome {
	return Outcome{Status: OutcomeBudgetExhausted, ReceiptID: receiptID}
}

// StaleGeneration builds a fencing outcome.
func StaleGeneration(receiptID string) Outcome {
	return Outcome{Status: OutcomeStaleGeneration, ReceiptID: receiptID}
}

// DecodeOutcome strict-decodes one outcome.
func DecodeOutcome(raw []byte) (*Outcome, error) {
	var o Outcome
	if err := decodeStrict(raw, &o); err != nil {
		return nil, err
	}
	return &o, o.Validate()
}

// Validate enforces the outcome invariants.
func (o Outcome) Validate() error {
	switch o.Status {
	case OutcomeOK, OutcomeExpired, OutcomeBudgetExhausted, OutcomeStaleGeneration:
		return nil
	case OutcomeRefused:
		if o.Code == "" {
			return errors.New("outcome.code: required for refused")
		}
		return nil
	case OutcomeUnknown:
		if o.ReconcileRef == "" {
			return errors.New("outcome.reconcile_ref: required for unknown (blind retry is a contract violation)")
		}
		return nil
	default:
		return fmt.Errorf("outcome.status: unknown %q", string(o.Status))
	}
}

// Budgets carries the in-contract remaining budget (A-11): advisory to
// the agent (it must stop gracefully near limits), authoritative
// enforcement stays Core-side (A-13 ledger). All counts >= 0; the wall
// deadline is required (unbounded runs do not exist).
type Budgets struct {
	Turns         int       `json:"turns"`
	ModelCalls    int       `json:"model_calls"`
	ToolCalls     int       `json:"tool_calls"`
	RepeatSigCap  int       `json:"repeat_signature_cap"`
	WallDeadline  time.Time `json:"wall_deadline"`
	TokenCap      int64     `json:"token_cap"`
	CostCapMinor  int64     `json:"cost_cap_minor"`
	RetryCount    int       `json:"retry_count"`
	ResponseBytes int64     `json:"response_bytes"`
}

// Validate enforces non-negativity + the required wall deadline.
func (b Budgets) Validate() error {
	for _, f := range []struct {
		name string
		val  int64
	}{
		{"turns", int64(b.Turns)},
		{"model_calls", int64(b.ModelCalls)},
		{"tool_calls", int64(b.ToolCalls)},
		{"repeat_signature_cap", int64(b.RepeatSigCap)},
		{"token_cap", b.TokenCap},
		{"cost_cap_minor", b.CostCapMinor},
		{"retry_count", int64(b.RetryCount)},
		{"response_bytes", b.ResponseBytes},
	} {
		if f.val < 0 {
			return fmt.Errorf("budget.%s: must be >= 0", f.name)
		}
	}
	if b.WallDeadline.IsZero() {
		return errors.New("budget.wall_deadline: required")
	}
	return nil
}

// Usage reports actual consumption (turn end; Core persists, feeds
// budgets + metrics — never model-generated, A-11).
type Usage struct {
	TokensIn   int64 `json:"tokens_in"`
	TokensOut  int64 `json:"tokens_out"`
	ModelCalls int   `json:"model_calls"`
	ToolCalls  int   `json:"tool_calls"`
}

func (u Usage) validate() error {
	if u.TokensIn < 0 || u.TokensOut < 0 || u.ModelCalls < 0 || u.ToolCalls < 0 {
		return errors.New("usage: counts must be >= 0")
	}
	return nil
}

// RunReport closes a turn (A-11).
type RunReport struct {
	Contract     string   `json:"contract"`
	RunID        string   `json:"run_id"`
	Usage        Usage    `json:"usage"`
	Outcome      string   `json:"outcome"`
	ProposalRefs []string `json:"proposal_refs"`
	StopReason   string   `json:"stop_reason"`
}

// DecodeRunReport strict-decodes one run report.
func DecodeRunReport(raw []byte) (*RunReport, error) {
	var r RunReport
	if err := decodeStrict(raw, &r); err != nil {
		return nil, err
	}
	return &r, r.Validate()
}

// Validate enforces the report invariants (outcome/stop_reason
// vocabularies stay open — owned by later phases).
func (r *RunReport) Validate() error {
	if r.Contract != ContractID {
		return fmt.Errorf("contract: want exactly %q", ContractID)
	}
	if r.RunID == "" {
		return errors.New("run_id: required")
	}
	return r.Usage.validate()
}
