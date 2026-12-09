package approvals

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore is the durable Store over an application-database pool.
// All time reads use DATABASE time (now()): every process shares
// one clock domain, so expiry settles identically everywhere. The
// pool must already be migrated (MigrateUp, explicit host run).
type PGStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PGStore)(nil)

// NewPGStore opens the durable store over pool.
func NewPGStore(pool *pgxpool.Pool) (*PGStore, error) {
	if pool == nil {
		return nil, fmt.Errorf("approvals: pgstore pool required")
	}
	return &PGStore{pool: pool}, nil
}

// querier is the minimal surface shared by *pgxpool.Pool and pgx.Tx,
// so pool operations and tx-scoped compositions run identical SQL.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

const requestColumns = `id, tenant, subject_kind, subject_id, asked_by,
	reason, state, decided_by, note, created_at, expires_at, decided_at`

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	var state string
	var expiresAt, decidedAt *time.Time
	err := row.Scan(&r.ID, &r.Tenant, &r.SubjectKind, &r.SubjectID,
		&r.AskedBy, &r.Reason, &state, &r.DecidedBy, &r.Note,
		&r.CreatedAt, &expiresAt, &decidedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Request{}, ErrNotFound
		}
		return Request{}, err
	}
	r.State = State(state)
	if expiresAt != nil {
		r.ExpiresAt = *expiresAt
	}
	if decidedAt != nil {
		r.DecidedAt = *decidedAt
	}
	return r, nil
}

func validateNew(in NewRequest) error {
	if in.Tenant == "" || in.SubjectKind == "" || in.SubjectID == "" || in.AskedBy == "" {
		return errors.New("approvals: tenant, subject, and asker required")
	}
	if in.TTL < 0 {
		return errors.New("approvals: negative TTL")
	}
	return nil
}

func (s *PGStore) Submit(ctx context.Context, in NewRequest) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	if err := validateNew(in); err != nil {
		return Request{}, err
	}
	id, err := newID()
	if err != nil {
		return Request{}, err
	}
	var expiresExpr string
	var args []any
	if in.TTL > 0 {
		expiresExpr = `now() + make_interval(secs => $7)`
		args = []any{id, in.Tenant, in.SubjectKind, in.SubjectID, in.AskedBy, in.Reason, in.TTL.Seconds()}
	} else {
		expiresExpr = `NULL`
		args = []any{id, in.Tenant, in.SubjectKind, in.SubjectID, in.AskedBy, in.Reason}
	}
	row := s.pool.QueryRow(ctx, `
INSERT INTO approvals_requests (id, tenant, subject_kind, subject_id, asked_by, reason, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, `+expiresExpr+`)
RETURNING `+requestColumns, args...)
	r, err := scanRequest(row)
	if err != nil {
		return Request{}, fmt.Errorf("approvals: pg submit: %w", err)
	}
	return r, nil
}

// settle transitions a lapsed pending row to expired. Idempotent and
// monotonic: concurrent settlers converge on the same terminal state.
func settle(ctx context.Context, q querier, id string) error {
	_, err := q.Exec(ctx, `
UPDATE approvals_requests SET state = 'expired'
WHERE id = $1 AND state = 'pending'
  AND expires_at IS NOT NULL AND expires_at <= now()`, id)
	return err
}

func getSettled(ctx context.Context, q querier, id string) (Request, error) {
	if err := settle(ctx, q, id); err != nil {
		return Request{}, fmt.Errorf("approvals: pg settle: %w", err)
	}
	r, err := scanRequest(q.QueryRow(ctx,
		`SELECT `+requestColumns+` FROM approvals_requests WHERE id = $1`, id))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Request{}, ErrNotFound
		}
		return Request{}, fmt.Errorf("approvals: pg get: %w", err)
	}
	return r, nil
}

func (s *PGStore) Get(ctx context.Context, id string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	return getSettled(ctx, s.pool, id)
}

// decideLocked transitions one pending row. Single statement: exactly
// one concurrent decider wins; losers observe the terminal state.
func decideLocked(ctx context.Context, q querier, id, by string, approved bool, note string) (Request, error) {
	if by == "" {
		return Request{}, errors.New("approvals: decider required")
	}
	state := StateDenied
	if approved {
		state = StateApproved
	}
	r, err := scanRequest(q.QueryRow(ctx, `
UPDATE approvals_requests
SET state = $2, decided_by = $3, note = $4, decided_at = now()
WHERE id = $1 AND state = 'pending'
  AND (expires_at IS NULL OR expires_at > now())
RETURNING `+requestColumns, id, string(state), by, note))
	if err == nil {
		return r, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Request{}, fmt.Errorf("approvals: pg decide: %w", err)
	}
	// Lost race or terminal: report the authoritative reason.
	cur, gerr := getSettled(ctx, q, id)
	if gerr != nil {
		return Request{}, gerr // ErrNotFound propagates
	}
	if cur.State == StateExpired {
		return Request{}, ErrExpired
	}
	return Request{}, ErrTerminal
}

func (s *PGStore) Decide(ctx context.Context, id, by string, approved bool, note string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	return decideLocked(ctx, s.pool, id, by, approved, note)
}

// DecideTx runs Decide inside an existing transaction (atomic
// composition, e.g. decision + durable signal in one commit).
// The caller owns begin/commit/rollback.
func DecideTx(ctx context.Context, tx pgx.Tx, id, by string, approved bool, note string) (Request, error) {
	if tx == nil {
		return Request{}, errors.New("approvals: tx required")
	}
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	return decideLocked(ctx, tx, id, by, approved, note)
}

func (s *PGStore) Cancel(ctx context.Context, id, by string) (Request, error) {
	if err := ctx.Err(); err != nil {
		return Request{}, err
	}
	if by == "" {
		return Request{}, errors.New("approvals: canceller required")
	}
	r, err := scanRequest(s.pool.QueryRow(ctx, `
UPDATE approvals_requests
SET state = 'canceled', decided_by = $2, decided_at = now()
WHERE id = $1 AND state = 'pending'
  AND (expires_at IS NULL OR expires_at > now())
RETURNING `+requestColumns, id, by))
	if err == nil {
		return r, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Request{}, fmt.Errorf("approvals: pg cancel: %w", err)
	}
	cur, gerr := getSettled(ctx, s.pool, id)
	if gerr != nil {
		return Request{}, gerr
	}
	if cur.State == StateExpired {
		return Request{}, ErrExpired
	}
	return Request{}, ErrTerminal
}

// waitPollInterval paces PG Wait polling. No LISTEN/NOTIFY in
// v0.1.0: polling is restart-safe and correct; push is an
// optimization with delivery-loss failure modes of its own.
const waitPollInterval = 100 * time.Millisecond

// Wait polls until the request leaves pending or ctx ends. Terminal
// states return immediately (no polling past a decision).
func (s *PGStore) Wait(ctx context.Context, id string) (Request, error) {
	for {
		r, err := getSettled(ctx, s.pool, id)
		if err != nil {
			return Request{}, err
		}
		if r.State != StatePending {
			return r, nil
		}
		select {
		case <-ctx.Done():
			return Request{}, ctx.Err()
		case <-time.After(waitPollInterval):
		}
	}
}
