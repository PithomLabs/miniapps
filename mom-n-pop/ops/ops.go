// Package ops: Mom n Pop estimator, Class A slice (AP1-A-03 refactor
// of the V2P3-01A demo). Importable so the host module wires the
// SAME handlers through the real executor (no logic copy). All
// registration literals, key funcs, and handlers stay in THIS file
// (admission rule v3/logicalkey: same-file derivation).
package ops

import (
	"errors"
	"strings"

	miniapp "github.com/PithomLabs/miniapp-studio/sdk"
)

// CreateEstimate is one draft-estimate request.
type CreateEstimate struct {
	// EstimateID is the caller's stable draft identity.
	EstimateID string
	// Customer names the household.
	Customer string
	// AmountCents is the quoted total in minor units.
	AmountCents int64
}

// Estimate is a drafted estimate.
type Estimate struct {
	ID          string
	Customer    string
	AmountCents int64
	Status      string
}

// GetEstimate fetches one draft by ID.
type GetEstimate struct {
	EstimateID string
}

// Lead is a prospective customer.
type Lead struct {
	ID   string
	Name string
	Need string
}

// SearchLeads filters leads by free text.
type SearchLeads struct {
	Query string
}

var (
	errInvalidEstimate  = errors.New("mom-n-pop: estimate needs an id and a customer")
	errInvalidAmount    = errors.New("mom-n-pop: amount must be positive")
	errEstimateNotFound = errors.New("mom-n-pop: estimate not found")
)

// ValidateCreate gates empty identity, empty customer, and
// non-positive amounts.
func ValidateCreate(in CreateEstimate) error {
	if in.EstimateID == "" || in.Customer == "" {
		return errInvalidEstimate
	}
	if in.AmountCents <= 0 {
		return errInvalidAmount
	}
	return nil
}

// NewDraft builds the draft record (pure: no I/O).
func NewDraft(in CreateEstimate) Estimate {
	return Estimate{ID: in.EstimateID, Customer: in.Customer, AmountCents: in.AmountCents, Status: "draft"}
}

// FindEstimate reads one draft from the store.
func FindEstimate(store map[string]Estimate, id string) (Estimate, error) {
	e, ok := store[id]
	if !ok {
		return Estimate{}, errEstimateNotFound
	}
	return e, nil
}

// MatchLeads returns leads whose name or need contains q
// (case-insensitive); empty q matches all. Deterministic:
// store order is preserved, never map order.
func MatchLeads(leads []Lead, q string) []Lead {
	var out []Lead
	for _, l := range leads {
		if q == "" || strings.Contains(strings.ToLower(l.Name+" "+l.Need), strings.ToLower(q)) {
			out = append(out, l)
		}
	}
	return out
}

// demoStore seeds the query path. Production wires the
// Miniapp-owned Neon database here; the demo keeps the
// read path honest (a real lookup that can miss) without
// pretending to be the production store.
var demoStore = map[string]Estimate{
	"e-001": {ID: "e-001", Customer: "Rivera household", AmountCents: 45000, Status: "draft"},
	"e-002": {ID: "e-002", Customer: "Okafor household", AmountCents: 128000, Status: "draft"},
}

// demoLeads seeds lead search in stable order.
var demoLeads = []Lead{
	{ID: "l-1", Name: "Rivera household", Need: "roof patch"},
	{ID: "l-2", Name: "Okafor household", Need: "full rewire"},
	{ID: "l-3", Name: "Tan household", Need: "fence repair"},
}

// App is the registered Miniapp (built once at init).
var App = miniapp.New("mom-n-pop")

// EstimateKey derives Command idempotency keys. Same-file by
// admission rule v3/logicalkey: admission must see the key
// derivation statically (a func literal or same-file func).
func EstimateKey(in CreateEstimate) string { return "estimate:" + in.EstimateID }

// GetKey derives Query dedup keys (same namespace: same business object).
func GetKey(q GetEstimate) string { return "estimate:" + q.EstimateID }

// CreateSpec is the estimate.create declaration (shared by the
// registration below and host wiring — one literal, two users).
var CreateSpec = miniapp.Spec[CreateEstimate]{
	Permission: "estimate.create",
	LogicalKey: EstimateKey,
}

// GetSpec is the estimate.get declaration.
var GetSpec = miniapp.Spec[GetEstimate]{
	Permission: "estimate.read",
	LogicalKey: GetKey,
}

// SearchSpec is the lead.search declaration (unkeyed read-only).
var SearchSpec = miniapp.Spec[SearchLeads]{
	Permission: "lead.search",
}

// EstimateCreateHandler drafts an estimate (named so host wiring
// invokes the SAME function the registration declares).
func EstimateCreateHandler(ctx miniapp.Writer, in CreateEstimate) (Estimate, error) {
	if err := ValidateCreate(in); err != nil {
		return Estimate{}, err
	}
	return NewDraft(in), nil
}

// EstimateGetHandler fetches one draft from the demo store.
func EstimateGetHandler(ctx miniapp.Reader, q GetEstimate) (Estimate, error) {
	return FindEstimate(demoStore, q.EstimateID)
}

// LeadSearchHandler searches demo leads.
func LeadSearchHandler(ctx miniapp.Reader, q SearchLeads) ([]Lead, error) {
	return MatchLeads(demoLeads, q.Query), nil
}

// Refs for host wiring (typed operation references).
var (
	CreateRef = miniapp.Command[CreateEstimate, Estimate](App, "estimate.create", CreateSpec, EstimateCreateHandler)
	GetRef    = miniapp.Query[GetEstimate, Estimate](App, "estimate.get", GetSpec, EstimateGetHandler)
	SearchRef = miniapp.Query[SearchLeads, []Lead](App, "lead.search", SearchSpec, miniapp.Unkeyed(), LeadSearchHandler)
)

// FollowupInput asks for a follow-up nudge on one draft.
type FollowupInput struct {
	EstimateID string
}

// mailerCap is the declared provider capability (bound by the
// host to the configured mailer endpoint).
var mailerCap = miniapp.CapabilityRef{ID: "mom.mailer"}

// FollowupKey derives Job idempotency keys (same-file rule).
func FollowupKey(in FollowupInput) string { return "followup:" + in.EstimateID }

// FollowupSpec is the estimate.followup declaration (Class B:
// LogicalKey + Uses + Version all required and engine-enforced).
var FollowupSpec = miniapp.Spec[FollowupInput]{
	Permission: "estimate.followup",
	LogicalKey: FollowupKey,
	Uses:       []miniapp.CapabilityRef{mailerCap},
	Version:    1,
}

// errEmptyFollowup is a deterministic sender/operator bug.
var errEmptyFollowup = errors.New("mom-n-pop: followup needs an estimate id")

// EstimateFollowupHandler sends one follow-up nudge (named so
// host wiring invokes the SAME function the registration
// declares). Deterministic failures wrap BusinessError (terminal,
// no retry); unwrapped errors redeliver transiently.
func EstimateFollowupHandler(ctx miniapp.Task, in FollowupInput) error {
	if in.EstimateID == "" {
		return &miniapp.BusinessError{Err: errEmptyFollowup}
	}
	_, err := miniapp.Effect(ctx, "send", mailerCap, in)
	return err
}

// FollowupRef is the Job reference for host wiring.
var FollowupRef = miniapp.Job[FollowupInput](App, "estimate.followup", FollowupSpec, EstimateFollowupHandler)
