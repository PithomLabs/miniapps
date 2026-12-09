// Package usecase is the Golden Path convergence point: every
// adapter (UI, CLI, webhook, River worker, durable wake) performs
// domain work by calling these canonical operations — never by
// reaching past them into slices or stores.
//
// Tenant and actor always derive from the ambient identity
// (identity.FromContext): there is no tenant parameter to get
// wrong, and anonymous callers fail closed.
package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/followup"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/persist"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

// EstimateStore persists priced estimates. *persist.Store is the
// production implementation; MemoryEstimates serves hermetic tests.
type EstimateStore interface {
	Submit(ctx context.Context, sub persist.Submission, card pricing.RateCard, actor string, now time.Time) (persist.Outcome, error)
	GetByKey(ctx context.Context, tenant, key string) (persist.Outcome, error)
	List(ctx context.Context, tenant string, limit int) ([]persist.ListRow, error)
}

// InboxStore files approval pointers. *persist.Store is the
// production implementation; MemoryInbox serves hermetic tests.
type InboxStore interface {
	RecordApproval(ctx context.Context, tenant, estimateKey, approvalID string) error
	ListApprovals(ctx context.Context, tenant string, limit int) ([]persist.InboxEntry, error)
}

var (
	_ EstimateStore = (*persist.Store)(nil)
	_ InboxStore    = (*persist.Store)(nil)
)

// Deps wires the canonical operations. All stores/sender required;
// Now defaults to time.Now().UTC when nil.
type Deps struct {
	Leads     lead.Store
	Estimates EstimateStore
	Inbox     InboxStore
	Runs      *minirun.Stores
	Sink      contacts.Sink
	Evidence  evidence.Store
	Flow      *approval.Flow
	Sender    followup.Sender
	Card      pricing.RateCard
	Now       func() time.Time
}

// Ops is the canonical operation set (one value per request scope;
// Deps are shared and must be concurrency-safe).
type Ops struct{ d Deps }

// New validates deps and returns the operation set.
func New(d Deps) (*Ops, error) {
	if d.Leads == nil || d.Estimates == nil || d.Inbox == nil {
		return nil, errors.New("usecase: Leads, Estimates, and Inbox required")
	}
	if d.Runs == nil || d.Sink == nil || d.Evidence == nil {
		return nil, errors.New("usecase: Runs, Sink, and Evidence required")
	}
	if d.Flow == nil || d.Sender == nil {
		return nil, errors.New("usecase: Flow and Sender required")
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Ops{d: d}, nil
}

// who resolves tenant + principal from the ambient identity.
func who(ctx context.Context) (tenant, actor string, err error) {
	id, ok := identity.FromContext(ctx)
	if !ok {
		return "", "", errors.New("usecase: identity required")
	}
	if id.Tenant == "" || id.Principal == "" {
		return "", "", errors.New("usecase: tenant and principal required")
	}
	return id.Tenant, id.Principal, nil
}

// CreateLead validates and stores one lead (slice A write path).
func (o *Ops) CreateLead(ctx context.Context, l lead.Lead) (lead.Lead, error) {
	return o.d.Leads.Create(ctx, l)
}

// ListLeads returns the tenant's leads (Leads screen).
func (o *Ops) ListLeads(ctx context.Context, limit int) ([]lead.Lead, error) {
	return o.d.Leads.List(ctx, limit)
}

// LeadDetail reads one lead with audit evidence (Lead detail screen).
func (o *Ops) LeadDetail(ctx context.Context, id string) (lead.Lead, error) {
	return lead.GetLead(ctx, o.d.Leads, o.d.Evidence, id)
}

// SubmitEstimate prices and persists one estimate (slice A/pricing).
// Duplicate keys replay the original outcome (persist semantics).
func (o *Ops) SubmitEstimate(ctx context.Context, key string, req pricing.PriceRequest, raw json.RawMessage) (persist.Outcome, error) {
	tenant, actor, err := who(ctx)
	if err != nil {
		return persist.Outcome{}, err
	}
	return o.d.Estimates.Submit(ctx, persist.Submission{
		Tenant: tenant, IdempotencyKey: key, Request: req, Raw: raw,
	}, o.d.Card, actor, o.d.Now())
}

// ListEstimates returns the tenant's estimates, newest first.
func (o *Ops) ListEstimates(ctx context.Context, limit int) ([]persist.ListRow, error) {
	tenant, _, err := who(ctx)
	if err != nil {
		return nil, err
	}
	return o.d.Estimates.List(ctx, tenant, limit)
}

// EstimateDetail reads one estimate by idempotency key.
func (o *Ops) EstimateDetail(ctx context.Context, key string) (persist.Outcome, error) {
	tenant, _, err := who(ctx)
	if err != nil {
		return persist.Outcome{}, err
	}
	return o.d.Estimates.GetByKey(ctx, tenant, key)
}

// RequestApproval starts the durable approval workflow (slice D)
// and files the inbox pointer. A crash between the two orphans the
// approval request (unlisted, still decided via its ID) — the
// pointer write has no transaction peer across the two stores.
func (o *Ops) RequestApproval(ctx context.Context, est approval.Estimate) (workflowID, approvalID string, err error) {
	tenant, actor, err := who(ctx)
	if err != nil {
		return "", "", err
	}
	wfID, apprID, err := o.d.Flow.Start(ctx, tenant, actor, est)
	if err != nil {
		return "", "", err
	}
	if err := o.d.Inbox.RecordApproval(ctx, tenant, est.Key, apprID); err != nil {
		return "", "", err
	}
	return wfID, apprID, nil
}

// DecideEstimate records the human decision on a parked workflow.
func (o *Ops) DecideEstimate(ctx context.Context, approvalID string, approved bool, note string) error {
	tenant, actor, err := who(ctx)
	if err != nil {
		return err
	}
	return o.d.Flow.Decide(ctx, tenant, approvalID, actor, approved, note)
}

// InboxItem is one Approvals-inbox row: the filed pointer plus the
// verdict read live from the approvals store.
type InboxItem struct {
	EstimateKey string
	ApprovalID  string
	State       string
	DecidedBy   string
	CreatedAt   time.Time
}

// ListInbox returns the tenant's approval pointers with live
// verdicts. Pointers whose request is gone report "missing" —
// never silently dropped.
func (o *Ops) ListInbox(ctx context.Context, limit int) ([]InboxItem, error) {
	tenant, _, err := who(ctx)
	if err != nil {
		return nil, err
	}
	ptrs, err := o.d.Inbox.ListApprovals(ctx, tenant, limit)
	if err != nil {
		return nil, err
	}
	out := make([]InboxItem, 0, len(ptrs))
	for _, p := range ptrs {
		it := InboxItem{EstimateKey: p.EstimateKey, ApprovalID: p.ApprovalID,
			State: "missing", CreatedAt: p.CreatedAt}
		if req, err := o.d.Flow.Approvals().Get(ctx, p.ApprovalID); err == nil {
			it.State = string(req.State)
			it.DecidedBy = req.DecidedBy
		}
		out = append(out, it)
	}
	return out, nil
}

// ImportContacts runs one bounded import batch (slice C).
func (o *Ops) ImportContacts(ctx context.Context, batchID string, list []contacts.Contact, pol minirun.BatchPolicy) (minirun.BatchReport, error) {
	_, actor, err := who(ctx)
	if err != nil {
		return minirun.BatchReport{}, err
	}
	return contacts.Import(ctx, o.d.Runs, o.d.Sink, o.d.Evidence, actor, batchID, list, pol)
}

// ListContacts returns the tenant's imported contacts (Imports screen).
func (o *Ops) ListContacts(ctx context.Context, limit int) ([]contacts.Contact, error) {
	tenant, _, err := who(ctx)
	if err != nil {
		return nil, err
	}
	return o.d.Sink.List(ctx, tenant, limit)
}

// SendFollowup delivers one follow-up as one logical effect
// (slice B): exactly-once journal outcome per op, provider-side
// safety via the stable idempotency key. Ambiguous provider
// outcomes journal UNKNOWN for ReconcileFollowup.
// Tenant always derives from identity (args.Tenant is overwritten).
func (o *Ops) SendFollowup(ctx context.Context, args followup.Args) error {
	tenant, actor, err := who(ctx)
	if err != nil {
		return err
	}
	args.Tenant = tenant
	return followup.Send(ctx, o.d.Runs, o.d.Sender, args, actor)
}

// ReconcileFollowup resolves an UNKNOWN follow-up via the provider
// (see followup.ReconcileSend for outcome states).
func (o *Ops) ReconcileFollowup(ctx context.Context, args followup.Args) (string, error) {
	tenant, actor, err := who(ctx)
	if err != nil {
		return "", err
	}
	args.Tenant = tenant
	return followup.ReconcileSend(ctx, o.d.Runs, o.d.Sender, args, actor)
}

// Receipt is one Receipts-screen row.
type Receipt struct {
	Key      string
	Layer    string
	Decision string
	Reason   string
	At       time.Time
}

// ListReceipts returns evidence records (empty key = all keys),
// oldest first, capped at limit.
func (o *Ops) ListReceipts(ctx context.Context, key string, limit int) ([]Receipt, error) {
	tenant, _, err := who(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, errors.New("usecase: positive limit required")
	}
	recs, err := o.d.Evidence.Query(ctx, evidence.Filter{Tenant: tenant, Key: key})
	if err != nil {
		return nil, err
	}
	out := make([]Receipt, 0, min(len(recs), limit))
	for _, r := range recs {
		if len(out) >= limit {
			break
		}
		out = append(out, Receipt{Key: r.Key, Layer: string(r.Layer),
			Decision: r.Decision, Reason: r.Reason, At: r.At})
	}
	return out, nil
}
