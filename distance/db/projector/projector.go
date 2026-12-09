package projector

import (
	"context"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapps/distance/db/store"
)

// Buckets (grounded: A-15 + plan3 §3.4 three-bucket shell — "Needs
// you", "Running quietly", "Done today").
const (
	BucketNeedsYou       = "needs_you"
	BucketRunningQuietly = "running_quietly"
	BucketDoneToday      = "done_today"
)

// Item is the public projection contract (P7 reads this shape).
type Item struct {
	ConversationID string    `json:"conversation_id"`
	TenantID       string    `json:"tenant_id"`
	Bucket         string    `json:"bucket"`
	Title          string    `json:"title"`
	Subtitle       string    `json:"subtitle"`
	ReceiptRefs    []string  `json:"receipt_refs"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// BucketFor maps a conversation state to its bucket:
//   - needs_you: needs_owner + failed (A-10's failed alias is
//     needs_attention — grounded, not chosen).
//   - done_today: resolved + closed (the "today" window is a P7
//     read-time filter; the projector assigns the done bucket).
//   - running_quietly: everything in the pipeline (new, active_agent,
//     active_human — a human-held conversation is in progress, not
//     blocked on the owner and not done).
func BucketFor(state string) string {
	switch state {
	case store.ConvNeedsOwner, store.ConvFailed:
		return BucketNeedsYou
	case store.ConvResolved, store.ConvClosed:
		return BucketDoneToday
	default:
		return BucketRunningQuietly
	}
}

// Domain is the projector's read surface: one conversation's worth of
// domain rows. The pure Build function takes this (testable without a
// database); Rebuild loads it from the store.
type Domain struct {
	Conversation store.Conversation
	Contact      store.Contact
	Messages     []store.Message
	ReceiptRefs  []string
}

// Build derives an Item from domain rows (pure: same input, same
// output, always). Title is the contact's display name; subtitle is
// "<state> · <n> messages" plus the latest message's direction/channel
// when any exist.
func Build(d Domain) Item {
	sub := d.Conversation.State + " · no messages yet"
	if n := len(d.Messages); n > 0 {
		last := d.Messages[n-1]
		sub = fmt.Sprintf("%s · %d messages · last %s %s",
			d.Conversation.State, n, last.Direction, last.Channel)
	}
	refs := d.ReceiptRefs
	if refs == nil {
		refs = []string{}
	}
	return Item{
		ConversationID: d.Conversation.ID,
		TenantID:       d.Conversation.TenantID,
		Bucket:         BucketFor(d.Conversation.State),
		Title:          d.Contact.DisplayName,
		Subtitle:       sub,
		ReceiptRefs:    refs,
	}
}

// Projector rebuilds projection rows from domain rows.
type Projector struct{ store *store.Store }

// New binds a Projector to a store.
func New(s *store.Store) *Projector { return &Projector{store: s} }

// Rebuild derives one conversation's Item from current domain rows and
// upserts it. Idempotent: repeated rebuilds converge (same domain
// state yields byte-identical rows modulo updated_at).
func (p *Projector) Rebuild(ctx context.Context, tenantID, convID string) (*Item, error) {
	conv, err := p.store.GetConversation(ctx, tenantID, convID)
	if err != nil {
		return nil, err
	}
	contact, err := p.store.GetContact(ctx, tenantID, conv.ContactID)
	if err != nil {
		return nil, err
	}
	msgs, err := p.store.ListMessages(ctx, tenantID, convID)
	if err != nil {
		return nil, err
	}
	refs, err := p.store.ListRunReceiptRefs(ctx, tenantID, convID)
	if err != nil {
		return nil, err
	}
	it := Build(Domain{Conversation: *conv, Contact: *contact, Messages: msgs, ReceiptRefs: refs})
	wrote, err := p.store.WriteProjection(ctx, tenantID, convID, it.Bucket, it.Title, it.Subtitle, it.ReceiptRefs)
	if err != nil {
		return nil, err
	}
	it.UpdatedAt = wrote.UpdatedAt
	return &it, nil
}

// RebuildTenant rebuilds every conversation of one tenant in ID order
// (deterministic full-rebuild; returns the rebuilt count).
func (p *Projector) RebuildTenant(ctx context.Context, tenantID string) (int, error) {
	ids, err := p.store.ListConversationIDs(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, err := p.Rebuild(ctx, tenantID, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}
