package worker

import (
	"context"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
)

// Tunables (documented defaults; deployment overrides without code change).
const (
	// LeaseTTL arms run leases and K6 effect-claim leases.
	LeaseTTL = 10 * time.Minute
	// PollInterval chains agent.poll follow-ups.
	PollInterval = 30 * time.Second
	// WakeTimeout bounds one Sprite wake attempt.
	WakeTimeout = 30 * time.Second
	// DispatchMaxAttempts bounds Core-level dispatch attempts per run
	// (River's own budget backstops failures before an attempt row
	// exists; see D-P4-01).
	DispatchMaxAttempts = 8
	// StaleSweepLimit caps one sweep pass (sweeps are periodic; the
	// next pass continues).
	StaleSweepLimit = 100
)

// Job timeouts: each worker bounds its River execution context.
// ExecuteTimeout stays well under LeaseTTL (no background renewal:
// the TTL must exceed worst-case execution; adoption governs the rest).
const (
	DispatchTimeout  = 60 * time.Second
	PollTimeout      = 30 * time.Second
	ExecuteTimeout   = 5 * time.Minute
	NotifyTimeout    = 60 * time.Second
	SweepTimeout     = 60 * time.Second
	ReconcileTimeout = 60 * time.Second
)

// Deps wires every worker. Interfaces marked with their owning card
// arrive as fakes in D-P4-03 tests and real implementations later;
// nothing here executes providers, models, or P5 surfaces.
type Deps struct {
	Pool   *pgxpool.Pool
	Store  *store.Store
	Mach   *machine.Machine
	Claims idempotency.Store
	Client *riverqueue.Client[pgx.Tx]
	Auth   t1river.TenantAuth

	Wake       Waker              // Sprite wake (fake in P4; real wake is P10-gated)
	Gate       DispatchGate       // nil = allow (D-P4-06 implements budget gating)
	Authorizer EffectAuthorizer   // D-P4-05 (ADR-0001 authorize path)
	Executor   EffectExecutor     // D-P4-05 + D-P4-07 (provider execution)
	Sender     NotificationSender // D-P4-07 (webhook delivery)
	Reconciler SubjectReconciler  // D-P4-04 (UNKNOWN evidence evaluation)

	PollInterval time.Duration // 0 = default
	WakeTimeout  time.Duration // 0 = default
	LeaseTTL     time.Duration // 0 = default
	Now          func() time.Time
}

func (d *Deps) pollInterval() time.Duration {
	if d.PollInterval > 0 {
		return d.PollInterval
	}
	return PollInterval
}

func (d *Deps) wakeTimeout() time.Duration {
	if d.WakeTimeout > 0 {
		return d.WakeTimeout
	}
	return WakeTimeout
}

func (d *Deps) leaseTTL() time.Duration {
	if d.LeaseTTL > 0 {
		return d.LeaseTTL
	}
	return LeaseTTL
}

func (d *Deps) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

// Waker wakes an agent for one run behind an interface (A-09: real
// Fly Sprite operations are never called from Core; P4 uses FakeWaker).
type Waker interface {
	Wake(ctx context.Context, tenant, runID string) error
}

// DispatchGate authorizes one dispatch (D-P4-06 implements budget +
// policy gating; nil gate allows).
type DispatchGate interface {
	AuthorizeDispatch(ctx context.Context, tenant, runID string) error
}

// AuthDecision is one effect-authorization verdict (D-P4-05).
type AuthDecision struct {
	Allow  bool
	Reason string // typed outcome when refused (stale_generation, budget_exhausted, ...)
}

// EffectAuthorizer decides effect execution (D-P4-05, ADR-0001).
// runID scopes the run-ledger leg; empty skips it (re-drive paths
// without run context debit conversation + tenant-day).
type EffectAuthorizer interface {
	Authorize(ctx context.Context, tenant, effectID, runID string) (AuthDecision, error)
}

// ExecOutcome is one provider-execution result.
type ExecOutcome struct {
	Status     string // done, unknown, or failed (store.Effect* vocabulary)
	OutcomeRef string
	ReceiptID  string // audit receipt when one was recorded
}

// EffectExecutor runs an authorized effect against a provider
// (D-P4-05 mechanics over D-P4-07 adapters).
type EffectExecutor interface {
	Execute(ctx context.Context, tenant string, effect *store.Effect) (ExecOutcome, error)
}

// SendOutcome is one notification-delivery result.
type SendOutcome struct {
	Status      string // delivered, unknown, failed, or retryable transport error
	ProviderRef string
}

// NotificationSender delivers one notification (D-P4-07).
type NotificationSender interface {
	Send(ctx context.Context, tenant string, n *store.Notification) (SendOutcome, error)
}

// ReconcileResolution applies to one reconciled subject (D-P4-04,
// extended by the R1/R2 remediation round).
type ReconcileResolution struct {
	// Status: done, failed, or refused (terminal); empty + RetryAfter
	// to defer with River retry. Refused is the stale-terminal
	// outcome (confirmed not re-executable, never executed-blind).
	Status     string
	OutcomeRef string
	RetryAfter time.Duration
}

// SubjectReconciler evaluates subjects against provider evidence
// (D-P4-04: fake providers + K6 Evaluate in P4). UNKNOWN subjects
// resolve through evidence; pending/queued subjects with expired
// undecided claims recover through adoption-first claim recovery;
// terminal subjects never reach here (the worker converges them).
type SubjectReconciler interface {
	ReconcileEffect(ctx context.Context, tenant, effectID string) (ReconcileResolution, error)
	ReconcileNotification(ctx context.Context, tenant, notificationID string) (ReconcileResolution, error)
}
