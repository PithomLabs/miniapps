package pgxadapt

// pgx onto sdk.Queryer/TransactionDB (shared by every executor
// needing tx-scoped handles: execa, execb, execd. pgx.Tx.Query
// returns pgx.Rows (concrete), so a converting adapter is required
// — Go structural satisfaction needs identical signatures. The
// adapter is EXHAUSTIVELY thin: no policy, no retries, no SQL.

import (
	"context"

	"github.com/jackc/pgx/v5"

	sdk "github.com/PithomLabs/miniapp-studio/sdk"
)

// Tx wraps one pgx.Tx as the sdk narrow interfaces.
type Tx struct {
	Inner pgx.Tx
}

var (
	_ sdk.Queryer       = (*Tx)(nil)
	_ sdk.ReadOnlyDB    = (*Tx)(nil)
	_ sdk.TransactionDB = (*Tx)(nil)
)

// New wraps tx (nil rejected — fail closed).
func New(tx pgx.Tx) *Tx {
	if tx == nil {
		panic("pgxadapt: nil tx")
	}
	return &Tx{Inner: tx}
}

func (a *Tx) Query(ctx context.Context, sql string, args ...any) (sdk.Rows, error) {
	rows, err := a.Inner.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return &rowsAdapter{rows: rows}, nil
}

func (a *Tx) QueryRow(ctx context.Context, sql string, args ...any) sdk.Row {
	return &rowAdapter{row: a.Inner.QueryRow(ctx, sql, args...)}
}

func (a *Tx) Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	tag, err := a.Inner.Exec(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// UnwrapTx exposes the underlying pgx.Tx for same-transaction
// continuations (Start). Foreign Queryer implementations fail
// the type assertion and refuse — fail-closed.
func (a *Tx) UnwrapTx() pgx.Tx { return a.Inner }

// rowsAdapter converts pgx.Rows to sdk.Rows.
type rowsAdapter struct {
	rows pgx.Rows
}

var _ sdk.Rows = (*rowsAdapter)(nil)

func (r *rowsAdapter) Close()              { r.rows.Close() }
func (r *rowsAdapter) Err() error          { return r.rows.Err() }
func (r *rowsAdapter) Next() bool          { return r.rows.Next() }
func (r *rowsAdapter) Scan(d ...any) error { return r.rows.Scan(d...) }

// rowAdapter converts pgx.Row to sdk.Row.
type rowAdapter struct {
	row pgx.Row
}

var _ sdk.Row = (*rowAdapter)(nil)

func (r *rowAdapter) Scan(d ...any) error { return r.row.Scan(d...) }
