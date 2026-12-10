package demo

import (
	"fmt"
	"strings"

	"github.com/PithomLabs/miniapp-studio/sdk"
)

// ApprovalInput starts one approval flow for a request. Tenant
// rides the durable input (the starter resolves it from ambient
// ctx; flow bodies cannot call tenant helpers — straight-line
// subset — so the recorded input is the tenant channel).
type ApprovalInput struct {
	RequestID string `json:"request_id"`
	Tenant    string `json:"tenant"`
}

// ApprovalOutput is the flow result (applied outcome).
type ApprovalOutput struct {
	RequestID string `json:"request_id"`
	Status    string `json:"status"`
}

// ApprovalStartInput starts one approval run.
type ApprovalStartInput struct {
	RequestID string `json:"request_id"`
}

// ApprovalStarted names the started flow run (exec ref + key).
type ApprovalStarted struct {
	Key     string `json:"key"`
	ExecRef string `json:"exec_ref"`
}

// ApprovalDecideInput delivers one decision (exec ref from start).
type ApprovalDecideInput struct {
	ExecRef  string `json:"exec_ref"`
	Decision string `json:"decision"`
}

// ApprovalDecided confirms delivery (the resume applies async).
type ApprovalDecided struct {
	Applied bool `json:"applied"`
}

var _ = sdk.NewSignal[string]("approval", sdk.Once(), sdk.NoExpiry(), sdk.RequirePermission("request.approval-decide"))

// ApprovalSignal is the declared durable signal (one-shot: the
// first decision wins; duplicates converge — never re-fire). The
// literal ID is deliberate: translator pins resolve only package
// vars with literal IDs (test precedent: flowApproveSig). The
// value is the outcome status string itself (decided + validated
// in the decide Command — see the handler comment).
var ApprovalSignal = sdk.Signal[string]{Name: "approval"}

// ApprovalKey derives flow run keys (one approval per request —
// restarts converge to the original run).
func ApprovalKey(in ApprovalInput) string { return "approval:" + in.RequestID }

// ApprovalStartKey derives starter Command keys.
func ApprovalStartKey(in ApprovalStartInput) string { return "approval-start:" + in.RequestID }

// ApprovalDecideKey derives decide Command keys (same exec ref +
// decision redelivered converges at the signal, not here — the
// key still namespaces the Command's own idempotency).
func ApprovalDecideKey(in ApprovalDecideInput) string {
	return "approval-decide:" + in.ExecRef + ":" + in.Decision
}

// ApprovalSpec is the request.approval declaration (Class D).
var ApprovalSpec = sdk.Spec[ApprovalInput]{
	Permission: "request.approve",
	LogicalKey: ApprovalKey,
	Version:    1,
}

// ApprovalStartSpec is the request.approval-start declaration.
var ApprovalStartSpec = sdk.Spec[ApprovalStartInput]{
	Permission: "request.approval-start",
	LogicalKey: ApprovalStartKey,
}

// ApprovalDecideSpec is the request.approval-decide declaration.
var ApprovalDecideSpec = sdk.Spec[ApprovalDecideInput]{
	Permission: "request.approval-decide",
	LogicalKey: ApprovalDecideKey,
}

// ApprovalFlowHandler waits for the human decision, then persists
// the resulting request status in a tracked Tx. This is the
// deterministic service-request flow — NOT the AI Agent loop (the
// Agent keeps P5's protocol; see the WP6 card + A3 decision).
func ApprovalFlowHandler(run sdk.Run, in ApprovalInput) (ApprovalOutput, error) {
	// Straight-line by translator law (no value branches — a
	// future Branch verb would carry them; WaitAs/generics and
	// encoding/json are outside the admitted subset — the json
	// allowlist entries are unreachable by qualifier, an upstream
	// quirk worked around here, not in Studio). The signal value
	// IS the outcome string ("approved"|"rejected", decided +
	// validated in the decide Command); the flow unquotes the
	// recorded JSON string via the allowlisted strings.ReplaceAll
	// (exact over our closed two-value set, pinned by tests) and
	// stores it verbatim. Tenant rides the durable input.
	raw, err := sdk.Wait(run, "wait-decision", ApprovalSignal)
	if err != nil {
		return ApprovalOutput{}, err
	}
	status := strings.ReplaceAll(string(raw.([]byte)), `"`, "")
	applied, err := sdk.TxAs(run, "apply", func(w sdk.Writer) (string, error) {
		_, err := w.DB().Exec(w.Context(),
			`UPDATE service_requests SET status = $1, updated_at = now()
			WHERE id = $2 AND tenant_id = $3`, status, in.RequestID, in.Tenant)
		if err != nil {
			return "", err
		}
		return status, nil
	})
	if err != nil {
		return ApprovalOutput{}, err
	}
	return ApprovalOutput{RequestID: in.RequestID, Status: applied}, nil
}

// ApprovalStartHandler starts one approval flow run (tx-scoped,
// mirroring the other starter Commands). Tenant resolves here
// (ambient ctx — Commands are unrestricted) and rides the durable
// flow input for the straight-line handler.
func ApprovalStartHandler(w sdk.Writer, in ApprovalStartInput) (ApprovalStarted, error) {
	if in.RequestID == "" {
		return ApprovalStarted{}, fmt.Errorf("demo: approval needs a request id")
	}
	tn, err := tenantOf(w.Context())
	if err != nil {
		return ApprovalStarted{}, err
	}
	ref, err := sdk.Start(w, "flow", ApprovalRef, ApprovalInput{RequestID: in.RequestID, Tenant: tn})
	if err != nil {
		return ApprovalStarted{}, err
	}
	return ApprovalStarted{Key: ApprovalKey(ApprovalInput{RequestID: in.RequestID}), ExecRef: ref}, nil
}

// ApprovalDecideHandler delivers one decision to a waiting flow.
// Only approve/reject validate (anything else fails closed before
// touching the flow — stale/forged values never deliver). The
// decision maps to the outcome status here (Commands branch
// freely; the straight-line flow stores verbatim).
func ApprovalDecideHandler(w sdk.Writer, in ApprovalDecideInput) (ApprovalDecided, error) {
	if in.ExecRef == "" {
		return ApprovalDecided{}, fmt.Errorf("demo: decide needs an exec ref")
	}
	outcome, ok := map[string]string{"approve": "approved", "reject": "rejected"}[in.Decision]
	if !ok {
		return ApprovalDecided{}, fmt.Errorf("demo: decision must be approve or reject")
	}
	if err := sdk.Deliver(w, in.ExecRef, "decide", ApprovalSignal, outcome); err != nil {
		return ApprovalDecided{}, err
	}
	return ApprovalDecided{Applied: true}, nil
}

// Refs for host wiring (typed operation references).
var (
	ApprovalRef       = sdk.Flow[ApprovalInput, ApprovalOutput](App, "request.approval", ApprovalSpec, sdk.WithSignals("approval"), ApprovalFlowHandler)
	ApprovalStartRef  = sdk.Command[ApprovalStartInput, ApprovalStarted](App, "request.approval-start", ApprovalStartSpec, ApprovalStartHandler)
	ApprovalDecideRef = sdk.Command[ApprovalDecideInput, ApprovalDecided](App, "request.approval-decide", ApprovalDecideSpec, ApprovalDecideHandler)
)
