package pgstore

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/kernel/minirun"
)

// CursorStore is the Class C cursor implementation over the
// canonical adapter (same pool, same migrations as K4/K5/K6/K8).
type CursorStore struct {
	pool *pgxpool.Pool
}

// Cursors returns the cursor store over this handle.
func (s *Store) Cursors() *CursorStore { return &CursorStore{pool: s.pool} }

// Load implements minirun.CursorStore.
func (st *CursorStore) Load(ctx context.Context, k minirun.CursorKey) (minirun.Cursor, error) {
	var zero minirun.Cursor
	if err := k.Validate(); err != nil {
		return zero, err
	}
	var out minirun.Cursor
	err := st.pool.QueryRow(ctx,
		`SELECT "offset", status, report, version, items_digest FROM kernel_cursors
		 WHERE tenant = $1 AND namespace = $2 AND batch = $3`,
		k.Tenant, k.Namespace, k.Batch).Scan(&out.Offset, &out.Status, &out.Report, &out.Version, &out.ItemsDigest)
	if err != nil {
		if err == pgx.ErrNoRows {
			return zero, minirun.ErrNoCursor
		}
		return zero, err
	}
	return out, nil
}

// Save implements minirun.CursorStore as a conditional write:
// inserts at version 1 (expected 0 only — a nonzero expectation on a
// missing row is stale, never a silent fork); updates bump the
// version iff it matches AND the stored status is not terminal
// (completed AND canceled batches are immutable; cancel-requested
// rows refuse normal saves until the request settles). Plain Save
// never writes cancel states (cancellation moves exclusively through
// the lifecycle bundle, atomic with grant check + K6 close).
// Mismatches diagnose stale vs terminal (same contract as Memory).
func (st *CursorStore) Save(ctx context.Context, k minirun.CursorKey, c minirun.Cursor) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if c.Status == minirun.CursorCancelRequested || c.Status == minirun.CursorCanceled {
		return fmt.Errorf("kernel: cursor cancel states require the lifecycle bundle")
	}
	if c.Version == 0 {
		var version int64
		err := st.pool.QueryRow(ctx, `
INSERT INTO kernel_cursors AS c (tenant, namespace, batch, "offset", status, report, version, items_digest)
VALUES ($1, $2, $3, $4, $5, $6, 1, $7)
ON CONFLICT (tenant, namespace, batch) DO NOTHING
RETURNING version`,
			k.Tenant, k.Namespace, k.Batch, c.Offset, c.Status, c.Report, c.ItemsDigest).Scan(&version)
		if err != nil {
			if err != pgx.ErrNoRows {
				return err
			}
			return st.reconcileCursorMiss(ctx, k)
		}
		return nil
	}
	tag, err := st.pool.Exec(ctx, `
UPDATE kernel_cursors AS c
SET "offset" = $4, status = $5, report = $6, items_digest = $7,
    version = c.version + 1, updated_at = now()
WHERE c.tenant = $1 AND c.namespace = $2 AND c.batch = $3
  AND c.version = $8 AND c.status NOT IN ('completed', 'canceled', 'cancel_requested')`,
		k.Tenant, k.Namespace, k.Batch, c.Offset, c.Status, c.Report, c.ItemsDigest, c.Version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return st.reconcileCursorMiss(ctx, k)
	}
	return nil
}

// reconcileCursorMiss classifies a no-row save: missing rows are
// stale (strict — a nonzero expectation never forks a fresh chain),
// terminal rows (completed/canceled/requested) are terminal, live
// rows are stale.
func (st *CursorStore) reconcileCursorMiss(ctx context.Context, k minirun.CursorKey) error {
	cur, err := st.Load(ctx, k)
	if err != nil {
		if err == minirun.ErrNoCursor {
			return minirun.ErrStaleCursor
		}
		return err
	}
	switch cur.Status {
	case minirun.CursorCompleted, minirun.CursorCanceled, minirun.CursorCancelRequested:
		return minirun.ErrTerminalCursor
	default:
		return minirun.ErrStaleCursor
	}
}
