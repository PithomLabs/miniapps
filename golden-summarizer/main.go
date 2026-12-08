// Command golden-summarizer: the v2.2 Class A golden Miniapp
// (plan2 V2P2-07, corpus gi-001). A document-intake Command
// (deterministic: validate + record the request) plus the
// provider summarization Job registration (durable execution
// arrives with the Phase 3 runtime; admission, derivation,
// and unit proofs run today).
//
// Business logic lives here, in the Miniapp. Nothing in this
// tree models Studio governance.
package main

import (
	miniapp "github.com/PithomLabs/miniapp-studio/sdk"
)

// modelSummarize is the approved provider capability (tenant
// grants bind it; the capability set is checked at plan
// submission and the call itself executes only on the
// runtime — never in tests, which cover keying and shape).
var modelSummarize miniapp.CapabilityRef

// DocInput is one summarization request.
type DocInput struct {
	// ID is the caller's stable request identity.
	ID string
	// BlobRef locates the input document blob.
	BlobRef string
}

var app = miniapp.New("golden-summarizer")

// RequestKey derives Command idempotency keys (business sameness).
func RequestKey(in DocInput) string { return "summary-request:" + in.ID }

// JobKey derives Job idempotency keys (distinct namespace).
func JobKey(in DocInput) string { return "summary-job:" + in.ID }

// ValidateInput gates empty request identity or blob refs.
func ValidateInput(in DocInput) error {
	if in.ID == "" || in.BlobRef == "" {
		return errInvalidInput
	}
	return nil
}

var _ = miniapp.Command[DocInput, string](app, "summary.request",
	miniapp.Spec[DocInput]{
		Permission: "summary.request",
		LogicalKey: RequestKey,
	},
	func(ctx miniapp.Writer, in DocInput) (string, error) {
		if err := ValidateInput(in); err != nil {
			return "", err
		}
		ref, err := miniapp.Start(ctx, miniapp.Site("start-produce"), produceJob, in)
		if err != nil {
			return "", err
		}
		_ = ref
		return in.ID, nil
	},
)

var produceJob = miniapp.Job(app, "summary.produce",
	miniapp.Spec[DocInput]{
		Permission: "summary.produce",
		LogicalKey: JobKey,
		Uses:       []miniapp.CapabilityRef{modelSummarize},
		Version:    1,
	},
	func(ctx miniapp.Task, in DocInput) error {
		_, err := miniapp.Effect(ctx, miniapp.Site("summarize"), modelSummarize, in)
		return err
	},
)

func main() {
	ops := app.Operations()
	println("golden-summarizer:", len(ops), "operations")
}
