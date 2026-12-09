package durable

import (
	"context"
	"errors"
	"time"
)

// Statuses. Terminal: completed/failed/canceled. Held: version mismatch,
// operator-owned. All other transitions flow through CompareAndSwapStatus.
type Status string

const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusWaiting   Status = "waiting"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCanceled  Status = "canceled"
	StatusHeld      Status = "held"
)

// Terminal reports statuses that accept no further transitions, ever.
func (s Status) Terminal() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusCanceled
}

// Workflow is one durable execution: identity + version + pointer.
// Fence is the installed K6 generation owning durable-write rights (0 =
// none installed yet). A turn installs its generation before executing;
// every turn mutation verifies it atomically (see InstallFence).
type Workflow struct {
	ID        string
	Tenant    string
	Kind      string
	Version   string
	Status    Status
	NextStep  int
	Attempts  int
	Fence     int64
	Input     []byte
	WaitChan  string
	WaitTimer *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// StepRecord is the latest outcome per (workflow, step). History depth
// lives in K8 receipts + K4 audit; this row answers "where are we".
type StepRecord struct {
	WorkflowID string
	Name       string
	Status     string // "completed" | "failed"
	Result     []byte
	Error      string
	Attempts   int
	UpdatedAt  time.Time
}

// SignalRecord is one unconsumed-or-consumed external signal.
// ConsumedAtStep records the workflow pointer when consumed (-1 =
// never): crash recovery redelivers a consumed-but-uncheckpointed
// signal to the SAME wait (pointer equality, NextStep monotonic),
// while later waits on the channel never see stale payloads (RTD6).
type SignalRecord struct {
	WorkflowID     string
	Channel        string
	Payload        []byte
	Consumed       bool
	ConsumedAtStep int
	CreatedAt      time.Time
}

var (
	// ErrNotFound reports unknown workflows and tenant mismatches alike:
	// callers must not distinguish them (no existence oracle).
	ErrNotFound = errors.New("durable: workflow not found")
	// ErrTerminal reports a mutation attempted on a terminal workflow.
	ErrTerminal = errors.New("durable: workflow terminal")
	// ErrExists reports duplicate workflow creation.
	ErrExists = errors.New("durable: workflow exists")
	// ErrBadTransition reports a conditional update whose from-set missed.
	ErrBadTransition = errors.New("durable: bad status transition")
	// ErrStaleTurn reports a mutation whose fence generation no longer
	// owns the row (another turn installed newer), or whose expected
	// pointer no longer matches. Callers must treat it as retryable
	// backoff (BusyError), never silent success: silent stand-down
	// would complete the River job while the workflow is non-terminal,
	// stranding it without a driver.
	ErrStaleTurn = errors.New("durable: stale turn: fence lost")
	// ErrVersionIncompatible reports an AdoptVersion whose target fails
	// the compatibility gate (unregistered version, pointer out of
	// range, or a completed step name missing from the new definition).
	// The row stays held; nothing is stamped.
	ErrVersionIncompatible = errors.New("durable: version incompatible with in-flight state")
)

// FenceSupervisory marks operator-authority writes (Cancel, hold): the
// generation match is skipped (operators hold no generation) and the
// fence is left untouched — supervisory paths must never perturb turn
// ownership, or a live leaseholder could fail installation after an
// unrelated operator action. Cancel propagates via the atomic terminal
// guards every mutation keeps; hold narrows status, which turns
// re-check each iteration. Turn paths must always pass a real
// generation; only the operator APIs use this.
const FenceSupervisory int64 = -1

// Store persists workflow state. Every id-scoped method takes the tenant
// and fails ErrNotFound on mismatch (defense in depth at the seam).
//
// Fencing (F1): K6 generations are monotonic per claim, and each turn
// installs its generation via InstallFence before executing anything.
// Every turn mutation below takes the expected generation and verifies
// it atomically with the write; a mismatch fails ErrStaleTurn (the
// turn MUST back off and redeliver, never silently succeed — see
// ErrStaleTurn). Operator paths (Cancel, hold) pass FenceSupervisory,
// which skips the match without touching the fence. Reads and intake
// (Get, List, DueWakeups, InsertSignal, LastConsumedSignal) are
// unfenced by design.
type Store interface {
	CreateWorkflow(ctx context.Context, w Workflow) error
	GetWorkflow(ctx context.Context, tenant, id string) (Workflow, error)
	// InstallFence is the linearization point for durable-write
	// ownership: atomically sets the row fence to gen iff the stored
	// fence is <= gen. Same-generation reinstall succeeds (idempotent
	// recovery when the caller loses the response and retries); an
	// older generation against a newer fence fails ErrStaleTurn;
	// unknown rows fail ErrNotFound. A turn performs no business
	// execution or durable mutation before this succeeds.
	InstallFence(ctx context.Context, tenant, id string, gen int64) error
	// CompareAndSwapStatus moves id from one of `from` to `to` atomically.
	// Turn callers pass their installed generation (exact match required);
	// FenceSupervisory skips the match without touching the fence.
	// Terminal rows refuse with ErrTerminal even for supervisory writes.
	CompareAndSwapStatus(ctx context.Context, tenant, id string, fence int64, from []Status, to Status) error
	// Checkpoint advances the pointer + status and upserts the step record,
	// atomically. Refuses terminal workflows with ErrTerminal. Requires
	// the installed fence generation AND the expected prior pointer:
	// stale turns fail ErrStaleTurn instead of regressing or skipping.
	// Also retires the recorded wait (if any): arrival paths are
	// non-destructive, so crashes retry against original wait state.
	Checkpoint(ctx context.Context, tenant, id string, fence int64, next, expected int, status Status, step StepRecord) error
	// IncrementAttempts atomically bumps and returns the new attempt count.
	// Fenced like Checkpoint (stale turns must not burn attempts).
	IncrementAttempts(ctx context.Context, tenant, id string, fence int64) (int, error)
	InsertSignal(ctx context.Context, tenant string, s SignalRecord) error
	// LastConsumedSignal returns the latest consumed signal on channel
	// (payload + the pointer recorded at consume time) for crash
	// recovery. Unknown workflows and tenant mismatches fail ErrNotFound;
	// a channel with no consumption reports found=false. Read-only.
	LastConsumedSignal(ctx context.Context, tenant, id, channel string) (payload []byte, step int, found bool, err error)
	// ParkWait is the race-free park, atomic in every implementation.
	// Terminal rows refuse with ErrTerminal before any consume or park
	// (a cancel landing mid-turn must stand down, never resurrect).
	// Consuming records the current pointer (see SignalRecord).
	// Signal (channel != ""): consume the oldest unconsumed signal on the
	// channel and return its payload (clearing the recorded wait, no
	// park); with none pending, park on the channel.
	// Timer (channel == "", timerAt != nil): a due timer never parks —
	// the wait is already satisfied, so return arrived with a nil
	// payload WITHOUT clearing the stored deadline (a crash before
	// Checkpoint retries against the original deadline; Checkpoint
	// clears). Due means the passed deadline OR the stored deadline has
	// passed (stored wins: relative sleeps recomputed on the wake turn
	// still fire on the first deadline, and spurious wakes can never
	// extend a pending deadline — a stored future timer is kept, not
	// overwritten). Otherwise park the timer.
	// Stored deadlines truncate to microseconds (Postgres timestamptz
	// granularity, mirrored by every backend — never rounded).
	// Fenced like Checkpoint (a stale turn must neither consume nor
	// park); mismatch fails ErrStaleTurn before any state change.
	ParkWait(ctx context.Context, tenant, id string, fence int64, channel string, timerAt *time.Time) (payload []byte, arrived bool, err error)
	// DueWakeups lists waiting workflows whose timer is due or which hold
	// an unconsumed signal older than grace. System-wide (sweep operator);
	// ordered by timer NULLS LAST, id asc; capped at limit (>0 required).
	DueWakeups(ctx context.Context, now time.Time, grace time.Duration, limit int) ([]Workflow, error)
	// StuckWorkflows lists RUNNING workflows untouched since olderThan,
	// oldest first, capped at limit (>0 required). Recovery-sweep input:
	// candidates whose driver may be gone (the sweep confirms via River
	// job state before redriving — staleness alone never redrives).
	StuckWorkflows(ctx context.Context, olderThan time.Time, limit int) ([]Workflow, error)
	// AdoptVersion moves held → pending under a new version. Only from held.
	// Operator authority: no fence interaction (turns never execute on
	// held rows — Resume short-circuits and the loop re-checks status).
	AdoptVersion(ctx context.Context, tenant, id, version string) error
	// ListSteps returns step rows (unordered set; pointer drives execution).
	ListSteps(ctx context.Context, tenant, id string) ([]StepRecord, error)
}
