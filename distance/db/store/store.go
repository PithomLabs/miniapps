package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned for missing rows AND cross-tenant access:
// callers cannot distinguish "no such row" from "not your tenant".
var ErrNotFound = errors.New("store: not found")

// ErrAlreadyExists is returned when a create collides on a natural or
// idempotency key. Callers needing the winner row re-read by key.
var ErrAlreadyExists = errors.New("store: already exists")

// ErrImmutable is returned when mutating a digest-pinned row that is
// already referenced (knowledge packs, policy bundles).
var ErrImmutable = errors.New("store: pinned row is immutable")

// ErrBudgetExhausted is returned when an OCC debit would overdraft.
var ErrBudgetExhausted = errors.New("store: budget exhausted")

// ErrClosed is returned when writing to a closed conversation: the
// archive is sealed (A-10 "read-only thereafter"). Dedup claims and
// tool-call outcome recording are exempt (convergence + audit must
// never be blocked); see ClaimInbox and CompleteToolCall.
var ErrClosed = errors.New("store: conversation is closed")

// ErrConflict is returned when a locked row changed unexpectedly
// (defense-in-depth: unreachable under FOR UPDATE, fail-closed anyway).
var ErrConflict = errors.New("store: concurrent modification")

// DBTX is the pgx surface stores need; satisfied by *pgxpool.Pool and
// pgx.Tx so every repository runs inside or outside a transaction.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store is the repository root. Use WithTx for multi-statement atomic
// units; all repositories share the handle.
type Store struct{ db DBTX }

// New opens a Store on a pool.
func New(pool *pgxpool.Pool) *Store { return &Store{db: pool} }

// WithTx returns a Store bound to tx.
func (s *Store) WithTx(tx pgx.Tx) *Store { return &Store{db: tx} }

// NewID mints an A-12-shaped row ID: <prefix>_<32 lowercase hex>
// from crypto/rand. Deterministic callers (seed, tests) pass explicit
// IDs instead and never call this.
func NewID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

func mustID(prefix string) string {
	id, err := NewID(prefix)
	if err != nil {
		panic("store: entropy failure: " + err.Error())
	}
	return id
}

// isUnique maps a Postgres unique violation (23505) to true.
func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// nowUTC stamps audit columns explicitly (UTC, no local-time leak).
func nowUTC() time.Time { return time.Now().UTC() }
