package river

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// ErrTenantUnknown reports a tenant with no active operator record: forged,
// offboarded, or never provisioned. Permanent — the job can never succeed.
var ErrTenantUnknown = errors.New("river: unknown or inactive tenant")

// TenantArgs carries tenant identity inside job arguments. Embed it in every
// job args struct; Enqueue stamps TenantID from the verified tenant parameter
// (the parameter wins — pre-set values never launder through), and the
// fencing middleware reads tenant_id back from the encoded JSON.
type TenantArgs struct {
	TenantID string `json:"tenant_id"`
}

// SetTenantID implements the stamping contract Enqueue requires.
func (t *TenantArgs) SetTenantID(id string) { t.TenantID = id }

// TenantAuth verifies tenant ownership against authoritative records.
type TenantAuth interface {
	// VerifyTenant returns nil when tenantID exists and is active,
	// ErrTenantUnknown when it does not, and any other error for
	// infrastructure failures (which retry; unknown never does).
	VerifyTenant(ctx context.Context, tenantID string) error
}

// FencingConfig tunes the fencing middleware.
type FencingConfig struct {
	Auth     TenantAuth
	Claims   idempotency.Store
	LeaseTTL time.Duration
	// Namespace maps a job kind to its K6 namespace; nil selects
	// "river/"+kind. Namespaces collide with nothing: the prefix keeps
	// delivery fencing disjoint from minirun and worker effect keys.
	Namespace func(kind string) string
}

// FencingMiddleware is a rivertype.WorkerMiddleware enforcing, per job row:
// tenant presence → ownership verification → K6 delivery claim. Exactly-once
// EXECUTION of this job row; workers own exactly-once EFFECTS via their own
// K6 keys (see Complete-ambiguity note below).
type FencingMiddleware struct {
	riverqueue.MiddlewareDefaults
	auth      TenantAuth
	claims    idempotency.Store
	leaseTTL  time.Duration
	namespace func(kind string) string
}

var (
	_ rivertype.WorkerMiddleware = (*FencingMiddleware)(nil)
	_ rivertype.Middleware       = (*FencingMiddleware)(nil)
)

// NewFencingMiddleware validates its config: nil auth/store and non-positive
// TTL fail fast (an unfenced or leaseless middleware must never install).
func NewFencingMiddleware(cfg FencingConfig) (*FencingMiddleware, error) {
	if cfg.Auth == nil {
		return nil, fmt.Errorf("river: fencing auth required")
	}
	if cfg.Claims == nil {
		return nil, fmt.Errorf("river: fencing claim store required")
	}
	if cfg.LeaseTTL <= 0 {
		return nil, fmt.Errorf("river: fencing lease TTL must be positive")
	}
	ns := cfg.Namespace
	if ns == nil {
		ns = func(kind string) string { return "river/" + kind }
	}
	return &FencingMiddleware{auth: cfg.Auth, claims: cfg.Claims, leaseTTL: cfg.LeaseTTL, namespace: ns}, nil
}

type tenantCtxKey struct{}

// TenantFromContext reports the tenant bound by the fencing middleware, or
// "" outside fenced execution. Workers needing DB access must still open it
// through store.InTenantTx (ctx value alone arms no RLS).
func TenantFromContext(ctx context.Context) string {
	if t, _ := ctx.Value(tenantCtxKey{}).(string); t != "" {
		return t
	}
	return ""
}

// Work implements rivertype.WorkerMiddleware. State machine per job row:
//
//   - missing/undecodable tenant_id, failed ownership, or malformed key →
//     river.JobCancel (permanent: retry can never succeed; no attempt burn).
//   - infrastructure failure (auth/store) → raw error (River retries).
//   - claim held → run inner with tenant ctx; success Completes (job identity
//     marker as the immutable result); inner error returns as-is (River
//     retries; the claim stays InProgress for Adopt-on-redelivery).
//   - decided (Completed by an earlier attempt) → skip, return nil.
//   - live lease held elsewhere → JobSnooze until expiry (+skew); no attempt
//     burn, no double execution.
//   - expired lease → Adopt; adopted runs as winner; lost races snooze briefly.
//
// Complete-ambiguity: if Complete fails after inner success (DB blip), a
// redelivery may Adopt and re-run. Effects MUST therefore carry their own K6
// keys inside worker logic; this middleware fences delivery, not effects.
func (m *FencingMiddleware) Work(ctx context.Context, job *rivertype.JobRow, doInner func(context.Context) error) error {
	var args struct {
		TenantID string `json:"tenant_id"`
	}
	if err := json.Unmarshal(job.EncodedArgs, &args); err != nil || strings.TrimSpace(args.TenantID) == "" {
		return riverqueue.JobCancel(fmt.Errorf("river: job %d (%s): missing tenant_id", job.ID, job.Kind))
	}
	tenant := strings.TrimSpace(args.TenantID)
	if err := m.auth.VerifyTenant(ctx, tenant); err != nil {
		if errors.Is(err, ErrTenantUnknown) {
			return riverqueue.JobCancel(fmt.Errorf("river: job %d (%s): %w", job.ID, job.Kind, err))
		}
		return fmt.Errorf("river: tenant verify: %w", err)
	}
	key := idempotency.Key{Tenant: tenant, Namespace: m.namespace(job.Kind), Key: strconv.FormatInt(job.ID, 10)}
	if err := key.Validate(); err != nil {
		return riverqueue.JobCancel(fmt.Errorf("river: job %d (%s): %w", job.ID, job.Kind, err))
	}
	held, out, err := m.claims.Claim(ctx, key, m.leaseTTL)
	if err != nil {
		return fmt.Errorf("river: claim: %w", err)
	}
	if !held {
		if out.Completed || out.Failed {
			return nil // decided: outcome stands, read it, never re-fire
		}
		if time.Until(out.LeaseUntil) > 0 {
			return riverqueue.JobSnooze(snoozeFor(out.LeaseUntil, m.leaseTTL))
		}
		if _, aerr := m.claims.Adopt(ctx, key, m.leaseTTL); aerr != nil {
			if errors.Is(aerr, idempotency.ErrAlreadyDecided) {
				return nil
			}
			if errors.Is(aerr, idempotency.ErrLeaseHeld) || errors.Is(aerr, idempotency.ErrNoClaim) {
				return riverqueue.JobSnooze(time.Minute)
			}
			return fmt.Errorf("river: adopt: %w", aerr)
		}
	}
	runCtx := context.WithValue(ctx, tenantCtxKey{}, tenant)
	if err := doInner(runCtx); err != nil {
		return err
	}
	marker := fmt.Sprintf(`{"kind":%q,"job_id":%d}`, job.Kind, job.ID)
	if err := m.claims.Complete(ctx, key, []byte(marker)); err != nil {
		return fmt.Errorf("river: complete: %w", err)
	}
	return nil
}

// snoozeFor waits out a live lease plus skew, bounded by one TTL.
func snoozeFor(until time.Time, ttl time.Duration) time.Duration {
	d := time.Until(until) + 5*time.Second
	if d < time.Second {
		d = time.Second
	}
	if d > ttl {
		d = ttl
	}
	return d
}

// querier is the minimal query surface TenantActive needs (*pgxpool.Pool
// satisfies it structurally; tests substitute a fake).
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// TenantActive reports whether tenantID has an active operator record.
// Blank IDs read inactive without querying. Query failures surface as
// errors (never misread as inactive — that direction fails open).
func TenantActive(ctx context.Context, q querier, tenantID string) (bool, error) {
	if strings.TrimSpace(tenantID) == "" {
		return false, nil
	}
	var present bool
	err := q.QueryRow(ctx, `SELECT true FROM studio.operators WHERE tenant_id = $1 AND active LIMIT 1`, tenantID).Scan(&present)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("river: tenant lookup: %w", err)
	}
	return present, nil
}

// StudioTenantAuth verifies tenants against studio.operators.
type StudioTenantAuth struct {
	Pool *pgxpool.Pool
}

// VerifyTenant implements TenantAuth: unknown/inactive tenants get
// ErrTenantUnknown (permanent); infrastructure failures pass through.
func (a StudioTenantAuth) VerifyTenant(ctx context.Context, tenantID string) error {
	ok, err := TenantActive(ctx, a.Pool, tenantID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrTenantUnknown
	}
	return nil
}
