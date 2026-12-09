package durable

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore is the Neon/Postgres Store: the SAME conformance suite runs
// it owner-terminal (no fork, no weakened assertions). Every id-scoped
// statement carries its tenant predicate; cross-tenant reads fail
// ErrNotFound, never leak. Single-app databases carry no RLS — the
// predicate is the isolation boundary, proven by TenantIsolation.
//
// Lock order is fixed workflows → signals: ParkWait is the only
// method touching both, and it always locks the workflow row first.
// Signal consume uses SKIP LOCKED (concurrent consumers take distinct
// payloads; never block, never double-deliver).
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore opens the durable store over an application-database pool.
// The pool must already be migrated (MigrateUp, explicit host run).
func NewPGStore(pool *pgxpool.Pool) (*PGStore, error) {
	if pool == nil {
		return nil, fmt.Errorf("durable: pgstore pool required")
	}
	return &PGStore{pool: pool}, nil
}

// nonNil keeps NOT NULL bytea columns honest: pgx encodes a nil slice
// as NULL, which the schema rejects. Empty and nil read back equal.
func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

func statusStrings(from []Status) []string {
	out := make([]string, len(from))
	for i, s := range from {
		out[i] = string(s)
	}
	return out
}

// terminalSet is the absorbing set: statuses that accept no transitions.
var terminalSet = []Status{StatusCompleted, StatusFailed, StatusCanceled}

func (s *PGStore) CreateWorkflow(ctx context.Context, w Workflow) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO durable_workflows
  (tenant_id, id, kind, version, status, next_step, attempts, input, wait_chan, wait_timer)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		w.Tenant, w.ID, w.Kind, w.Version, string(w.Status),
		w.NextStep, w.Attempts, nonNil(w.Input), w.WaitChan, w.WaitTimer)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrExists
		}
		return fmt.Errorf("durable: pg create: %w", err)
	}
	return nil
}

const workflowColumns = `
  tenant_id, id, kind, version, status, next_step, attempts, fence_generation, input,
  wait_chan, wait_timer, created_at, updated_at`

func scanWorkflow(row pgx.Row) (Workflow, error) {
	var w Workflow
	var status string
	err := row.Scan(&w.Tenant, &w.ID, &w.Kind, &w.Version, &status,
		&w.NextStep, &w.Attempts, &w.Fence, &w.Input, &w.WaitChan, &w.WaitTimer,
		&w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Workflow{}, ErrNotFound
		}
		return Workflow{}, fmt.Errorf("durable: pg scan: %w", err)
	}
	w.Status = Status(status)
	return w, nil
}

func (s *PGStore) GetWorkflow(ctx context.Context, tenant, id string) (Workflow, error) {
	return scanWorkflow(s.pool.QueryRow(ctx,
		`SELECT `+workflowColumns+` FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
		tenant, id))
}

// classifyGuarded explains a fenced conditional UPDATE that matched no
// rows. Order mirrors MemoryStore exactly: missing, terminal, stale
// fence, then from-set miss. The re-read only classifies, never
// re-decides (a concurrent transition between the two must not flip
// the verdict).
func (s *PGStore) classifyGuarded(ctx context.Context, tenant, id string, fence int64) error {
	var status string
	var stored int64
	err := s.pool.QueryRow(ctx,
		`SELECT status, fence_generation FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
		tenant, id).Scan(&status, &stored)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("durable: pg classify: %w", err)
	}
	if Status(status).Terminal() {
		return ErrTerminal
	}
	if fence != FenceSupervisory && stored != fence {
		return ErrStaleTurn
	}
	return ErrBadTransition
}

func (s *PGStore) InstallFence(ctx context.Context, tenant, id string, gen int64) error {
	// Monotonic install: same generation reinstalls (idempotent
	// lost-response retry); older never overwrites newer. Concurrent
	// installers serialize on the row lock; READ COMMITTED re-checks
	// the predicate per version, so all converge on the max.
	tag, err := s.pool.Exec(ctx,
		`UPDATE durable_workflows SET fence_generation = $1, updated_at = now()
WHERE tenant_id = $2 AND id = $3 AND fence_generation <= $1`,
		gen, tenant, id)
	if err != nil {
		return fmt.Errorf("durable: pg fence: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var stored int64
		err := s.pool.QueryRow(ctx,
			`SELECT fence_generation FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
			tenant, id).Scan(&stored)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("durable: pg fence classify: %w", err)
		}
		// The fence only grows (monotonic installs + supervisory
		// bumps), so a present row after zero matched rows is
		// necessarily newer than gen.
		return ErrStaleTurn
	}
	return nil
}

func (s *PGStore) CompareAndSwapStatus(ctx context.Context, tenant, id string, fence int64, from []Status, to Status) error {
	// Terminal rows refuse ALL transitions (even from-set matches):
	// the absorbing guard mirrors MemoryStore exactly (live-found:
	// without it a CAS from [completed] succeeded on pg).
	var tag pgconn.CommandTag
	var err error
	if fence == FenceSupervisory {
		// Operator authority: skip the match, leave the fence alone.
		tag, err = s.pool.Exec(ctx, `
UPDATE durable_workflows SET status = $1, updated_at = now()
WHERE tenant_id = $2 AND id = $3 AND status = ANY($4) AND status <> ALL($5)`,
			string(to), tenant, id, statusStrings(from), statusStrings(terminalSet))
	} else {
		tag, err = s.pool.Exec(ctx, `
UPDATE durable_workflows SET status = $1, updated_at = now()
WHERE tenant_id = $2 AND id = $3 AND status = ANY($4) AND status <> ALL($5)
  AND fence_generation = $6`,
			string(to), tenant, id, statusStrings(from), statusStrings(terminalSet), fence)
	}
	if err != nil {
		return fmt.Errorf("durable: pg cas: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return s.classifyGuarded(ctx, tenant, id, fence)
	}
	return nil
}

func (s *PGStore) Checkpoint(ctx context.Context, tenant, id string, fence int64, next, expected int, status Status, step StepRecord) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("durable: pg checkpoint begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
UPDATE durable_workflows
SET next_step = $1, status = $2, wait_chan = '', wait_timer = NULL, updated_at = now()
WHERE tenant_id = $3 AND id = $4 AND status <> ALL($5)
  AND fence_generation = $6 AND next_step = $7`,
		next, string(status), tenant, id, statusStrings(terminalSet), fence, expected)
	if err != nil {
		return fmt.Errorf("durable: pg checkpoint: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var st string
		err := tx.QueryRow(ctx,
			`SELECT status FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
			tenant, id).Scan(&st)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("durable: pg checkpoint classify: %w", err)
		}
		if Status(st).Terminal() {
			return ErrTerminal
		}
		// Present + non-terminal after zero matched rows: fence or
		// pointer missed → stale view, back off and redeliver.
		return ErrStaleTurn
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO durable_steps
  (tenant_id, workflow_id, name, status, result, error, attempts, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (tenant_id, workflow_id, name) DO UPDATE SET
  status = EXCLUDED.status, result = EXCLUDED.result, error = EXCLUDED.error,
  attempts = EXCLUDED.attempts, updated_at = now()`,
		tenant, id, step.Name, step.Status, nonNil(step.Result),
		step.Error, step.Attempts); err != nil {
		return fmt.Errorf("durable: pg checkpoint step: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("durable: pg checkpoint commit: %w", err)
	}
	return nil
}

func (s *PGStore) IncrementAttempts(ctx context.Context, tenant, id string, fence int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
UPDATE durable_workflows SET attempts = attempts + 1, updated_at = now()
WHERE tenant_id = $1 AND id = $2 AND fence_generation = $3 RETURNING attempts`,
		tenant, id, fence).Scan(&n)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Missing row vs fence mismatch: classify like CAS (no
			// from-set here, so non-terminal present means stale).
			var stored int64
			cerr := s.pool.QueryRow(ctx,
				`SELECT fence_generation FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
				tenant, id).Scan(&stored)
			if cerr != nil {
				if errors.Is(cerr, pgx.ErrNoRows) {
					return 0, ErrNotFound
				}
				return 0, fmt.Errorf("durable: pg attempts classify: %w", cerr)
			}
			return 0, ErrStaleTurn
		}
		return 0, fmt.Errorf("durable: pg attempts: %w", err)
	}
	return n, nil
}

// LastConsumedSignal implements Store: latest consumed payload on
// channel with its consume-time pointer (id order = consume order:
// consume takes the oldest id, so the greatest consumed id is latest).
func (s *PGStore) LastConsumedSignal(ctx context.Context, tenant, id, channel string) ([]byte, int, bool, error) {
	var one int
	err := s.pool.QueryRow(ctx,
		`SELECT 1 FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
		tenant, id).Scan(&one)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, 0, false, ErrNotFound
		}
		return nil, 0, false, fmt.Errorf("durable: pg lastconsumed check: %w", err)
	}
	var payload []byte
	var step int
	err = s.pool.QueryRow(ctx, `
SELECT payload, consumed_at_step FROM durable_signals
WHERE tenant_id = $1 AND workflow_id = $2 AND channel = $3 AND consumed
ORDER BY id DESC LIMIT 1`, tenant, id, channel).Scan(&payload, &step)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, 0, false, nil
		}
		return nil, 0, false, fmt.Errorf("durable: pg lastconsumed: %w", err)
	}
	return payload, step, true, nil
}

func (s *PGStore) InsertSignal(ctx context.Context, tenant string, rec SignalRecord) error {
	return insertSignal(ctx, s.pool, tenant, rec)
}

// InsertSignalTx records a signal inside an existing transaction
// (atomic composition, e.g. an approval decision + its wake signal
// in one commit). The caller owns begin/commit/rollback.
func InsertSignalTx(ctx context.Context, tx pgx.Tx, tenant string, rec SignalRecord) error {
	if tx == nil {
		return fmt.Errorf("durable: tx required")
	}
	return insertSignal(ctx, tx, tenant, rec)
}

// querier is the minimal surface shared by *pgxpool.Pool and pgx.Tx,
// so pool operations and tx-scoped compositions run identical SQL.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func insertSignal(ctx context.Context, q querier, tenant string, rec SignalRecord) error {
	// Existence is monotonic (workflows are never deleted), so a
	// pre-check without a lock is exact, not racy. Inside a tx the
	// check sees the tx's own writes (same-tx workflow creation).
	var one int
	err := q.QueryRow(ctx,
		`SELECT 1 FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
		tenant, rec.WorkflowID).Scan(&one)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("durable: pg signal check: %w", err)
	}
	if _, err := q.Exec(ctx, `
INSERT INTO durable_signals (tenant_id, workflow_id, channel, payload)
VALUES ($1, $2, $3, $4)`,
		tenant, rec.WorkflowID, rec.Channel, nonNil(rec.Payload)); err != nil {
		return fmt.Errorf("durable: pg signal insert: %w", err)
	}
	return nil
}

func (s *PGStore) ParkWait(ctx context.Context, tenant, id string, fence int64, channel string, timerAt *time.Time) ([]byte, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("durable: pg park begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Workflows first (lock order), database time piggybacked: timer
	// due-ness evaluates against database time, never caller clocks.
	// next_step rides along: consume records the pointer (RTD6).
	// The row lock makes the fence check below atomic with every
	// write in this transaction: a stale turn can neither consume
	// nor park.
	var status, waitChan string
	var stored *time.Time
	var dbNow time.Time
	var nextStep int
	var fenceGen int64
	err = tx.QueryRow(ctx, `
SELECT status, wait_chan, wait_timer, now(), next_step, fence_generation FROM durable_workflows
WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, tenant, id,
	).Scan(&status, &waitChan, &stored, &dbNow, &nextStep, &fenceGen)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, ErrNotFound
		}
		return nil, false, fmt.Errorf("durable: pg park lock: %w", err)
	}
	if Status(status).Terminal() {
		return nil, false, ErrTerminal
	}
	if fenceGen != fence {
		return nil, false, ErrStaleTurn
	}
	clearWait := func() error {
		_, err := tx.Exec(ctx, `
UPDATE durable_workflows SET wait_chan = '', wait_timer = NULL, updated_at = now()
WHERE tenant_id = $1 AND id = $2`, tenant, id)
		return err
	}
	if channel != "" {
		var sigID int64
		var payload []byte
		err := tx.QueryRow(ctx, `
SELECT id, payload FROM durable_signals
WHERE tenant_id = $1 AND workflow_id = $2 AND channel = $3 AND NOT consumed
ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`,
			tenant, id, channel).Scan(&sigID, &payload)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, false, fmt.Errorf("durable: pg park consume: %w", err)
		}
		if err == nil {
			if _, err := tx.Exec(ctx,
				`UPDATE durable_signals SET consumed = true, consumed_at_step = $1 WHERE id = $2`,
				nextStep, sigID); err != nil {
				return nil, false, fmt.Errorf("durable: pg park mark: %w", err)
			}
			if err := clearWait(); err != nil {
				return nil, false, fmt.Errorf("durable: pg park clear: %w", err)
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, false, fmt.Errorf("durable: pg park commit: %w", err)
			}
			return payload, true, nil
		}
		if _, err := tx.Exec(ctx, `
UPDATE durable_workflows SET status = 'waiting', wait_chan = $1, wait_timer = NULL, updated_at = now()
WHERE tenant_id = $2 AND id = $3`, channel, tenant, id); err != nil {
			return nil, false, fmt.Errorf("durable: pg park channel: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, false, fmt.Errorf("durable: pg park commit: %w", err)
		}
		return nil, false, nil
	}
	if timerAt != nil {
		// Truncate in Go before comparing or storing: pg timestamptz
		// rounds sub-microsecond input, but the contract is truncate
		// (mirror Memory exactly; never rounded).
		tr := timerAt.Truncate(time.Microsecond)
		timerAt = &tr
		// Stored deadline wins (see Store.ParkWait): relative sleeps
		// fire on the first deadline; spurious wakes never extend.
		// Arrival is non-destructive (F-minor-3): Checkpoint clears.
		if !timerAt.After(dbNow) || (stored != nil && !stored.After(dbNow)) {
			if err := tx.Commit(ctx); err != nil {
				return nil, false, fmt.Errorf("durable: pg park commit: %w", err)
			}
			return nil, true, nil
		}
		if _, err := tx.Exec(ctx, `
UPDATE durable_workflows
SET status = 'waiting', wait_chan = '', wait_timer = COALESCE(wait_timer, $1), updated_at = now()
WHERE tenant_id = $2 AND id = $3`, timerAt, tenant, id); err != nil {
			return nil, false, fmt.Errorf("durable: pg park timer: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, false, fmt.Errorf("durable: pg park commit: %w", err)
		}
		return nil, false, nil
	}
	if _, err := tx.Exec(ctx, `
UPDATE durable_workflows SET status = 'waiting', wait_chan = '', wait_timer = NULL, updated_at = now()
WHERE tenant_id = $1 AND id = $2`, tenant, id); err != nil {
		return nil, false, fmt.Errorf("durable: pg park blank: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("durable: pg park commit: %w", err)
	}
	return nil, false, nil
}

func (s *PGStore) DueWakeups(ctx context.Context, now time.Time, grace time.Duration, limit int) ([]Workflow, error) {
	if limit <= 0 {
		return nil, errors.New("durable: limit must be positive")
	}
	// The sweep instant is caller-provided (interface contract), so the
	// stale-signal cutoff derives from it in Go, not in SQL.
	sigCutoff := now.Add(-grace)
	rows, err := s.pool.Query(ctx, `
SELECT `+workflowColumns+` FROM durable_workflows w
WHERE w.status = 'waiting'
  AND (w.wait_timer <= $1 OR EXISTS (
    SELECT 1 FROM durable_signals s
    WHERE s.tenant_id = w.tenant_id AND s.workflow_id = w.id
      AND NOT s.consumed AND s.created_at <= $2))
ORDER BY w.wait_timer NULLS LAST, w.id ASC
LIMIT $3`, now, sigCutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("durable: pg due: %w", err)
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("durable: pg due rows: %w", err)
	}
	return out, nil
}

func (s *PGStore) StuckWorkflows(ctx context.Context, olderThan time.Time, limit int) ([]Workflow, error) {
	if limit <= 0 {
		return nil, errors.New("durable: limit must be positive")
	}
	rows, err := s.pool.Query(ctx, `
SELECT `+workflowColumns+` FROM durable_workflows
WHERE status = 'running' AND updated_at < $1
ORDER BY updated_at ASC, id ASC
LIMIT $2`, olderThan, limit)
	if err != nil {
		return nil, fmt.Errorf("durable: pg stuck: %w", err)
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("durable: pg stuck rows: %w", err)
	}
	return out, nil
}

func (s *PGStore) AdoptVersion(ctx context.Context, tenant, id, version string) error {
	tag, err := s.pool.Exec(ctx, `
UPDATE durable_workflows SET version = $1, status = 'pending', updated_at = now()
WHERE tenant_id = $2 AND id = $3 AND status = 'held'`,
		version, tenant, id)
	if err != nil {
		return fmt.Errorf("durable: pg adopt: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var status string
		err := s.pool.QueryRow(ctx,
			`SELECT status FROM durable_workflows WHERE tenant_id = $1 AND id = $2`,
			tenant, id).Scan(&status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("durable: pg adopt classify: %w", err)
		}
		return ErrBadTransition
	}
	return nil
}

func (s *PGStore) ListSteps(ctx context.Context, tenant, id string) ([]StepRecord, error) {
	rows, err := s.pool.Query(ctx, `
SELECT workflow_id, name, status, result, error, attempts, updated_at
FROM durable_steps WHERE tenant_id = $1 AND workflow_id = $2 ORDER BY name`,
		tenant, id)
	if err != nil {
		return nil, fmt.Errorf("durable: pg steps: %w", err)
	}
	defer rows.Close()
	var out []StepRecord
	for rows.Next() {
		var rec StepRecord
		if err := rows.Scan(&rec.WorkflowID, &rec.Name, &rec.Status,
			&rec.Result, &rec.Error, &rec.Attempts, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("durable: pg steps scan: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("durable: pg steps rows: %w", err)
	}
	return out, nil
}

// Compile-time seam: PGStore must satisfy Store exactly (the live
// conformance suite binds behavior; this binds the signature).
var _ Store = (*PGStore)(nil)
