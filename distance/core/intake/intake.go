package intake

import (
	"context"
	"fmt"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/digests"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
)

// Inbound is the internal intake contract (P6 maps Slack Events API
// deliveries onto this; P4 exercises it with fixtures). ContactID must
// resolve in-tenant; ConversationID empty routes to the contact's open
// conversation or creates one (ProjectID then required).
type Inbound struct {
	TenantID       string
	ProjectID      string
	Channel        string
	EventID        string
	ContactID      string
	ConversationID string
	ThreadRef      string
	Body           string
}

// Acceptance reports one durable accept. Duplicates return the
// ORIGINAL conversation with IsNew=false and no new work. Dispatched
// is false when the conversation state takes messages but no agent
// turn (human-held, needs-owner, resolved/failed); closed refuses.
type Acceptance struct {
	ConversationID string
	MessageID      string
	RunID          string
	IsNew          bool
	Dispatched     bool
}

// Core is the intake root: pool for transactions, client for
// outbox enqueue, auth for tenant stamping, machine for transitions.
type Core struct {
	Pool   *pgxpool.Pool
	Client *riverqueue.Client[pgx.Tx]
	Auth   t1river.TenantAuth
	Mach   *machine.Machine
}

// openStates take follow-up routing: an unaddressed inbound attaches
// to the contact's newest open conversation instead of forking.
var openStates = map[string]bool{
	store.ConvNew: true, store.ConvActiveAgent: true,
	store.ConvActiveHuman: true, store.ConvNeedsOwner: true,
}

// dispatchStates take an agent turn on inbound: new (via accept) and
// agent-held (follow-up). Human-held, needs-owner, and terminal
// states record the message but dispatch nothing.
var dispatchStates = map[string]bool{
	store.ConvNew: true, store.ConvActiveAgent: true,
}

// IsOpenState reports whether a conversation state takes follow-up
// routing (single source for intake routing and the UI's current-
// conversation read — never duplicate this set).
func IsOpenState(state string) bool {
	return openStates[state]
}

// Accept durably receives one inbound event. Exactly-once effect:
// same (channel, event) twice converges to the original conversation
// with IsNew=false and zero new rows.
func (c *Core) Accept(ctx context.Context, in Inbound) (*Acceptance, error) {
	if err := validate(in); err != nil {
		return nil, err
	}
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s := store.New(nil).WithTx(tx)

	convID := in.ConversationID
	if convID == "" {
		convID, err = c.routeOrCreate(ctx, s, in)
		if err != nil {
			return nil, err
		}
	}
	// Every accept holds the conversation lock: concurrent accepts on
	// one conversation serialize (dedup + transition + run creation).
	locked, err := s.LockConversation(ctx, in.TenantID, convID)
	if err != nil {
		return nil, err
	}
	conv, isNew, err := s.ClaimInbox(ctx, in.TenantID, in.Channel, in.EventID, convID)
	if err != nil {
		return nil, err
	}
	if !isNew {
		_ = tx.Rollback(ctx)
		return &Acceptance{ConversationID: conv}, nil
	}
	msgID, err := store.NewID("ms")
	if err != nil {
		return nil, err
	}
	if _, err := s.AppendMessage(ctx, in.TenantID, msgID, convID, store.MsgIn, in.Channel, in.ThreadRef, in.Body); err != nil {
		return nil, err
	}
	out := &Acceptance{ConversationID: convID, MessageID: msgID, IsNew: true}
	if !dispatchStates[locked.State] {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return out, nil
	}
	gen := locked.Generation
	if locked.State == store.ConvNew {
		moved, err := c.Mach.TransitionWithStore(ctx, s, in.TenantID, convID, machine.AcceptInbound, "durable inbound acceptance")
		if err != nil {
			return nil, err
		}
		gen = moved.Generation
	}
	runID, err := store.NewID("rn")
	if err != nil {
		return nil, err
	}
	ledgerID := "lg_" + convID
	// Cap 0 is fail-closed: no spend authorized until the owner raises
	// it (D-P4-06 owns raise/resume); the snapshot anchors the run.
	// Ensure (never raw create): follow-up accepts re-enter this path,
	// and a duplicate error would abort the whole accept tx.
	if _, err := s.EnsureLedger(ctx, in.TenantID, ledgerID, store.LedgerConversation, convID, "", 0); err != nil {
		return nil, err
	}
	snap := []byte(fmt.Sprintf(`{"ledger":%q,"conversation":%q}`, ledgerID, convID))
	if _, err := s.CreateAgentRun(ctx, in.TenantID, runID, convID, gen, snap); err != nil {
		return nil, err
	}
	// P5 digest pin + snapshot (same tx; §7-minimal P4 touch).
	// Conversations without pins adopt the versioned corpus defaults
	// (pack rows ensured idempotently first), so every dispatched run
	// snapshots usable digests; `locked` holds the conv lock for this
	// tx, so nothing here races a concurrent pin.
	// P5 digest pin + snapshot (same tx; §7-minimal P4 touch):
	// unpinned conversations adopt the versioned corpus defaults and
	// the run snapshots the final pins. `locked` holds the conv lock
	// for this tx, so nothing here races a concurrent pin.
	defPol, defKb, defPolRef, defKbRef, defVer, err := digests.DefaultPins()
	if err != nil {
		return nil, err
	}
	polID, err := store.NewID("pb")
	if err != nil {
		return nil, err
	}
	kbID, err := store.NewID("kp")
	if err != nil {
		return nil, err
	}
	pins := store.DigestPins{Policy: defPol, Knowledge: defKb,
		PolicyRef: defPolRef, KnowledgeRef: defKbRef,
		PolicyID: polID, KnowledgeID: kbID, Version: defVer}
	if err := s.PinDefaultsAndSnapshot(ctx, in.TenantID, convID, runID, pins); err != nil {
		return nil, err
	}
	// Run-start envelope reservation (D-P4-06): the run's ledger caps
	// at the conversation remainder, atomically with run creation.
	convLedger, err := s.GetLedger(ctx, in.TenantID, ledgerID)
	if err != nil {
		return nil, err
	}
	rem := convLedger.CapMinor - convLedger.SpentMinor
	if rem < 0 {
		rem = 0
	}
	if _, err := s.EnsureLedger(ctx, in.TenantID, "lg_run_"+runID, store.LedgerRun, runID, "", rem); err != nil {
		return nil, err
	}
	args := &jobs.DispatchArgs{
		TenantArgs:     &t1river.TenantArgs{},
		RunID:          runID,
		ConversationID: convID,
	}
	if _, err := t1river.EnqueueTx(ctx, tx, c.Client, c.Auth, in.TenantID, args, nil); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	out.RunID, out.Dispatched = runID, true
	return out, nil
}

func validate(in Inbound) error {
	for _, f := range []struct {
		name, val string
	}{
		{"tenant", in.TenantID},
		{"channel", in.Channel},
		{"event_id", in.EventID},
		{"contact", in.ContactID},
	} {
		if f.val == "" {
			return fmt.Errorf("intake: %s required", f.name)
		}
	}
	if in.ConversationID == "" && in.ProjectID == "" {
		return fmt.Errorf("intake: project required when creating a conversation")
	}
	return nil
}

// routeOrCreate attaches to the contact's newest open conversation,
// else creates one. Distinct events may race to create; each event is
// distinct work (dedup keys are per-event), so no invariant breaks.
func (c *Core) routeOrCreate(ctx context.Context, s *store.Store, in Inbound) (string, error) {
	ids, err := s.ListConversationsByContact(ctx, in.TenantID, in.ContactID)
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		conv, err := s.GetConversation(ctx, in.TenantID, id)
		if err != nil {
			return "", err
		}
		if openStates[conv.State] {
			return id, nil
		}
	}
	convID, err := store.NewID("cv")
	if err != nil {
		return "", err
	}
	if _, err := s.CreateConversation(ctx, in.TenantID, convID, in.ProjectID, in.ContactID); err != nil {
		return "", err
	}
	return convID, nil
}
