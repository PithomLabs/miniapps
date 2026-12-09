package store

import (
	"context"
	"time"
)

// Ticket is the operational record on a conversation.
type Ticket struct {
	ID             string
	TenantID       string
	ConversationID string
	Title          string
	Priority       string
	Assignee       string
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// TicketNote is an agent/human/system annotation on a ticket.
type TicketNote struct {
	ID         string
	TenantID   string
	TicketID   string
	AuthorKind string
	Body       string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Booking statuses (A-12 closed set).
const (
	BookingHeld      = "held"
	BookingConfirmed = "confirmed"
	BookingExpired   = "expired"
	BookingCancelled = "cancelled"
)

// Booking is a hold/confirm/expiry reservation (plan3 §7.4).
type Booking struct {
	ID             string
	TenantID       string
	ConversationID string
	Resource       string
	SlotStart      time.Time
	SlotEnd        time.Time
	Status         string
	HoldExpiresAt  time.Time
	HasHoldExpiry  bool
	ProviderRef    string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CreateTicket opens a ticket on a same-tenant conversation.
func (s *Store) CreateTicket(ctx context.Context, tenantID, id, conversationID, title, priority string) (*Ticket, error) {
	t := &Ticket{ID: id, TenantID: tenantID, ConversationID: conversationID,
		Title: title, Priority: priority, Status: "open"}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO tickets
		(id, tenant_id, conversation_id, title, priority, assignee, status,
		 created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, '', 'open', $6, $6 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, title, priority, now).Scan(
		&t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return t, nil
}

// classifyTicketWrite maps a zero-row ticket-child write through the
// ticket's conversation (missing/foreign -> NotFound, sealed -> Closed).
func (s *Store) classifyTicketWrite(ctx context.Context, tenantID, ticketID string) error {
	t, err := s.GetTicket(ctx, tenantID, ticketID)
	if err != nil {
		return err
	}
	return s.classifyConvWrite(ctx, tenantID, t.ConversationID)
}

// GetTicket reads one ticket; cross-tenant is NotFound.
func (s *Store) GetTicket(ctx context.Context, tenantID, id string) (*Ticket, error) {
	t := &Ticket{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id, title,
		priority, assignee, status, created_at, updated_at FROM tickets
		WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&t.ID, &t.TenantID, &t.ConversationID, &t.Title, &t.Priority,
		&t.Assignee, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return t, nil
}

// AddTicketNote appends a note to a same-tenant ticket.
func (s *Store) AddTicketNote(ctx context.Context, tenantID, id, ticketID, authorKind, body string) (*TicketNote, error) {
	n := &TicketNote{ID: id, TenantID: tenantID, TicketID: ticketID,
		AuthorKind: authorKind, Body: body}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO ticket_notes
		(id, tenant_id, ticket_id, author_kind, body, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $6 WHERE EXISTS
		(SELECT 1 FROM tickets t JOIN conversations c
			ON c.id = t.conversation_id
			WHERE t.id = $3 AND t.tenant_id = $2 AND c.state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, ticketID, authorKind, body, now).Scan(
		&n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyTicketWrite(ctx, tenantID, ticketID)
		}
		return nil, err
	}
	return n, nil
}

// CreateBooking holds a slot on a same-tenant conversation. A zero
// holdExpiry means no expiry (open hold).
func (s *Store) CreateBooking(ctx context.Context, tenantID, id, conversationID, resource string, slotStart, slotEnd, holdExpiry time.Time) (*Booking, error) {
	b := &Booking{ID: id, TenantID: tenantID, ConversationID: conversationID,
		Resource: resource, SlotStart: slotStart, SlotEnd: slotEnd,
		Status: BookingHeld}
	now := nowUTC()
	var hx any
	if !holdExpiry.IsZero() {
		hx = holdExpiry
		b.HoldExpiresAt, b.HasHoldExpiry = holdExpiry, true
	}
	err := s.db.QueryRow(ctx, `INSERT INTO bookings
		(id, tenant_id, conversation_id, resource, slot_start, slot_end,
		 status, hold_expires_at, provider_ref, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, 'held', $7, '', $8, $8 WHERE EXISTS
		(SELECT 1 FROM conversations
			WHERE id = $3 AND tenant_id = $2 AND state != 'closed')
		RETURNING created_at, updated_at`,
		id, tenantID, conversationID, resource, slotStart.UTC(), slotEnd.UTC(),
		hx, now).Scan(&b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		if isNoRows(err) {
			return nil, s.classifyConvWrite(ctx, tenantID, conversationID)
		}
		return nil, err
	}
	return b, nil
}

// GetBooking reads one booking; cross-tenant is NotFound.
func (s *Store) GetBooking(ctx context.Context, tenantID, id string) (*Booking, error) {
	b := &Booking{}
	var hx *time.Time
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, conversation_id, resource,
		slot_start, slot_end, status, hold_expires_at, provider_ref,
		created_at, updated_at FROM bookings
		WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&b.ID, &b.TenantID, &b.ConversationID, &b.Resource, &b.SlotStart,
		&b.SlotEnd, &b.Status, &hx, &b.ProviderRef, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	if hx != nil {
		b.HoldExpiresAt, b.HasHoldExpiry = *hx, true
	}
	return b, nil
}
