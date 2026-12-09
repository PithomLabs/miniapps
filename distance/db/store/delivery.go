package store

import (
	"context"
	"errors"
	"time"
)

// Notification is outbound delivery + reconciliation state.
type Notification struct {
	ID          string
	TenantID    string
	Dest        string
	BodyDigest  string
	Status      string
	ProviderRef string
	Attempts    int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Ledger scopes (A-13).
const (
	LedgerRun          = "run"
	LedgerConversation = "conversation"
	LedgerTenant       = "tenant"
)

// BudgetLedger is one A-13 optimistic-concurrency budget row. Money in
// minor units; Window scopes tenant ledgers (empty for run/conversation
// scopes). Reads are by ID; debits go through Debit (OCC, never
// check-then-act).
type BudgetLedger struct {
	ID         string
	TenantID   string
	ScopeType  string
	ScopeID    string
	Window     string
	SpentMinor int64
	CapMinor   int64
	Version    int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateNotification queues one outbound delivery (explicit ID).
func (s *Store) CreateNotification(ctx context.Context, tenantID, id, dest, bodyDigest string) (*Notification, error) {
	n := &Notification{ID: id, TenantID: tenantID, Dest: dest,
		BodyDigest: bodyDigest, Status: "queued"}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO notifications
		(id, tenant_id, dest, body_digest, status, provider_ref, attempts,
		 created_at, updated_at)
		SELECT $1, $2, $3, $4, 'queued', '', 0, $5, $5 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, dest, bodyDigest, now).Scan(&n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return n, nil
}

// CreateLedger opens one budget ledger (explicit ID). Scope rows are
// unique per (scope_type, scope_id, window).
func (s *Store) CreateLedger(ctx context.Context, tenantID, id, scopeType, scopeID, window string, capMinor int64) (*BudgetLedger, error) {
	l := &BudgetLedger{ID: id, TenantID: tenantID, ScopeType: scopeType,
		ScopeID: scopeID, Window: window, CapMinor: capMinor, Version: 1}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO budget_ledgers
		(id, tenant_id, scope_type, scope_id, "window", spent_minor,
		 cap_minor, version, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, 0, $6, 1, $7, $7 WHERE EXISTS
		(SELECT 1 FROM tenants WHERE id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, scopeType, scopeID, window, capMinor, now).Scan(
		&l.CreatedAt, &l.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return l, nil
}

// GetLedger reads one ledger; cross-tenant is NotFound.
func (s *Store) GetLedger(ctx context.Context, tenantID, id string) (*BudgetLedger, error) {
	l := &BudgetLedger{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, scope_type, scope_id,
		"window", spent_minor, cap_minor, version, created_at, updated_at
		FROM budget_ledgers WHERE id = $1 AND tenant_id = $2`,
		id, tenantID).Scan(
		&l.ID, &l.TenantID, &l.ScopeType, &l.ScopeID, &l.Window,
		&l.SpentMinor, &l.CapMinor, &l.Version, &l.CreatedAt, &l.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return l, nil
}

// Debit conditionally spends cost minor units: one UPDATE matching the
// expected version AND the cap (A-13 OCC). Returns the new (spent,
// version). A version mismatch returns (0, 0, nil) with ok=false so
// the caller retries; a would-be overdraft returns ErrBudgetExhausted.
// Cross-tenant is NotFound. Never overdrafts, never check-then-act.
func (s *Store) Debit(ctx context.Context, tenantID, id string, expectedVersion int, costMinor int64) (spent int64, version int, ok bool, err error) {
	if costMinor < 0 {
		return 0, 0, false, errors.New("store: negative debit (credits are not a P3 API)")
	}
	now := nowUTC()
	err = s.db.QueryRow(ctx, `UPDATE budget_ledgers
		SET spent_minor = spent_minor + $1, version = version + 1,
			updated_at = $2
		WHERE id = $3 AND tenant_id = $4 AND version = $5
		AND spent_minor + $1 <= cap_minor
		RETURNING spent_minor, version`,
		costMinor, now, id, tenantID, expectedVersion).Scan(&spent, &version)
	if err == nil {
		return spent, version, true, nil
	}
	if !isNoRows(err) {
		return 0, 0, false, err
	}
	// Zero rows: tenant miss, version race, or overdraft. Distinguish
	// with one scoped read (the read can only disagree if a concurrent
	// debit landed between, which still classifies correctly: either
	// the version moved (retry) or the cap is hit (exhausted)).
	l, gerr := s.GetLedger(ctx, tenantID, id)
	if gerr != nil {
		return 0, 0, false, gerr
	}
	if l.Version != expectedVersion {
		return 0, 0, false, nil
	}
	return 0, 0, false, ErrBudgetExhausted
}
