package approval

import (
	"context"
	"fmt"

	"github.com/PithomLabs/miniapp-studio/t1/approvals"
	"github.com/PithomLabs/miniapp-studio/t1/durable"
	"github.com/jackc/pgx/v5/pgxpool"
)

// memoryCommitter sequences Decide then Signal (hermetic tests and
// dev). A crash between the two is possible here by nature —
// Memory stores are not crash-safe — which is exactly why the
// fault-injection doubles wrap this path and production uses
// pgCommitter.
type memoryCommitter struct {
	appr approvals.Store
	rt   *durable.Runtime
}

func (c *memoryCommitter) Commit(ctx context.Context, tenant, approvalID, by string, approved bool, note string, wfID, channel string, payload []byte) error {
	if _, err := c.appr.Decide(ctx, approvalID, by, approved, note); err != nil {
		return err
	}
	return c.rt.Signal(ctx, tenant, wfID, channel, payload)
}

func (c *memoryCommitter) EnsureSignal(ctx context.Context, tenant, wfID, channel string, payload []byte) error {
	return c.rt.Signal(ctx, tenant, wfID, channel, payload)
}

// pgCommitter commits the decision and its wake signal in ONE
// Miniapp-database transaction: both durably exist or neither
// does, so a committed decision can never orphan its workflow.
// Requires the approvals + durable tables on the same pool.
type pgCommitter struct {
	pool *pgxpool.Pool
}

// NewPGCommitter builds the production committer (nil pool fails).
func NewPGCommitter(pool *pgxpool.Pool) (*pgCommitter, error) {
	if pool == nil {
		return nil, fmt.Errorf("approval: committer pool required")
	}
	return &pgCommitter{pool: pool}, nil
}

func (c *pgCommitter) Commit(ctx context.Context, tenant, approvalID, by string, approved bool, note string, wfID, channel string, payload []byte) error {
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("approval: commit begin: %w", err)
	}
	if _, err := approvals.DecideTx(ctx, tx, approvalID, by, approved, note); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	if err := durable.InsertSignalTx(ctx, tx, tenant, durable.SignalRecord{
		WorkflowID: wfID, Channel: channel, Payload: payload,
	}); err != nil {
		_ = tx.Rollback(ctx)
		return fmt.Errorf("approval: commit signal: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("approval: commit: %w", err)
	}
	return nil
}

func (c *pgCommitter) EnsureSignal(ctx context.Context, tenant, wfID, channel string, payload []byte) error {
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("approval: ensure begin: %w", err)
	}
	if err := durable.InsertSignalTx(ctx, tx, tenant, durable.SignalRecord{
		WorkflowID: wfID, Channel: channel, Payload: payload,
	}); err != nil {
		_ = tx.Rollback(ctx)
		return fmt.Errorf("approval: ensure signal: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("approval: ensure commit: %w", err)
	}
	return nil
}
