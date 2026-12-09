package store

import (
	"context"
	"time"
)

// Tenant is the tenancy root (A-12). VerifyTenant reads here.
type Tenant struct {
	ID        string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Project scopes conversations, packs, and bundles to a tenant.
type Project struct {
	ID        string
	TenantID  string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// User is a tenant-scoped operator/human identity.
type User struct {
	ID        string
	TenantID  string
	Handle    string
	Role      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// VerifyTenant proves tenantID exists. All child creates join through
// tenant-scoped parents instead, so this is used only at trust
// boundaries (session/project attribution).
func (s *Store) VerifyTenant(ctx context.Context, tenantID string) error {
	var one int
	err := s.db.QueryRow(ctx, `SELECT 1 FROM tenants WHERE id = $1`, tenantID).Scan(&one)
	return notFound(err)
}

// CreateTenant inserts a tenancy root with an explicit ID.
func (s *Store) CreateTenant(ctx context.Context, id, name string) (*Tenant, error) {
	t := &Tenant{ID: id, Name: name}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO tenants (id, name, created_at, updated_at)
		VALUES ($1, $2, $3, $3) RETURNING created_at, updated_at`,
		id, name, now).Scan(&t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, err
	}
	return t, nil
}

// CreateProject inserts a tenant-scoped project (explicit ID).
func (s *Store) CreateProject(ctx context.Context, tenantID, id, name string) (*Project, error) {
	p := &Project{ID: id, TenantID: tenantID, Name: name}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO projects (id, tenant_id, name, created_at, updated_at)
		SELECT $1, $2, $3, $4, $4 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, name, now).Scan(&p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return p, nil
}

// GetProject reads one project; cross-tenant reads are NotFound.
func (s *Store) GetProject(ctx context.Context, tenantID, id string) (*Project, error) {
	p := &Project{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, name, created_at, updated_at
		FROM projects WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&p.ID, &p.TenantID, &p.Name, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return p, nil
}

// CreateUser inserts a tenant-scoped user (explicit ID, unique handle
// per tenant).
func (s *Store) CreateUser(ctx context.Context, tenantID, id, handle, role string) (*User, error) {
	u := &User{ID: id, TenantID: tenantID, Handle: handle, Role: role}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO users (id, tenant_id, handle, role, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $5 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, handle, role, now).Scan(&u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return u, nil
}

// GetUserByHandle reads one user by its per-tenant natural key.
func (s *Store) GetUserByHandle(ctx context.Context, tenantID, handle string) (*User, error) {
	u := &User{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, handle, role, created_at, updated_at
		FROM users WHERE tenant_id = $1 AND handle = $2`, tenantID, handle).Scan(
		&u.ID, &u.TenantID, &u.Handle, &u.Role, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return u, nil
}
