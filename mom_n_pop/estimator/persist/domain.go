package persist

import (
	"context"

	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
)

// PGLeadStore is the production lead.Store over the Miniapp-owned
// database. IDs are tenant-qualified with a random suffix
// (opaque); creation order comes from the seq column.
type PGLeadStore struct{ s *Store }

var _ lead.Store = (*PGLeadStore)(nil)

// Leads returns the production lead store (shares the pool).
func (s *Store) Leads() *PGLeadStore { return &PGLeadStore{s: s} }

func (p *PGLeadStore) Create(ctx context.Context, l lead.Lead) (lead.Lead, error) {
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return lead.Lead{}, err
	}
	if l.Name == "" {
		return lead.Lead{}, errLeadNameRequired()
	}
	suffix, err := randomHex(8)
	if err != nil {
		return lead.Lead{}, err
	}
	l.ID = tenant + "/lead-" + suffix
	l.Tenant = tenant
	if _, err := p.s.pool.Exec(ctx,
		`INSERT INTO leads (id, tenant, name, address, phone, email)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		l.ID, tenant, l.Name, l.Address, l.Phone, l.Email); err != nil {
		return lead.Lead{}, err
	}
	return l, nil
}

func (p *PGLeadStore) Get(ctx context.Context, id string) (lead.Lead, error) {
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return lead.Lead{}, err
	}
	var l lead.Lead
	err = p.s.pool.QueryRow(ctx,
		`SELECT id, tenant, name, address, phone, email FROM leads
		 WHERE id = $1 AND tenant = $2`, id, tenant).
		Scan(&l.ID, &l.Tenant, &l.Name, &l.Address, &l.Phone, &l.Email)
	if err != nil {
		return lead.Lead{}, lead.ErrNotFound // foreign == missing
	}
	return l, nil
}

func (p *PGLeadStore) List(ctx context.Context, limit int) ([]lead.Lead, error) {
	tenant, err := identity.RequireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, errLeadBadLimit()
	}
	rows, err := p.s.pool.Query(ctx,
		`SELECT id, tenant, name, address, phone, email FROM leads
		 WHERE tenant = $1 ORDER BY seq LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lead.Lead
	for rows.Next() {
		var l lead.Lead
		if err := rows.Scan(&l.ID, &l.Tenant, &l.Name, &l.Address, &l.Phone, &l.Email); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PGContactSink is the production contacts.Sink over the
// Miniapp-owned database. Put is last-write-wins (upsert).
type PGContactSink struct{ s *Store }

var _ contacts.Sink = (*PGContactSink)(nil)

// ContactSink returns the production contacts sink (shares the pool).
func (s *Store) ContactSink() *PGContactSink { return &PGContactSink{s: s} }

func (p *PGContactSink) Put(ctx context.Context, tenant string, c contacts.Contact) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if tenant == "" || c.ID == "" {
		return errSinkRequired()
	}
	_, err := p.s.pool.Exec(ctx,
		`INSERT INTO contacts (tenant, contact_id, name, email, phone)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (tenant, contact_id) DO UPDATE
		 SET name = EXCLUDED.name, email = EXCLUDED.email, phone = EXCLUDED.phone`,
		tenant, c.ID, c.Name, c.Email, c.Phone)
	return err
}

func (p *PGContactSink) List(ctx context.Context, tenant string, limit int) ([]contacts.Contact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tenant == "" {
		return nil, errSinkRequired()
	}
	if limit <= 0 {
		return nil, errSinkBadLimit()
	}
	rows, err := p.s.pool.Query(ctx,
		`SELECT contact_id, name, email, phone FROM contacts
		 WHERE tenant = $1 ORDER BY contact_id LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []contacts.Contact
	for rows.Next() {
		var c contacts.Contact
		if err := rows.Scan(&c.ID, &c.Name, &c.Email, &c.Phone); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
