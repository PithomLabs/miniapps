package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Trigger is one A-10 transition trigger.
type Trigger string

const (
	// AcceptInbound: new -> active_agent (durable inbound acceptance).
	AcceptInbound Trigger = "accept-inbound"
	// Takeover: active_agent -> active_human, generation++.
	Takeover Trigger = "takeover"
	// HandBack: active_human -> active_agent, generation++.
	HandBack Trigger = "hand-back"
	// Escalate: active_agent -> needs_owner.
	Escalate Trigger = "escalate"
	// Complete: active_agent -> resolved (authorized completion only).
	Complete Trigger = "complete"
	// HumanClose: active_human -> resolved.
	HumanClose Trigger = "human-close"
	// OwnerToAgent: needs_owner -> active_agent, generation++.
	OwnerToAgent Trigger = "owner-to-agent"
	// OwnerToHuman: needs_owner -> active_human.
	OwnerToHuman Trigger = "owner-to-human"
	// SweepClose: resolved -> closed (retention sweep; seals the archive).
	SweepClose Trigger = "sweep-close"
	// Fail: any active state -> failed (dead-letter marker, never lost).
	Fail Trigger = "fail"
	// Reopen: resolved/closed -> needs_owner (owner action only).
	Reopen Trigger = "reopen"
	// Cancel: any active state -> failed, pending effects revoked.
	Cancel Trigger = "cancel"
)

// IllegalTransition is returned when a trigger does not apply to the
// conversation's current state. Zero state change on this error.
type IllegalTransition struct {
	Trigger Trigger
	From    string
}

func (e IllegalTransition) Error() string {
	return fmt.Sprintf("machine: trigger %q illegal from state %q", e.Trigger, e.From)
}

// transition is one legal (trigger, from) -> to edge.
type transition struct {
	to   string
	bump bool // generation++
}

// table is the full A-10 transition matrix.
var table = map[Trigger]map[string]transition{
	AcceptInbound: {store.ConvNew: {to: store.ConvActiveAgent}},
	Takeover:      {store.ConvActiveAgent: {to: store.ConvActiveHuman, bump: true}},
	HandBack:      {store.ConvActiveHuman: {to: store.ConvActiveAgent, bump: true}},
	Escalate:      {store.ConvActiveAgent: {to: store.ConvNeedsOwner}},
	Complete:      {store.ConvActiveAgent: {to: store.ConvResolved}},
	HumanClose:    {store.ConvActiveHuman: {to: store.ConvResolved}},
	OwnerToAgent:  {store.ConvNeedsOwner: {to: store.ConvActiveAgent, bump: true}},
	OwnerToHuman:  {store.ConvNeedsOwner: {to: store.ConvActiveHuman}},
	SweepClose:    {store.ConvResolved: {to: store.ConvClosed}},
	Fail: {
		store.ConvNew:         {to: store.ConvFailed},
		store.ConvActiveAgent: {to: store.ConvFailed},
		store.ConvActiveHuman: {to: store.ConvFailed},
		store.ConvNeedsOwner:  {to: store.ConvFailed},
	},
	Reopen: {
		store.ConvResolved: {to: store.ConvNeedsOwner},
		store.ConvClosed:   {to: store.ConvNeedsOwner},
	},
	Cancel: {
		store.ConvNew:         {to: store.ConvFailed},
		store.ConvActiveAgent: {to: store.ConvFailed},
		store.ConvActiveHuman: {to: store.ConvFailed},
		store.ConvNeedsOwner:  {to: store.ConvFailed},
	},
}

// Side-effect event kinds (durable markers in interaction_events;
// P4 consumers wire notify/dispatch/replay to these).
const (
	EventEscalated  = "escalated"
	EventCompleted  = "completed"
	EventArchived   = "archived"
	EventDeadLetter = "dead_letter"
	EventCancelled  = "cancelled"
	EventReopened   = "reopened"
)

// Machine executes serialized A-10 transitions.
type Machine struct {
	pool *pgxpool.Pool
	seq  atomic.Int64
}

// New binds a Machine to a pool.
func New(pool *pgxpool.Pool) *Machine { return &Machine{pool: pool} }

// Transition applies one trigger to a conversation in a single
// serialized transaction (row lock held throughout). Reason feeds the
// side-effect markers (escalation reason, failure cause, cancel note).
// Illegal triggers return IllegalTransition with zero state change;
// missing/foreign conversations return store.ErrNotFound.
func (m *Machine) Transition(ctx context.Context, tenantID, convID string, tg Trigger, reason string) (*store.Conversation, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	moved, err := m.TransitionWithStore(ctx, store.New(nil).WithTx(tx), tenantID, convID, tg, reason)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return moved, nil
}

// TransitionWithStore applies one trigger inside the caller's store
// handle: when that store is tx-bound, the transition joins the
// caller's transaction (D-P4-02 single-tx acceptance); legality,
// locking, and markers are identical to Transition. The caller owns
// commit/rollback.
func (m *Machine) TransitionWithStore(ctx context.Context, s *store.Store, tenantID, convID string, tg Trigger, reason string) (*store.Conversation, error) {
	locked, err := s.LockConversation(ctx, tenantID, convID)
	if err != nil {
		return nil, err
	}
	edges, ok := table[tg]
	if !ok {
		return nil, IllegalTransition{Trigger: tg, From: locked.State}
	}
	edge, ok := edges[locked.State]
	if !ok {
		return nil, IllegalTransition{Trigger: tg, From: locked.State}
	}
	moved, err := s.SetConversationState(ctx, tenantID, convID, locked.State, edge.to, edge.bump)
	if err != nil {
		return nil, err
	}
	// Markers land AFTER the move and use the machine's own unguarded
	// writer: the seal writes its own seal (sweep archived-marker lands
	// on a closed row, reopened-marker leaves one). Same transaction,
	// so atomicity is unchanged.
	if err := m.sideEffects(ctx, s, tenantID, moved, tg, reason); err != nil {
		return nil, err
	}
	return moved, nil
}

// sideEffects runs the A-10 same-transaction markers for a transition.
func (m *Machine) sideEffects(ctx context.Context, s *store.Store, tenantID string, c *store.Conversation, tg Trigger, reason string) error {
	mark := func(kind string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		id := fmt.Sprintf("ev_%s_%d_%d", c.ID, m.seq.Add(1), time.Now().UnixNano())
		_, err = s.RecordTransitionMark(ctx, tenantID, id, c.ID, kind, raw)
		return err
	}
	switch tg {
	case Escalate:
		return mark(EventEscalated, map[string]string{"reason": reason})
	case Complete, HumanClose:
		if err := mark(EventCompleted, map[string]string{
			"via": string(tg), "generation": fmt.Sprint(c.Generation),
		}); err != nil {
			return err
		}
		_, err := s.RecordReceipt(ctx, tenantID,
			fmt.Sprintf("rc_%s_%d", c.ID, m.seq.Add(1)),
			store.ReceiptDecision, store.ReceiptLive,
			[]byte(fmt.Sprintf(`{"conversation":%q,"trigger":%q}`,
				c.ID, string(tg))),
			"core-machine")
		return err
	case SweepClose:
		return mark(EventArchived, map[string]string{"policy": "retention-sweep"})
	case Fail:
		return mark(EventDeadLetter, map[string]string{
			"reason": reason, "replay_key": "replay:" + c.ID,
		})
	case Cancel:
		if err := mark(EventCancelled, map[string]string{"reason": reason}); err != nil {
			return err
		}
		_, err := s.RefusePendingEffects(ctx, tenantID, c.ID, "cancelled:"+reason)
		return err
	case Reopen:
		return mark(EventReopened, map[string]string{"reason": reason})
	default:
		return nil
	}
}
