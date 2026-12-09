package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"
)

// Stop reasons (closed set the turn loop switches on). ToolUse
// means "act on ToolCalls and call again"; Complete means final
// text; the rest are terminal stop conditions.
const (
	StopComplete        = "complete"
	StopToolUse         = "tool_use"
	StopRefused         = "refused"
	StopBudgetExhausted = "budget_exhausted"
	StopLoopGuard       = "loop_guard"
	StopExpired         = "expired"
)

// Typed provider failures (retry policy keys on these; message
// text is a hint, the sentinel is the contract).
var (
	// ErrRateLimited: provider asked for a slowdown (RetryAfter
	// honored when positive; see RateLimitError).
	ErrRateLimited = errors.New("model: rate limited")
	// ErrOutage: provider unreachable or 5xx (retryable with
	// backoff; distinct from a hung call, which is ctx timeout).
	ErrOutage = errors.New("model: provider outage")
	// ErrProviderRefused: provider declined the request
	// (non-retryable: policy/content refusal at the provider).
	ErrProviderRefused = errors.New("model: provider refused")
	// ErrConnectorLiveRefused: Fly Connector live use is OWNER
	// ACTION (G3b dashboard facts unverified). Never retry
	// autonomously; surface to the operator.
	ErrConnectorLiveRefused = errors.New("model: connector live use refused (OWNER ACTION G3b)")
)

// RateLimitError carries the provider's asked-for delay.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string { return ErrRateLimited.Error() }

// Is matches the ErrRateLimited sentinel (parameterized sentinel:
// errors.Is holds, errors.As recovers the RetryAfter).
func (e *RateLimitError) Is(target error) bool { return target == ErrRateLimited }

// Request is one completion call: prompt in, limits attached. The
// prompt is caller-owned content (never logged by providers).
type Request struct {
	// Prompt is the full model input (system + history + turn).
	Prompt string
	// ModelRef names the model/script (provenance for receipts).
	ModelRef string
	// Tools advertises the callable v1 tools (names only; schemas
	// live in v1, validation is Core's job).
	Tools []v1.Tool
	// MaxTokens caps the response length (0 = provider default).
	MaxTokens int
}

// ToolCall is one model-proposed invocation. ProviderID is the
// provider's own call tag: UNSTABLE across replay (a repeated
// model request may mint a fresh one), so Core assigns the stable
// tc_N_I identity at the checkpoint and never trusts this for
// idempotency. Input is opaque here; v1.DecodeInput + Core own it.
type ToolCall struct {
	Name       v1.Tool
	Input      json.RawMessage
	ProviderID string
}

// Response is one completion: text + proposed calls + claimed
// usage + stop reason. Usage is the provider's CLAIMED metering
// (like a bill); Core-side enforcement stays authoritative and is
// never simulated from these numbers.
type Response struct {
	Text       string
	ToolCalls  []ToolCall
	Usage      v1.Usage
	StopReason string
}

// Provider completes one model request. Implementations MUST honor
// ctx cancellation/deadline (return ctx.Err()), MUST NOT log or
// persist req.Prompt bytes, and MUST surface failures via the
// typed sentinels above (wrapping allowed; errors.Is must hold).
type Provider interface {
	Complete(ctx context.Context, req Request) (Response, error)
}
