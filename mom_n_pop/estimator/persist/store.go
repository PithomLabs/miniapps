package persist

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	pricing "github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.up.sql
var migrationFS embed.FS

// Store is the Miniapp-owned Postgres boundary. Single-tx submits,
// per-tenant idempotency keys, gap-free yearly estimate numbers, and
// an append-only event log. No UPDATE or DELETE on domain rows.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the Miniapp-owned database. dsn comes from the
// environment and is never logged.
func Open(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// Pool exposes the underlying pool for T1 adapters that need it
// (durable PGStore, River runner). It shares the Store's lifetime;
// callers must not close it.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// migrateLockKey serializes estimator first boot: first 8 bytes of
// sha256("mom-pop-miniapps/estimator/migrate/v1") as big-endian
// int64. Frozen forever — every replica contends on the same key.
const migrateLockKey int64 = -6891952950499515327

// Migrate applies pending Miniapp-owned migrations in filename order.
// Idempotent; safe to run on every boot, safe for concurrent boot
// (single-flights on an advisory lock).
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("migrate acquire: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return fmt.Errorf("migrate lock: %w", err)
	}
	defer func() {
		// The lock MUST release: pooled sessions outlive this call.
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrateLockKey)
	}()
	if _, err := conn.Exec(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY)`); err != nil {
		return fmt.Errorf("migrate: version table: %w", err)
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("migrate: read embedded: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		var applied bool
		if err := s.pool.QueryRow(ctx,
			`SELECT true FROM schema_migrations WHERE version = $1`, name).Scan(&applied); err == nil && applied {
			continue
		}
		sql, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("migrate: read %s: %w", name, err)
		}
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("migrate: begin: %w", err)
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migrate: apply %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migrate: record %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("migrate: commit %s: %w", name, err)
		}
	}
	return nil
}

// faultSleep reads the test-only mid-transaction sleep hook
// (ESTIMATOR_FAULT_SLEEP_MS). Zero unless explicitly set.
func faultSleep() time.Duration {
	var ms int
	_, _ = fmt.Sscanf(os.Getenv("ESTIMATOR_FAULT_SLEEP_MS"), "%d", &ms)
	if ms <= 0 {
		return 0
	}
	if ms > 60000 {
		ms = 60000
	}
	return time.Duration(ms) * time.Millisecond
}

// Submission is one durable pricing job.
type Submission struct {
	Tenant         string
	IdempotencyKey string
	Request        pricing.PriceRequest
	Raw            json.RawMessage
}

// Outcome is the persisted estimate.
type Outcome struct {
	EstimateID  string             `json:"estimate_id"`
	Number      string             `json:"number"`
	Lines       []pricing.LineItem `json:"lines"`
	Subtotal    int64              `json:"subtotal_cents"`
	Total       int64              `json:"total_cents"`
	RangeLow    int64              `json:"range_low_cents"`
	RangeHigh   int64              `json:"range_high_cents"`
	Confidence  string             `json:"confidence"`
	Assumptions []string           `json:"assumptions"`
	ValidDays   int                `json:"valid_days"`
	Draft       bool               `json:"draft"`
	Duplicate   bool               `json:"duplicate"`
}

// Submit prices one request and records it atomically: estimate +
// counter bump + events commit in a single transaction, or nothing
// persists. Pricing runs BEFORE any SQL, so business errors never
// touch the database. A repeated key returns the original outcome.
func (s *Store) Submit(ctx context.Context, sub Submission, card pricing.RateCard, actor string, now time.Time) (Outcome, error) {
	var zero Outcome
	if sub.Tenant == "" || sub.IdempotencyKey == "" {
		return zero, fmt.Errorf("tenant and idempotency key required")
	}
	if len(sub.IdempotencyKey) > 128 {
		return zero, fmt.Errorf("idempotency key too long")
	}
	priced, err := pricing.Price(sub.Request, card)
	if err != nil {
		return zero, err
	}
	id, err := randomHex(16)
	if err != nil {
		return zero, err
	}
	reqJSON, _ := json.Marshal(sub.Request)
	linesJSON, _ := json.Marshal(priced.Lines)
	assumeJSON, _ := json.Marshal(priced.Assumptions)
	sleep := faultSleep()

	var outcome Outcome
	var inserted bool
	err = withTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Fast path: a committed duplicate returns without
		// consuming an estimate number.
		var dupID string
		if err := tx.QueryRow(ctx,
			`SELECT id FROM estimates WHERE tenant = $1 AND idempotency_key = $2`,
			sub.Tenant, sub.IdempotencyKey).Scan(&dupID); err == nil {
			return errDuplicate
		}
		var n int
		err := tx.QueryRow(ctx, `
INSERT INTO estimate_counters AS c (tenant, year, last_n)
VALUES ($1, $2, 1)
ON CONFLICT (tenant, year) DO UPDATE SET last_n = c.last_n + 1
RETURNING last_n`, sub.Tenant, now.Year()).Scan(&n)
		if err != nil {
			return err
		}
		number := fmt.Sprintf("%s-%d-%04d", card.NumberPrefix, now.Year(), n)
		var existingID string
		err = tx.QueryRow(ctx, `
INSERT INTO estimates AS e
  (id, tenant, idempotency_key, number, address, property_type, premium,
   request, lines, subtotal_cents, total_cents, range_low_cents,
   range_high_cents, confidence, assumptions, valid_days, draft)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, true)
ON CONFLICT (tenant, idempotency_key) DO NOTHING
RETURNING id`,
			id, sub.Tenant, sub.IdempotencyKey, number, sub.Request.Address,
			sub.Request.Type, sub.Request.Premium, reqJSON, linesJSON,
			priced.Subtotal, priced.Total, priced.RangeLow, priced.RangeHigh,
			priced.Confidence, assumeJSON, card.ValidDays,
		).Scan(&existingID)
		if err != nil {
			return errDuplicate // lost the insert race: roll back, read winner
		}
		inserted = true
		if sleep > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(sleep):
			}
		}
		details, _ := json.Marshal(map[string]any{"number": number, "total_cents": priced.Total})
		if _, err := tx.Exec(ctx,
			`INSERT INTO events (estimate_id, action, actor, details) VALUES ($1, 'estimate.drafted', $2, $3)`,
			existingID, actor, details); err != nil {
			return err
		}
		outcome = Outcome{EstimateID: existingID, Number: number, Lines: priced.Lines,
			Subtotal: priced.Subtotal, Total: priced.Total, RangeLow: priced.RangeLow,
			RangeHigh: priced.RangeHigh, Confidence: priced.Confidence,
			Assumptions: priced.Assumptions, ValidDays: card.ValidDays, Draft: true}
		return nil
	})
	if err != nil {
		if errors.Is(err, errDuplicate) {
			return s.awaitByKey(ctx, sub.Tenant, sub.IdempotencyKey)
		}
		return zero, err
	}
	if inserted {
		return outcome, nil
	}
	return s.awaitByKey(ctx, sub.Tenant, sub.IdempotencyKey)
}

// errDuplicate aborts the submit transaction so a duplicate consumes
// no estimate number; the caller then reads the winner's outcome.
var errDuplicate = errors.New("duplicate submission")

// awaitByKey polls for a committed duplicate outcome. Bounded: 50 ×
// 100ms, then a loud error (never an optimistic guess).
func (s *Store) awaitByKey(ctx context.Context, tenant, key string) (Outcome, error) {
	var zero Outcome
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := s.GetByKey(ctx, tenant, key)
		if err == nil {
			out.Duplicate = true
			return out, nil
		}
		if time.Now().After(deadline) {
			return zero, fmt.Errorf("duplicate key %q has no committed outcome", key)
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ErrNoSuchKey reports an unknown idempotency key.
var ErrNoSuchKey = fmt.Errorf("no estimate for idempotency key")

// GetByKey reads one committed outcome by tenant + key.
func (s *Store) GetByKey(ctx context.Context, tenant, key string) (Outcome, error) {
	var zero Outcome
	var out Outcome
	var linesJSON, assumeJSON []byte
	err := s.pool.QueryRow(ctx, `
SELECT id, number, lines, subtotal_cents, total_cents, range_low_cents,
       range_high_cents, confidence, assumptions, valid_days, draft
FROM estimates WHERE tenant = $1 AND idempotency_key = $2`,
		tenant, key).Scan(&out.EstimateID, &out.Number, &linesJSON,
		&out.Subtotal, &out.Total, &out.RangeLow, &out.RangeHigh,
		&out.Confidence, &assumeJSON, &out.ValidDays, &out.Draft)
	if err != nil {
		return zero, ErrNoSuchKey
	}
	if err := json.Unmarshal(linesJSON, &out.Lines); err != nil {
		return zero, err
	}
	if err := json.Unmarshal(assumeJSON, &out.Assumptions); err != nil {
		return zero, err
	}
	return out, nil
}

// ListRow is one Estimates-screen row: the persisted outcome plus
// its idempotency key (detail link) and creation time.
type ListRow struct {
	Outcome
	Key       string
	CreatedAt time.Time
}

// List returns up to limit estimates for tenant, newest first.
// Non-positive limits fail; unknown tenants yield zero rows.
func (s *Store) List(ctx context.Context, tenant string, limit int) ([]ListRow, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("list: positive limit required")
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, number, idempotency_key, lines, subtotal_cents, total_cents,
       range_low_cents, range_high_cents, confidence, assumptions,
       valid_days, draft, created_at
FROM estimates WHERE tenant = $1
ORDER BY created_at DESC, id DESC LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ListRow
	for rows.Next() {
		var r ListRow
		var linesJSON, assumeJSON []byte
		if err := rows.Scan(&r.EstimateID, &r.Number, &r.Key, &linesJSON,
			&r.Subtotal, &r.Total, &r.RangeLow, &r.RangeHigh,
			&r.Confidence, &assumeJSON, &r.ValidDays, &r.Draft, &r.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(linesJSON, &r.Lines); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(assumeJSON, &r.Assumptions); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountRows reports table sizes (evidence helper for tests).
func (s *Store) CountRows(ctx context.Context, tenant string) (est, ev int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM estimates WHERE tenant = $1),
 (SELECT count(*) FROM events v JOIN estimates e ON e.id = v.estimate_id WHERE e.tenant = $1)`,
		tenant).Scan(&est, &ev)
	return est, ev, err
}

func withTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func randomHex(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}
