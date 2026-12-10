package demo

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/sdk"
)

// Notify wire contract (notify-stub implements it; the adapter
// below consumes it — userland on both sides, engine in between):
//
//	POST /send {"request_id","effect"} → 200 {"sent":true}
//	  (records once per effect id — the stub HONORS EffectID per
//	  the declaration below; duplicates converge, never duplicate).
//	GET /status?effect=X → 200 {"sent":true|false} (reconcile read).
//	GET /received → 200 [{"request_id","effect"}...] (drill/demo
//	  introspection ONLY — not part of the provider contract).
const (
	notifySendPath   = "send"
	notifyStatusPath = "status"
)

// notifySent is the stub's send response shape.
type notifySent struct {
	Sent bool `json:"sent"`
}

// notifyCap adapts the configured notify endpoint (demo userland
// adapter — the ONLY provider-touching code in the POC, and it
// touches a stub over loopback HTTP, nothing real).
type notifyCap struct{}

func (notifyCap) Ref() sdk.CapabilityRef { return NotifyCap }

func (notifyCap) Call(ctx any, conn sdk.Connection, req AckRequest, id sdk.EffectID) (notifySent, error) {
	body, _ := json.Marshal(map[string]string{"request_id": req.RequestID, "effect": string(id)})
	resp, err := conn.Do(ctx, sdk.ProviderRequest{Method: "POST", Path: notifySendPath, Body: body})
	if err != nil {
		return notifySent{}, err
	}
	if resp.StatusCode >= 300 {
		return notifySent{}, &fx.RetryableError{Err: errors.New("demo: notifier busy")}
	}
	return notifySent{Sent: true}, nil
}

func (notifyCap) Reconcile(ctx any, conn sdk.Connection, req AckRequest, id sdk.EffectID) (notifySent, sdk.Outcome, error) {
	resp, err := conn.Do(ctx, sdk.ProviderRequest{Method: "GET", Path: notifyStatusPath, Query: map[string]string{"effect": string(id)}})
	if err != nil {
		return notifySent{}, sdk.OutcomeUnknown, err
	}
	if strings.Contains(string(resp.Body), `"sent":true`) {
		return notifySent{Sent: true}, sdk.OutcomeApplied, nil
	}
	return notifySent{}, sdk.OutcomeUnknown, nil
}

func (notifyCap) Classify(err error) sdk.Outcome {
	var re *fx.RetryableError
	if errors.As(err, &re) {
		return sdk.OutcomeNotApplied
	}
	return sdk.OutcomeUnknown
}

var _ sdk.Capability[AckRequest, notifySent] = notifyCap{}

// notifyDecl declares the capability (mutating effect; the stub
// honors EffectID with never-expiring retention — the drill pins
// all three properties behaviorally).
var notifyDecl = sdk.CapabilityDeclaration{
	Name: "demo.notify", Kind: sdk.CapabilityMutatingEffect,
	Idempotency: sdk.ProviderIdempotency{Mode: sdk.ProviderHonorsEffectID,
		Scope: "notify", Retention: sdk.IdempotencyRetention{Kind: sdk.RetentionNeverExpires}},
}
