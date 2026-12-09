package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/journal"
	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/PithomLabs/miniapp-studio/t1/evidence"
	"github.com/PithomLabs/miniapp-studio/t1/policy"
	"github.com/PithomLabs/miniapp-studio/t1/providerkit"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

// Kind and Version identify the durable workflow program.
const (
	Kind    = "estimate-approval"
	Version = "v1"
	// channelPrefix namespaces the wait channel; each workflow waits on
	// exactly one deterministic channel (prefix + workflow ID).
	channelPrefix = "approve/"
	// reconcilePrefix namespaces the UNKNOWN-reconcile wait: the
	// issue step parks here when the provider outcome is ambiguous
	// (ReconcileIssuance resolves, then signals this channel).
	reconcilePrefix = "reconcile/"
)

// Sender is the reconcilable provider contract (one contract for
// every effect adapter — see providerkit.Sender). Every issuance
// carries the stable idempotency key (one per workflow). Tests
// use fakes; production senders wrap providerkit clients.
type Sender = providerkit.Sender

// Delivery outcomes alias the providerkit contract (one contract
// for every effect adapter).
type DeliveryState = providerkit.DeliveryState

const (
	DeliveryConfirmed = providerkit.DeliveryConfirmed
	DeliveryFailed    = providerkit.DeliveryFailed
	DeliveryUnknown   = providerkit.DeliveryUnknown
)

// Estimate is one approval-tracked estimate: app-layer identity,
// contact, and summary plus the pricing-layer request.
type Estimate struct {
	Key     string
	To      string // issuance recipient ("Name <phone>")
	Summary string
	Request pricing.PriceRequest
}

// Validate checks the app-layer fields and the pricing request.
func (e Estimate) Validate() error {
	if strings.TrimSpace(e.Key) == "" {
		return errors.New("approval: estimate key required")
	}
	if strings.TrimSpace(e.To) == "" {
		return errors.New("approval: recipient required")
	}
	if strings.TrimSpace(e.Summary) == "" {
		return errors.New("approval: summary required")
	}
	return pricing.Validate(e.Request)
}

// Config wires a Flow. Store/Approvals/Runs/Sender/Evidence required
// (fail fast at construction). Clock overrides wall-clock reads (nil
// means system time); hermetic tests inject a fake clock AND build
// Runs.Idempotency on the same clock, then advance past ClaimTTL
// between turns — a parked turn's lease stays live until expiry, and
// the wake turn adopts it. ClaimTTL zero takes one minute.
//
// Committer decides decision+signal atomicity: nil takes the
// sequential memory committer (tests/dev); production passes a
// pgCommitter over the Miniapp pool (one transaction).
//
// Policy authorizes deciders: nil takes DefaultPolicy
// (separation of duties). Deployments pass their own composed
// policy for role-based overrides.
type Config struct {
	Store     durable.Store
	Approvals approvals.Store
	Runs      *minirun.Stores
	Sender    Sender
	Evidence  evidence.Store
	Card      pricing.RateCard
	Clock     func() time.Time
	ClaimTTL  time.Duration
	Committer Committer
	Pol       *policy.Policy[DecisionFacts]
}

// Committer atomically records a decision and its wake signal.
// PG implementations commit both in one transaction; memory and
// test doubles sequence them (and may inject faults).
type Committer interface {
	// Commit records the decision verdict and inserts the wake
	// signal. Terminal/conflict errors propagate for the caller
	// to classify (same-verdict repeats heal via EnsureSignal).
	Commit(ctx context.Context, tenant, approvalID, by string, approved bool, note string, wfID, channel string, payload []byte) error
	// EnsureSignal inserts the wake signal for an already-committed
	// decision (duplicate rows are inert: wait consumption is
	// pointer-scoped and issuance is K5-idempotent).
	EnsureSignal(ctx context.Context, tenant, wfID, channel string, payload []byte) error
}

// Flow drives estimate-approval workflows: price, propose, park for
// human approval, then issue (approved) or record a denial (rejected).
type Flow struct {
	rt    *durable.Runtime
	store durable.Store
	appr  approvals.Store
	runs  *minirun.Stores
	send  Sender
	ev    evidence.Store
	card  pricing.RateCard
	com   Committer
	pol   *policy.Policy[DecisionFacts]
}

// NewFlow validates its config and registers the workflow definition.
func NewFlow(c Config) (*Flow, error) {
	if c.Store == nil {
		return nil, errors.New("approval: Store required")
	}
	if c.Approvals == nil {
		return nil, errors.New("approval: Approvals required")
	}
	if c.Runs == nil || c.Runs.Idempotency == nil || c.Runs.Audit == nil || c.Runs.Receipts == nil {
		return nil, errors.New("approval: Runs with Idempotency/Audit/Receipts required")
	}
	if c.Sender == nil {
		return nil, errors.New("approval: Sender required")
	}
	if c.Evidence == nil {
		return nil, errors.New("approval: Evidence required")
	}
	// ClaimTTL sizes one attempt; the wake hook is a no-op here
	// (production wires river; direct-drive callers Resume after the
	// parked turn's lease expires and the wake turn adopts it).
	ttl := c.ClaimTTL
	if ttl <= 0 {
		ttl = time.Minute
	}
	rt, err := durable.NewRuntime(durable.Config{
		Store:    c.Store,
		Claims:   c.Runs.Idempotency,
		Audit:    c.Runs.Audit,
		Receipts: c.Runs.Receipts,
		ClaimTTL: ttl,
		Clock:    c.Clock,
		EnqueueResume: func(context.Context, string, string) error {
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	f := &Flow{rt: rt, store: c.Store, appr: c.Approvals, runs: c.Runs,
		send: c.Sender, ev: c.Evidence, card: c.Card, com: c.Committer, pol: c.Pol}
	if f.com == nil {
		f.com = &memoryCommitter{appr: c.Approvals, rt: rt}
	}
	if f.pol == nil {
		def := DefaultPolicy()
		f.pol = &def
	}
	def, err := durable.Define(Kind, Version, 3,
		durable.Step{Name: "validate", Run: f.runValidate},
		durable.Step{Name: "price", Run: f.runPrice},
		durable.Step{Name: "propose", Run: f.runPropose},
		durable.Step{Name: "await-approval", Run: f.runAwait},
		durable.Step{Name: "issue", Run: f.runIssue},
		durable.Step{Name: "receipt", Run: f.runReceipt},
	)
	if err != nil {
		return nil, err
	}
	if err := rt.Register(def); err != nil {
		return nil, err
	}
	return f, nil
}

// Approvals exposes the request store (tests assert request lifecycle).
func (f *Flow) Approvals() approvals.Store { return f.appr }

// Runtime exposes the durable runtime (fault-injection doubles
// signal through it; production callers use Decide/Resume).
func (f *Flow) Runtime() *durable.Runtime { return f.rt }

// Evidence exposes the receipt store (tests assert verdict records).
func (f *Flow) Evidence() evidence.Store { return f.ev }

// wfInput is the workflow's durable input (stored on the row at Create).
type wfInput struct {
	Estimate   Estimate `json:"estimate"`
	ApprovalID string   `json:"approval_id"`
	Actor      string   `json:"actor"`
}

// Start validates the estimate, submits the human approval request,
// creates the workflow, and runs its first turn, which must park at
// the approval wait. Invalid input fails before anything is created.
func (f *Flow) Start(ctx context.Context, tenant, actor string, est Estimate) (string, string, error) {
	if strings.TrimSpace(tenant) == "" {
		return "", "", errors.New("approval: tenant required")
	}
	if strings.TrimSpace(actor) == "" {
		return "", "", errors.New("approval: actor required")
	}
	if err := est.Validate(); err != nil {
		return "", "", err
	}
	// Approval window follows the estimate validity window (domain
	// truth); 30 days when the card is silent. Expired approvals
	// can never decide — Decide converts them into canceled
	// workflows with recorded expired verdicts (never stuck).
	window := 30 * 24 * time.Hour
	if f.card.ValidDays > 0 {
		window = time.Duration(f.card.ValidDays) * 24 * time.Hour
	}
	submitted, err := f.appr.Submit(ctx, approvals.NewRequest{
		Tenant:      tenant,
		SubjectKind: "estimate",
		SubjectID:   est.Key,
		AskedBy:     actor,
		Reason:      est.Summary,
		TTL:         window,
	})
	if err != nil {
		return "", "", err
	}
	id := "appr-" + submitted.ID
	raw, err := json.Marshal(wfInput{Estimate: est, ApprovalID: submitted.ID, Actor: actor})
	if err != nil {
		return "", "", err
	}
	if err := f.rt.Create(ctx, tenant, Kind, id, raw); err != nil {
		return "", "", err
	}
	// One turn runs validate→price→propose→await and parks. A second
	// turn here would collide with the parked turn's live K6 lease
	// (BusyError by design); the wake turn Resumes after expiry.
	if err := f.rt.Resume(ctx, tenant, id); err != nil {
		return "", "", err
	}
	w, err := f.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return "", "", err
	}
	if w.Status != durable.StatusWaiting {
		return "", "", fmt.Errorf("approval: first turn parked at %q, want waiting", w.Status)
	}
	return id, submitted.ID, nil
}

// Decide records the human decision and signals the parked workflow.
// It does NOT resume: the parked turn's K6 lease is still live, so
// the wake turn must Resume after expiry (production: the river
// worker; tests: advance the fake clock, then Resume).
//
// Idempotent resend: repeating the SAME verdict after a commit
// (lost acknowledgement, crashed caller, duplicate delivery)
// succeeds and ensures the signal exists. A CONFLICTING verdict
// on a decided request stays refused.
func (f *Flow) Decide(ctx context.Context, tenant, approvalID, by string, approved bool, note string) error {
	if strings.TrimSpace(tenant) == "" {
		return errors.New("approval: tenant required")
	}
	req, err := f.appr.Get(ctx, approvalID)
	if err != nil {
		return err
	}
	if req.Tenant != tenant {
		return durable.ErrNotFound // no cross-tenant oracle
	}
	// Authorize the decider before touching workflow state (fail
	// closed; the policy names the refusing rule for audit).
	if v := f.pol.Evaluate(DecisionFacts{Tenant: tenant,
		ApprovalTenant: req.Tenant, Asker: req.AskedBy,
		Decider: by, Approved: approved}); !v.Allowed {
		return fmt.Errorf("approval: decider %q refused (%s: %s)", by, v.Rule, v.Reason)
	}
	id := "appr-" + approvalID
	if req.State == approvals.StateExpired {
		return f.expire(ctx, tenant, approvalID, id)
	}
	w, err := f.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return err
	}
	if w.Status.Terminal() {
		// Refuse BEFORE mutating the approval: no orphan
		// decisions on workflows that will never execute them.
		return fmt.Errorf("approval: workflow %q already %s", id, w.Status)
	}
	verdict := "denied"
	if approved {
		verdict = "approved"
	}
	err = f.com.Commit(ctx, tenant, approvalID, by, approved, note, id, channelPrefix+id, []byte(verdict))
	if err == nil {
		return nil
	}
	if errors.Is(err, approvals.ErrExpired) {
		// Lapsed between Get and Commit: same terminal path.
		return f.expire(ctx, tenant, approvalID, id)
	}
	if !errors.Is(err, approvals.ErrTerminal) {
		return err
	}
	// Possibly already decided (by us, before a lost ack): compare
	// the committed verdict instead of failing the retry.
	committed, gerr := f.appr.Get(ctx, approvalID)
	if gerr != nil {
		return err // original error stands when state is unreadable
	}
	if committed.State == approvals.StateApproved && approved ||
		committed.State == approvals.StateDenied && !approved {
		return f.com.EnsureSignal(ctx, tenant, id, channelPrefix+id, []byte(verdict))
	}
	return fmt.Errorf("approval: conflicting decision on %q (committed %s): %w",
		approvalID, committed.State, err)
}

// Resume advances a workflow (crash recovery replays from history).
// A wake turn that arrives before the parked turn's lease expires
// gets BusyError: back off past ClaimTTL and retry.
func (f *Flow) Resume(ctx context.Context, tenant, id string) error {
	return f.rt.Resume(ctx, tenant, id)
}

// expire converts a lapsed approval into a terminal workflow state:
// records the expired verdict, cancels the parked workflow, and
// reports the lapse to the caller (the decision stays refused).
// Recording failures surface (never silent); an already-terminal
// workflow needs no second cancel.
func (f *Flow) expire(ctx context.Context, tenant, approvalID, id string) error {
	if err := f.ev.Append(ctx, evidence.Record{
		Tenant:   tenant,
		Key:      "wf:" + id,
		Layer:    evidence.LayerReceipt,
		Decision: "expired",
		Reason:   "approval window lapsed for " + approvalID,
	}); err != nil {
		return fmt.Errorf("approval: request %q expired (verdict unrecorded: %v)", approvalID, err)
	}
	w, err := f.store.GetWorkflow(ctx, tenant, id)
	if err != nil {
		return fmt.Errorf("approval: request %q expired (workflow unreadable: %v)", approvalID, err)
	}
	if !w.Status.Terminal() {
		if err := f.rt.Cancel(ctx, tenant, id, "expiry"); err != nil {
			return fmt.Errorf("approval: request %q expired (cancel failed: %v)", approvalID, err)
		}
	}
	return fmt.Errorf("approval: request %q expired; estimate no longer decidable", approvalID)
}

// Cancel stops a workflow (owner withdrew the estimate). The pending
// approval request is left for audit; late decisions are refused.
func (f *Flow) Cancel(ctx context.Context, tenant, id, actor string) error {
	if strings.TrimSpace(tenant) == "" {
		return errors.New("approval: tenant required")
	}
	if strings.TrimSpace(actor) == "" {
		return errors.New("approval: actor required")
	}
	return f.rt.Cancel(ctx, tenant, id, actor)
}

// IssuanceKey is the K5 journal identity of the issue step's effect
// for a workflow: the same derivation the step uses (single source),
// exposed so callers can audit the recorded outcome evidence.
func IssuanceKey(tenant, wfID string) minirun.Key {
	ek := durable.StepCtx{Tenant: tenant, WorkflowID: wfID, Kind: Kind, Step: "issue"}.EffectKey()
	return minirun.Key{Tenant: ek.Tenant, Namespace: ek.Namespace, Key: ek.Key}
}

// StatusOf reads the workflow row (tenant-scoped by the store).
func (f *Flow) StatusOf(ctx context.Context, tenant, id string) (durable.Workflow, error) {
	return f.store.GetWorkflow(ctx, tenant, id)
}

// DueWakeups lists workflows due for a wake turn (river sweep).
func (f *Flow) DueWakeups(ctx context.Context, now time.Time, limit int) ([]durable.Workflow, error) {
	return f.rt.DueWakeups(ctx, now, limit)
}

// StuckWorkflows lists workflows needing redrive (river sweep).
func (f *Flow) StuckWorkflows(ctx context.Context, olderThan time.Time, limit int) ([]durable.Workflow, error) {
	return f.rt.StuckWorkflows(ctx, olderThan, limit)
}

// loadInput decodes the workflow input stored on the row.
func (f *Flow) loadInput(ctx context.Context, sc durable.StepCtx) (wfInput, error) {
	var in wfInput
	w, err := f.store.GetWorkflow(ctx, sc.Tenant, sc.WorkflowID)
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal(w.Input, &in); err != nil {
		return in, fmt.Errorf("approval: corrupt workflow input: %w", err)
	}
	return in, nil
}

// runValidate re-checks the estimate at execution time (defense in
// depth: Start already validated, the step pins the validated shape).
func (f *Flow) runValidate(sc durable.StepCtx) (durable.StepOut, error) {
	in, err := f.loadInput(sc.Ctx, sc)
	if err != nil {
		return durable.StepOut{}, err
	}
	if err := in.Estimate.Validate(); err != nil {
		return durable.StepOut{}, err
	}
	raw, err := json.Marshal(in.Estimate)
	if err != nil {
		return durable.StepOut{}, err
	}
	return durable.StepOut{Result: raw}, nil
}

// runPrice computes the estimate deterministically from the pinned card.
func (f *Flow) runPrice(sc durable.StepCtx) (durable.StepOut, error) {
	var est Estimate
	if err := json.Unmarshal(sc.Prior["validate"], &est); err != nil {
		return durable.StepOut{}, fmt.Errorf("approval: corrupt validated estimate: %w", err)
	}
	priced, err := pricing.Price(est.Request, f.card)
	if err != nil {
		return durable.StepOut{}, err
	}
	raw, err := json.Marshal(priced)
	if err != nil {
		return durable.StepOut{}, err
	}
	return durable.StepOut{Result: raw}, nil
}

// proposal carries the priced total to the receipt steps.
type proposal struct {
	ApprovalID string `json:"approval_id"`
	Key        string `json:"key"`
	TotalCents int64  `json:"total_cents"`
}

// runPropose records the proposal receipt before parking.
func (f *Flow) runPropose(sc durable.StepCtx) (durable.StepOut, error) {
	var priced pricing.Priced
	if err := json.Unmarshal(sc.Prior["price"], &priced); err != nil {
		return durable.StepOut{}, fmt.Errorf("approval: corrupt priced result: %w", err)
	}
	in, err := f.loadInput(sc.Ctx, sc)
	if err != nil {
		return durable.StepOut{}, err
	}
	prop := proposal{ApprovalID: in.ApprovalID, Key: in.Estimate.Key, TotalCents: priced.Total}
	if err := f.ev.Append(sc.Ctx, evidence.Record{
		Tenant:   sc.Tenant,
		Key:      "wf:" + sc.WorkflowID,
		Layer:    evidence.LayerReceipt,
		Decision: "proposed",
		Reason:   fmt.Sprintf("estimate %s total %d cents", in.Estimate.Key, priced.Total),
	}); err != nil {
		return durable.StepOut{}, err
	}
	raw, err := json.Marshal(prop)
	if err != nil {
		return durable.StepOut{}, err
	}
	return durable.StepOut{Result: raw}, nil
}

// runAwait parks until Decide signals the human verdict. The channel
// is deterministic per workflow (same channel on every attempt).
func (f *Flow) runAwait(sc durable.StepCtx) (durable.StepOut, error) {
	return durable.StepOut{Park: &durable.Park{SignalChannel: channelPrefix + sc.WorkflowID}}, nil
}

// verdict is the durable outcome of the issue step.
type verdict struct {
	Verdict string `json:"verdict"`
	Ref     string `json:"ref,omitempty"`
}

// runIssue executes the human decision: approved estimates issue
// through a fenced minirun effect (single-charge); denied estimates
// record the denial with no external call.
func (f *Flow) runIssue(sc durable.StepCtx) (durable.StepOut, error) {
	in, err := f.loadInput(sc.Ctx, sc)
	if err != nil {
		return durable.StepOut{}, err
	}
	decided, err := f.appr.Get(sc.Ctx, in.ApprovalID)
	if err != nil {
		return durable.StepOut{}, err
	}
	switch decided.State {
	case approvals.StateApproved:
		return f.issueApproved(sc, in)
	case approvals.StateDenied:
		return f.recordVerdict(sc, verdict{Verdict: "denied"})
	default:
		// Woken without a decision (spurious signal): fail closed —
		// the step retries only on explicit Resume.
		return durable.StepOut{}, fmt.Errorf("approval: no decision yet for %q", in.ApprovalID)
	}
}

// issueApproved sends through DoEffect: the K5 journal fences the
// call, so redelivered attempts converge on one logical issuance.
// Outcome mapping (B2): confirmed sends journal CONFIRMED;
// definite provider failures journal FAILED (terminal); ambiguous
// outcomes journal UNKNOWN and PARK for reconcile — never blind
// retry, never misrecorded failure.
func (f *Flow) issueApproved(sc durable.StepCtx, in wfInput) (durable.StepOut, error) {
	var prop proposal
	if err := json.Unmarshal(sc.Prior["propose"], &prop); err != nil {
		return durable.StepOut{}, fmt.Errorf("approval: corrupt proposal: %w", err)
	}
	op := IssuanceKey(sc.Tenant, sc.WorkflowID)
	pkey := issuanceProviderKey(sc.Tenant, sc.WorkflowID)
	err := minirun.DoEffect(sc.Ctx, f.runs, minirun.EffectSpec{
		Op: op,
		Perm: authz.Permission{
			Subject:   in.Actor,
			Object:    sc.Tenant + "/estimate/" + in.Estimate.Key,
			Operation: "issue",
		},
		Actor: in.Actor,
		Lease: time.Minute,
	}, func(minirun.AttemptCtx) (string, string, error) {
		r, err := f.send.Issue(sc.Ctx, in.Estimate.To,
			"Your estimate "+prop.Key,
			fmt.Sprintf("Total: %d cents. Scope: %s", prop.TotalCents, in.Estimate.Summary),
			pkey)
		if err != nil {
			if providerkit.Ambiguous(err) {
				return journal.StateUnknown,
					"ambiguous provider outcome (reconcile, do not retry blindly): " + err.Error(),
					nil
			}
			return "", "", err
		}
		return journal.StateConfirmed, r, nil
	})
	if err != nil {
		var unknown *minirun.EffectUnknownError
		if errors.As(err, &unknown) {
			// Park awaiting reconcile (deterministic channel
			// per workflow). Retries must not re-fire blind.
			return durable.StepOut{Park: &durable.Park{SignalChannel: reconcilePrefix + sc.WorkflowID}}, nil
		}
		return durable.StepOut{}, err
	}
	// Read the ref from the journal, not the attempt closure: crash
	// recovery replays DoEffect without re-running the attempt, and
	// the closure var would be empty on replay.
	ref, err := issuanceRef(sc.Ctx, f.runs, op)
	if err != nil {
		return durable.StepOut{}, err
	}
	return f.recordVerdict(sc, verdict{Verdict: "issued", Ref: ref})
}

// issuanceProviderKey renders the stable provider idempotency key
// for a workflow's issuance (one key per workflow, derived from
// the same identity as the K5 op).
func issuanceProviderKey(tenant, wfID string) string {
	return tenant + "\x00" + Kind + "\x00" + wfID + "\x00issue"
}

// issuanceRef reads the recorded provider ref: post-reconcile
// resolutions first, else the first attempt's close evidence.
func issuanceRef(ctx context.Context, runs *minirun.Stores, op minirun.Key) (string, error) {
	eff, err := runs.Journal.Lookup(ctx, op)
	if err != nil {
		return "", fmt.Errorf("approval: issuance journal unreadable: %w", err)
	}
	if eff.ResolvedEvidence != "" {
		return eff.ResolvedEvidence, nil
	}
	attempts, err := runs.Journal.Attempts(ctx, op)
	if err != nil || len(attempts) == 0 {
		return "", fmt.Errorf("approval: issuance has no recorded attempt: %w", err)
	}
	return attempts[0].CloseEvidence, nil
}

// ReconcileIssuance resolves an UNKNOWN issuance via the provider
// and wakes the parked workflow. Outcomes: "confirmed" (provider
// accepted; wake completes issuance with no resend), "failed"
// (provider positively rejected; wake terminates honestly),
// "held" (provider cannot say — no state change, operator
// retries), "none" (no journal row yet — issue never attempted).
// In-flight attempts are left alone ("in-progress").
// Infrastructure errors return err with no state change.
func (f *Flow) ReconcileIssuance(ctx context.Context, tenant, wfID string) (string, error) {
	if _, err := f.store.GetWorkflow(ctx, tenant, wfID); err != nil {
		return "", err // tenant-scoped by the store
	}
	op := IssuanceKey(tenant, wfID)
	eff, err := f.runs.Journal.Lookup(ctx, op)
	if err != nil {
		if errors.Is(err, journal.ErrNoEffect) {
			return "none", nil
		}
		return "", fmt.Errorf("approval: reconcile lookup: %w", err)
	}
	switch eff.State {
	case journal.StateConfirmed:
		return "confirmed", nil
	case journal.StateFailed:
		return "failed", nil
	case journal.StateUnknown:
		// Resolve below.
	case journal.StatePending, journal.StateAttempting:
		return "in-progress", nil
	default:
		return "", fmt.Errorf("approval: issuance in state %q", eff.State)
	}
	in, err := f.loadInput(ctx, durable.StepCtx{Tenant: tenant, WorkflowID: wfID})
	if err != nil {
		return "", err
	}
	state, pev, err := f.send.Query(ctx, issuanceProviderKey(tenant, wfID))
	if err != nil {
		return "", fmt.Errorf("approval: provider query: %w", err)
	}
	if strings.TrimSpace(pev) == "" {
		// Resolve demands reconciler evidence; a taciturn
		// provider still yields an auditable record.
		pev = "provider reported " + string(state)
	}
	spec := minirun.EffectSpec{
		Op: op,
		Perm: authz.Permission{
			Subject:   in.Actor,
			Object:    tenant + "/estimate/" + in.Estimate.Key,
			Operation: "issue",
		},
		Actor: in.Actor,
		Lease: time.Minute,
	}
	switch state {
	case DeliveryConfirmed:
		if err := minirun.DoResolve(ctx, f.runs, spec, f.runs.Authz, journal.StateConfirmed, pev); err != nil {
			return "", fmt.Errorf("approval: resolve confirmed: %w", err)
		}
	case DeliveryFailed:
		if err := minirun.DoResolve(ctx, f.runs, spec, f.runs.Authz, journal.StateFailed, pev); err != nil {
			return "", fmt.Errorf("approval: resolve failed: %w", err)
		}
	case DeliveryUnknown:
		return "held", nil // no state change; operator retries
	default:
		return "", fmt.Errorf("approval: provider reported state %q", state)
	}
	// Wake the parked issue step (same lease-adopt pacing as Decide:
	// the caller resumes after expiry; river sweep redrives).
	if err := f.rt.Signal(ctx, tenant, wfID, reconcilePrefix+wfID, []byte(state)); err != nil {
		return "", fmt.Errorf("approval: reconcile signal: %w", err)
	}
	return string(state), nil
}

// recordVerdict appends the terminal receipt and returns it as the
// step result.
func (f *Flow) recordVerdict(sc durable.StepCtx, v verdict) (durable.StepOut, error) {
	if err := f.ev.Append(sc.Ctx, evidence.Record{
		Tenant:   sc.Tenant,
		Key:      "wf:" + sc.WorkflowID,
		Layer:    evidence.LayerReceipt,
		Decision: v.Verdict,
		Reason:   v.Ref,
	}); err != nil {
		return durable.StepOut{}, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return durable.StepOut{}, err
	}
	return durable.StepOut{Result: raw}, nil
}

// runReceipt passes the verdict through as the workflow's final result.
func (f *Flow) runReceipt(sc durable.StepCtx) (durable.StepOut, error) {
	return durable.StepOut{Result: sc.Prior["issue"]}, nil
}
