package store

import (
	"context"
	"time"
)

// Contact is a tenant-scoped human or channel user.
type Contact struct {
	ID          string
	TenantID    string
	DisplayName string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ChannelIdentity binds a contact to one channel's external ID
// (Slack user/channel/thread). Unique per (channel, external_id).
type ChannelIdentity struct {
	ID         string
	TenantID   string
	ContactID  string
	Channel    string
	ExternalID string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateContact inserts a tenant-scoped contact (explicit ID).
func (s *Store) CreateContact(ctx context.Context, tenantID, id, displayName string) (*Contact, error) {
	c := &Contact{ID: id, TenantID: tenantID, DisplayName: displayName}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO contacts (id, tenant_id, display_name, created_at, updated_at)
		SELECT $1, $2, $3, $4, $4 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, displayName, now).Scan(&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return c, nil
}

// GetContact reads one contact; cross-tenant reads are NotFound.
func (s *Store) GetContact(ctx context.Context, tenantID, id string) (*Contact, error) {
	c := &Contact{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, display_name, created_at, updated_at
		FROM contacts WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&c.ID, &c.TenantID, &c.DisplayName, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return c, nil
}

// CreateChannelIdentity binds a contact to a channel identity. The
// contact must belong to the same tenant (verified inline, atomically).
func (s *Store) CreateChannelIdentity(ctx context.Context, tenantID, id, contactID, channel, externalID string) (*ChannelIdentity, error) {
	ci := &ChannelIdentity{ID: id, TenantID: tenantID, ContactID: contactID, Channel: channel, ExternalID: externalID}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO channel_identities
		(id, tenant_id, contact_id, channel, external_id, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $6 WHERE EXISTS
		(SELECT 1 FROM contacts WHERE id = $3 AND tenant_id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, contactID, channel, externalID, now).Scan(&ci.CreatedAt, &ci.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return ci, nil
}

// GetChannelIdentity resolves a channel binding; cross-tenant reads
// are NotFound even though the natural key is global.
func (s *Store) GetChannelIdentity(ctx context.Context, tenantID, channel, externalID string) (*ChannelIdentity, error) {
	ci := &ChannelIdentity{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, contact_id, channel, external_id, created_at, updated_at
		FROM channel_identities
		WHERE channel = $1 AND external_id = $2 AND tenant_id = $3`,
		channel, externalID, tenantID).Scan(
		&ci.ID, &ci.TenantID, &ci.ContactID, &ci.Channel, &ci.ExternalID,
		&ci.CreatedAt, &ci.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return ci, nil
}
