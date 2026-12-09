package minirun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/authz"
	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
)

// OnError decides batch behavior when one item fails.
type OnError int

const (
	// OnErrorAbort stops at the first failure (cursor stays on it).
	OnErrorAbort OnError = iota
	// OnErrorContinue records the failure and proceeds; the report
	// carries every item error.
	OnErrorContinue
)

// BatchPolicy bounds one batch run.
type BatchPolicy struct {
	// MaxItems caps batch size. Batches are BOUNDED by contract:
	// oversized input is refused before anything runs, never
	// silently truncated or streamed unbounded. Must be >= 1.
	MaxItems int
	// OnError governs item failure handling.
	OnError OnError
	// Lease arms each item's K6 claim (must be positive — unbounded
	// claims never issue). Redrive adopts past its expiry; until
	// then it bounds how long a crashed item stays unadoptable.
	Lease time.Duration
	// MaxDuration bounds the WHOLE run: it must be positive. Past
	// it, no new item starts — the run stops, the cursor parks
	// aborted (resumable under a fresh run deadline), and a
	// BatchTimeoutError is returned. The earlier caller deadline
	// wins when present.
	MaxDuration time.Duration
	// ItemTimeout bounds ONE item attempt: it must be positive. An
	// item still running past it fails with an ItemTimeoutError
	// under the explicit OnError policy (Abort parks the cursor on
	// the item; Continue records the failure and proceeds).
	// Non-cooperative item handlers that ignore the context still
	// time out — a late success never records.
	ItemTimeout time.Duration
	// MaxPayloadBytes bounds the aggregate input: the sum of all
	// item Payload lengths must fit. It must be positive; oversize
	// batches are refused before anything runs (split them, do not
	// stream them).
	MaxPayloadBytes int
	// MaxConcurrency selects item parallelism. v0 is sequential:
	// it must be exactly 1 (any other value is refused — parallel
	// item execution is not proven safe and is not added here).
	MaxConcurrency int
}

// BatchTimeoutError reports a run that outran its overall
// MaxDuration (or the earlier caller deadline). Committed item
// outcomes persist; the cursor parks aborted (resumable — a new run
// carries a fresh deadline); per-item errors stay inspectable.
type BatchTimeoutError struct {
	Batch       string
	MaxDuration time.Duration
}

func (e *BatchTimeoutError) Error() string {
	return fmt.Sprintf("kernel: batch %q exceeded its run deadline (MaxDuration %s)", e.Batch, e.MaxDuration)
}

// ItemTimeoutError reports one item attempt that outran ItemTimeout.
// It flows through the explicit OnError policy like any item error.
type ItemTimeoutError struct {
	Batch string
	Item  string
}

func (e *ItemTimeoutError) Error() string {
	return fmt.Sprintf("kernel: batch %q item %q exceeded its item deadline", e.Batch, e.Item)
}

// Item is one batch element: stable ID (unique within the batch,
// durable across resumes) plus an opaque payload the handler decodes.
type Item struct {
	ID      string
	Payload []byte
}

// BatchReport is the durable outcome: completed item IDs plus
// per-item errors keyed by item ID. Counts derive from set sizes,
// so recounting after a crash can never double-count: an ID is in
// Done at most once and in Errors at most once.
type BatchReport struct {
	Total     int               `json:"total"`
	Completed int               `json:"completed"`
	Failed    int               `json:"failed"`
	Done      []string          `json:"done"`
	Errors    map[string]string `json:"errors"`
}

// recount derives counts from the ID sets.
func (r *BatchReport) recount() {
	r.Completed = len(r.Done)
	r.Failed = len(r.Errors)
}

func (r *BatchReport) markDone(id string) {
	for _, d := range r.Done {
		if d == id {
			return
		}
	}
	r.Done = append(r.Done, id)
	r.recount()
}

// DriverConflictError reports a lost driver race: another driver
// holds the item (or advanced the cursor). Redrivable — the
// scheduler retries later and the run resumes from the cursor;
// never a poisoned batch, never silent double-execution.
type DriverConflictError struct {
	Batch string
	Item  string
}

func (e *DriverConflictError) Error() string {
	if e.Item == "" {
		return fmt.Sprintf("kernel: batch %q cursor advanced by another driver (redrive)", e.Batch)
	}
	return fmt.Sprintf("kernel: batch %q item %q held by another driver (redrive)", e.Batch, e.Item)
}

// RunBatch executes items under batchKey with cursor resume: each
// item runs at most once per committed outcome (per-item
// idempotency keys), the cursor advances durably, and a repeat run
// with the same key resumes (running/aborted) or replays
// (completed) instead of re-executing.
//
// Item handlers MUST be idempotent: a crash between an item's
// side effect and its completion record redrives that item on
// resume. The runner guarantees at-least-once per item and
// exactly-once per committed outcome — it cannot make a
// non-idempotent handler safe.
//
// Multi-instance story: any number of drivers may run the same batch
// concurrently. Per-item K6 claims serialize execution (first
// claimer runs; redrive adopts past expiry, single-winner);
// versioned cursor saves serialize position (losers get
// ErrStaleCursor and redrive); live-lease losers fail fast with
// DriverConflictError (no worker holds a batch run waiting on
// another — the scheduler redrives, and committed items skip).
// Progress is monotonic (cursor offsets never retreat; terminal
// reports never change), so interleaved drivers converge instead of
// livelocking.
//
// Layering (effect safety lives INSIDE the handler): batch-level
// Adopt covers DRIVER mechanics only. Whether a redriven item's
// provider call may re-fire is governed by the handler's DoEffect
// under the K6 capability contract — a keyless-irreversible item
// redrives into UNKNOWN + owner path (EffectUnknownError surfaces
// as the item error) instead of silently re-firing. Handlers
// performing external effects MUST route through DoEffect.
//
// tenant/namespace/batchKey must be stable across resume attempts
// of the same logical batch. actor attributes the audit trail.
//
// Authorization (D1): batch.execute is evaluated BEFORE any cursor
// read, item claim, or work — a revoked or unauthorized caller is
// refused with nothing claimed, nothing started, and no cursor
// created or read (batch.denied is audited). The same permission is
// re-checked before each next item (see the item loop); a mid-run
// revocation stops new items while committed item outcomes persist.
func RunBatch(ctx context.Context, s *Stores, tenant, namespace, batchKey string, items []Item, pol BatchPolicy, actor string, handler BatchFunc) (BatchReport, bool, error) {
	var zero BatchReport
	start := time.Now()
	if pol.MaxItems < 1 {
		return zero, false, fmt.Errorf("kernel: batch MaxItems must be >= 1")
	}
	if pol.Lease <= 0 {
		return zero, false, fmt.Errorf("kernel: batch lease must be positive")
	}
	if pol.MaxDuration <= 0 {
		return zero, false, fmt.Errorf("kernel: batch MaxDuration must be positive")
	}
	if pol.ItemTimeout <= 0 {
		return zero, false, fmt.Errorf("kernel: batch ItemTimeout must be positive")
	}
	if pol.MaxPayloadBytes <= 0 {
		return zero, false, fmt.Errorf("kernel: batch MaxPayloadBytes must be positive")
	}
	if pol.MaxConcurrency != 1 {
		return zero, false, fmt.Errorf("kernel: batch MaxConcurrency must be 1 (v0 is sequential)")
	}
	if actor == "" {
		return zero, false, fmt.Errorf("kernel: batch actor required (unattributed batches never claim)")
	}
	if handler == nil {
		return zero, false, fmt.Errorf("kernel: batch handler required")
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(items))
	var payloadBytes int
	for _, it := range items {
		if it.ID == "" {
			return zero, false, fmt.Errorf("kernel: batch item with empty ID")
		}
		if seen[it.ID] {
			return zero, false, fmt.Errorf("kernel: duplicate batch item ID %q", it.ID)
		}
		seen[it.ID] = true
		ids = append(ids, it.ID)
		payloadBytes += len(it.Payload)
	}
	if len(items) > pol.MaxItems {
		return zero, false, fmt.Errorf("kernel: batch of %d exceeds MaxItems %d (split it, do not stream it)", len(items), pol.MaxItems)
	}
	if payloadBytes > pol.MaxPayloadBytes {
		return zero, false, fmt.Errorf("kernel: batch payload %d bytes exceeds MaxPayloadBytes %d (split it, do not stream it)", payloadBytes, pol.MaxPayloadBytes)
	}
	ck := CursorKey{Tenant: tenant, Namespace: namespace, Batch: batchKey}
	if err := ck.Validate(); err != nil {
		return zero, false, err
	}
	if err := authz.Check(ctx, s.Authz, BatchPermission(actor, tenant, namespace, batchKey)); err != nil {
		return zero, false, denyBatch(ctx, s, tenant, actor, batchKey, err)
	}
	// The lifecycle bundle owns item claims and step recording
	// (cancel can never slip between check and claim, or between a
	// K6 decision and its cursor advance). Hand-built Stores without
	// one fail closed — never cancel-blind execution.
	lc, err := lifecycleOf(s)
	if err != nil {
		return zero, false, err
	}
	// The run deadline is the earlier of the caller deadline and the
	// policy bound (same earlier-wins rule as ticks).
	runDeadline := start.Add(pol.MaxDuration)
	if dl, ok := ctx.Deadline(); ok && dl.Before(runDeadline) {
		runDeadline = dl
	}
	// Record ctx (tick parity — F1): resume reads, outcome records,
	// cursor saves, and completion emits run detached from caller
	// cancel — a healthy owner's durable truth records identically
	// whether the backend honors ctx (PG) or ignores it (Memory).
	// Bound covers the legitimate run plus margin (a wedged store
	// still fails loudly instead of hanging the run). Handler
	// execution keeps the outer ctx (deadlines + cancel propagate
	// INTO the handler for timeout arms and effect stand-down).
	recordBound := time.Until(runDeadline) + 30*time.Second
	if recordBound < 30*time.Second {
		recordBound = 30 * time.Second
	}
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), recordBound)
	defer recordCancel()
	digest := itemsDigest(ids)
	cur, err := s.Cursors.Load(recordCtx, ck)
	if err != nil && err != ErrNoCursor {
		return zero, false, err
	}
	startedFresh := err == ErrNoCursor
	var rep BatchReport
	offset := 0
	version := int64(0)
	if !startedFresh {
		// Terminal cancellation wins over resume archaeology: a
		// canceled batch refuses with the typed error even when
		// the cursor predates resume identity (pre-emptive cancels
		// carry an empty digest by construction). Precedence is
		// deliberate: completed-replay RETURNS data (same-list
		// identity required first); cancellation RETURNS an error
		// (terminal state is the truth regardless of list).
		if cur.Status == CursorCanceled || cur.Status == CursorCancelRequested {
			return zero, false, &BatchCanceledError{Batch: batchKey}
		}
		// Resume identity BEFORE any fast path: the presented list
		// must be byte-identical (order + membership) to the
		// recorded one — reordered, substituted, and prefix-shifted
		// same-length lists all refuse (a bare count cannot see
		// them). Empty stored digests (pre-R2 rows) refuse: re-run
		// legacy batches under a new batch key.
		if cur.ItemsDigest == "" {
			return zero, false, fmt.Errorf("kernel: batch %q cursor predates resume identity (re-run under a new batch key)", batchKey)
		}
		if cur.ItemsDigest != digest {
			return zero, false, fmt.Errorf("kernel: batch %q resumed with a different item list (digest mismatch)", batchKey)
		}
		if err := json.Unmarshal(cur.Report, &rep); err != nil {
			return zero, false, fmt.Errorf("kernel: stored batch report unreadable: %w", err)
		}
		if rep.Errors == nil {
			rep.Errors = map[string]string{}
		}
		offset = cur.Offset
		version = cur.Version
		if cur.Status == CursorCompleted {
			// Terminal stability: a completed replay re-asserts
			// coherence (a corrupt stored report refuses instead
			// of replaying a lie).
			rep.recount()
			if rep.Completed+rep.Failed != rep.Total {
				return zero, false, fmt.Errorf("kernel: stored batch report incoherent (completed %d + failed %d != total %d)",
					rep.Completed, rep.Failed, rep.Total)
			}
			return rep, true, nil
		}
	} else {
		rep = BatchReport{Total: len(items), Errors: map[string]string{}}
		// Withdrawal gate (fresh runs — F1, Canceled-only): a
		// caller that withdrew before anything started gets its
		// cancellation echoed with zero audits and zero writes.
		// Completed-replay and cancel-refusal above are unaffected
		// (read-only returns — tick parity for reads).
		// Caller-deadline still flows to the timeout arm below.
		if errors.Is(ctx.Err(), context.Canceled) {
			return rep, false, ctx.Err()
		}
		if err := emit(recordCtx, s, tenant, actor, "batch.started", "ok",
			map[string]string{"batch": batchKey, "total": fmt.Sprintf("%d", len(items))}); err != nil {
			return zero, false, err
		}
	}
	save := func(status string) error {
		rep.recount()
		raw, _ := json.Marshal(rep)
		if err := s.Cursors.Save(recordCtx, ck, Cursor{Offset: offset, Status: status, Report: raw, Version: version, ItemsDigest: digest}); err != nil {
			if errors.Is(err, ErrStaleCursor) {
				return &DriverConflictError{Batch: batchKey}
			}
			if errors.Is(err, ErrTerminalCursor) {
				// Terminal save: distinguish cancel (the typed
				// truth — redrive converges) from peer-completion
				// (conflict — redrive replays). One reload,
				// conflict-path-only (zero hot-path cost); a reload
				// failure surfaces raw (sick store — loudest
				// truthful signal, never a guessed conflict).
				live, rerr := s.Cursors.Load(recordCtx, ck)
				if rerr != nil {
					return rerr
				}
				if live.Status == CursorCanceled || live.Status == CursorCancelRequested {
					return &BatchCanceledError{Batch: batchKey}
				}
				return &DriverConflictError{Batch: batchKey}
			}
			return err
		}
		version++
		return nil
	}
	// withItem attributes a driver conflict to the item in play
	// (cursor-save conflicts otherwise name only the batch).
	withItem := func(err error, id string) error {
		var dc *DriverConflictError
		if errors.As(err, &dc) {
			return &DriverConflictError{Batch: batchKey, Item: id}
		}
		return err
	}
	for offset < len(items) {
		it := items[offset]
		// Withdrawal gate (F1, Canceled-only): no new item starts
		// after the caller withdrew — return progress with the
		// caller's cancellation (resumable). Sits before the
		// per-item Check so deterministic cancel-before-item never
		// evaluates policy or touches stores on either backend.
		// Caller-deadline flows past to the timeout arm below.
		if errors.Is(ctx.Err(), context.Canceled) {
			return rep, false, ctx.Err()
		}
		// Per-item re-check: revocation between items prevents the
		// next item (and its effects) from starting. Committed item
		// outcomes persist; the cursor is left untouched (resumable
		// by an authorized caller), and the denial is audited.
		if err := authz.Check(ctx, s.Authz, BatchPermission(actor, tenant, namespace, batchKey)); err != nil {
			return rep, false, denyBatch(ctx, s, tenant, actor, batchKey, err)
		}
		// Overall deadline: past it, no new item starts (decided
		// skips included — uniform and fail-closed). The cursor
		// parks aborted (resumable under a fresh run deadline) and
		// the timeout is audited; committed outcomes persist. A
		// conflicting save means another driver owns the position
		// (its conflict, not our timeout, is the true state).
		if time.Now().After(runDeadline) {
			timeout := &BatchTimeoutError{Batch: batchKey, MaxDuration: pol.MaxDuration}
			if aerr := emit(recordCtx, s, tenant, actor, "batch.timeout", "timeout",
				map[string]string{"batch": batchKey, "error": timeout.Error()}); aerr != nil {
				return rep, false, errors.Join(timeout, aerr)
			}
			if serr := save(CursorAborted); serr != nil {
				return rep, false, withItem(serr, it.ID)
			}
			return rep, false, timeout
		}
		// H8: escaped composition (never batchKey + "/" + it.ID —
		// separator-bearing IDs would alias distinct items onto one
		// claim and silently skip work).
		ikey := idempotency.Key{Tenant: tenant, Namespace: namespace, Key: idempotency.Join(batchKey, it.ID)}
		// Claims run caller-cancellable but wedge-bounded: caller
		// cancel aborts the claim (no work starts past withdrawal —
		// same as before), while a wedged store fails loudly at the
		// standard 30s margin instead of hanging past every deadline
		// (v1 concurrent-drivers wedge: acquireItem on raw ctx).
		claimCtx, claimCancel := context.WithTimeout(ctx, 30*time.Second)
		gen, decided, err := acquireItem(claimCtx, s, lc, ck, ikey, pol.Lease)
		claimCancel()
		if err != nil {
			var dc *DriverConflictError
			if errors.As(err, &dc) {
				return rep, false, &DriverConflictError{Batch: batchKey, Item: it.ID}
			}
			var cancelled *BatchCanceledError
			if errors.As(err, &cancelled) {
				return rep, false, err
			}
			if errors.Is(err, errItemDecided) {
				// Decided outcomes advance without running.
				if decided.Completed {
					rep.markDone(it.ID)
					offset++
					continue
				}
				rep.Errors[it.ID] = decided.ErrText
				rep.recount()
				offset++
				continue
			}
			return zero, false, fmt.Errorf("kernel: batch %q item %q acquire: %w", batchKey, it.ID, err)
		}
		if err := runItem(ctx, s, batchKey, ikey, gen, it, pol, handler); err != nil {
			var dc *DriverConflictError
			if errors.As(err, &dc) {
				return rep, false, &DriverConflictError{Batch: batchKey, Item: it.ID}
			}
			if aerr := emit(recordCtx, s, tenant, actor, "batch.item.failed", "failed",
				map[string]string{"batch": batchKey, "item": it.ID, "error": err.Error()}); aerr != nil {
				err = errors.Join(err, aerr)
			}
			if pol.OnError == OnErrorAbort {
				// Abort leaves the item UNDECIDED (claimed, no
				// result): resume redrives it instead of wedging
				// on a poisoned decision. Nothing is counted. A
				// stale cursor here means another driver owns
				// the position — conflict (redrive), not abort.
				// No bundle: single conditional write, already
				// atomic (cancel underneath refuses terminal and
				// maps via the save closure).
				if serr := save(CursorAborted); serr != nil {
					return rep, false, withItem(serr, it.ID)
				}
				return rep, false, fmt.Errorf("kernel: batch aborted at %q: %w", it.ID, err)
			}
			// Failure records through the bundle (K6 decision +
			// cursor advance atomically — cancel landing between
			// the two can no longer strand a committed outcome
			// outside the report). Fold into a COPY, record, adopt
			// on success only. The batch.item.failed audit above
			// already evidenced the failure event, so a refusal
			// that names durable state (conflict/cancel) returns
			// clean (no join — unlike the tick path, which has no
			// pre-record outcome audit); skew/store failures join
			// and go loud (pre-existing Join shape).
			folded := copyReport(rep)
			folded.Errors[it.ID] = err.Error()
			folded.recount()
			raw, _ := json.Marshal(folded)
			if rerr := lc.RecordItemStep(recordCtx, ItemStepRecord{
				Cursor: ck, Item: ikey, Tenant: tenant, Actor: actor,
				ExpVersion: version, Failed: true, ErrText: err.Error(),
				New: Cursor{Offset: offset + 1, Status: CursorRunning, Report: raw, ItemsDigest: digest},
			}); rerr != nil {
				if mapped, ok := mapRecordOutcome(rerr, batchKey, it.ID); ok {
					return rep, false, mapped
				}
				return zero, false, errors.Join(err, rerr)
			}
			rep = folded
			offset++
			version++
			continue
		}
		// Success records through the bundle (same fold-record-adopt
		// discipline as the failure path). A refused record leaves
		// the local report untouched — redrive converges on durable
		// state. Skew/store failures go loud raw (the store is sick,
		// never an item outcome — no OnError policy for sickness).
		folded := copyReport(rep)
		folded.markDone(it.ID)
		raw, _ := json.Marshal(folded)
		if rerr := lc.RecordItemStep(recordCtx, ItemStepRecord{
			Cursor: ck, Item: ikey, Tenant: tenant, Actor: actor,
			ExpVersion: version,
			New:        Cursor{Offset: offset + 1, Status: CursorRunning, Report: raw, ItemsDigest: digest},
		}); rerr != nil {
			if mapped, ok := mapRecordOutcome(rerr, batchKey, it.ID); ok {
				return rep, false, mapped
			}
			return zero, false, rerr
		}
		rep = folded
		offset++
		version++
	}
	rep.recount()
	if rep.Completed+rep.Failed != rep.Total {
		return zero, false, fmt.Errorf("kernel: batch report incoherent (completed %d + failed %d != total %d)",
			rep.Completed, rep.Failed, rep.Total)
	}
	if err := save(CursorCompleted); err != nil {
		return rep, false, err
	}
	if err := emit(recordCtx, s, tenant, actor, "batch.completed", "ok",
		map[string]string{"batch": batchKey,
			"completed": fmt.Sprintf("%d", rep.Completed),
			"failed":    fmt.Sprintf("%d", rep.Failed)}); err != nil {
		return zero, false, err
	}
	return rep, false, nil
}

// copyReport deep-copies a report for fold-record-adopt: the fold
// mutates the copy (never the caller's live report), the bundle
// persists the copy's bytes, and the caller adopts the copy only on
// durable success (a refused record leaves local state untouched).
func copyReport(rep BatchReport) BatchReport {
	out := rep
	out.Done = append([]string(nil), rep.Done...)
	out.Errors = make(map[string]string, len(rep.Errors))
	for k, v := range rep.Errors {
		out.Errors[k] = v
	}
	return out
}

// mapRecordOutcome maps a RecordItemStep refusal that names durable
// state: stale cursors and peer-completions are driver conflicts
// (redrive — the scheduler resumes from the cursor); cancellation
// is the typed batch error (converge — redrive observes terminal).
// Skew and store failures report ok=false: the caller fails loud
// (the store is sick, never an item outcome).
func mapRecordOutcome(rerr error, batchKey, itemID string) (error, bool) {
	var cancelled *BatchCanceledError
	if errors.As(rerr, &cancelled) {
		return rerr, true
	}
	if errors.Is(rerr, ErrStaleCursor) || errors.Is(rerr, ErrTerminalCursor) {
		return &DriverConflictError{Batch: batchKey, Item: itemID}, true
	}
	return nil, false
}

// acquireItem takes execution ownership of one item: fresh claims win
// outright; undecided live claims conflict (another driver runs it —
// fail fast, redrive later); expired claims adopt (single-winner);
// decided claims report decided with their outcome (the caller
// advances without running). Claims and adopts go through the
// lifecycle bundle (cancel underneath refuses with
// BatchCanceledError — never claimed, never run). Returns the held
// generation for the winner.
func acquireItem(ctx context.Context, s *Stores, lc AtomicLifecycle, ck CursorKey, ikey idempotency.Key, lease time.Duration) (int64, idempotency.Outcome, error) {
	var zero idempotency.Outcome
	held, out, err := lc.ClaimItemGated(ctx, ck, ikey, lease)
	if err != nil {
		return 0, zero, err
	}
	if held {
		return out.Generation, zero, nil
	}
	if out.Completed || out.Failed {
		return 0, out, errItemDecided
	}
	adopted, err := lc.AdoptItemGated(ctx, ck, ikey, lease)
	if err == nil {
		return adopted.Generation, zero, nil
	}
	if errors.Is(err, idempotency.ErrAlreadyDecided) {
		decided, lerr := s.Idempotency.Lookup(ctx, ikey)
		if lerr != nil {
			return 0, zero, lerr
		}
		return 0, decided, errItemDecided
	}
	if errors.Is(err, idempotency.ErrLeaseHeld) {
		return 0, zero, &DriverConflictError{}
	}
	return 0, zero, err
}

// errItemDecided is the sentinel for decided items (advance without
// running, using the returned outcome).
var errItemDecided = fmt.Errorf("kernel: item already decided")

// runItem executes one owned item under renewal: fence loss aborts
// with a driver conflict (no result recorded — another driver owns
// it now). Ownership is re-proven before returning success (closes
// the Stop-then-write window, including clock jumps); the CALLER
// records through the lifecycle bundle (K6 decision + cursor
// advance atomically — a cancel that won underneath refuses there).
// runItem itself writes NO outcome: success means "handler ok,
// ownership proven — record via RecordItemStep".
// The handler runs under the ItemTimeout deadline; a late return —
// success or failure — is an ItemTimeoutError for the OnError policy.
func runItem(ctx context.Context, s *Stores, batchKey string, ikey idempotency.Key, gen int64, it Item, pol BatchPolicy, handler BatchFunc) error {
	leaseCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := startRenewal(s.Idempotency, ikey, gen, pol.Lease, cancel)
	defer r.Stop()
	itemCtx, itemCancel := context.WithTimeout(leaseCtx, pol.ItemTimeout)
	defer itemCancel()
	tracker := &effectTracker{}
	herr := handler(HandlerCtx{Context: itemCtx, stores: s, effects: tracker}, it)
	r.Stop()
	if r.Lost() {
		return &DriverConflictError{}
	}
	// Final synchronous ownership proof before any recording
	// (closes the Stop-then-write window, including clock jumps).
	// Detached from caller cancel (tick parity — F1): caller
	// withdrawal is not ownership loss, and the proof must behave
	// identically whether the backend honors ctx (PG) or ignores
	// it (Memory). Bounded so a dead store still fails loudly.
	proofCtx, proofCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	proofErr := s.Idempotency.Renew(proofCtx, ikey, gen, pol.Lease)
	proofCancel()
	if proofErr != nil {
		return &DriverConflictError{}
	}
	// Item deadline beats the handler's return (same rule as ticks:
	// non-cooperative handlers cannot record late). Fence loss
	// cancels with Canceled (handled above), never DeadlineExceeded,
	// so this arm is purely the item clock.
	if errors.Is(itemCtx.Err(), context.DeadlineExceeded) {
		return &ItemTimeoutError{Batch: batchKey, Item: it.ID}
	}
	// Ordering (Row 18): a success return with an unconfirmed
	// DoEffect is a swallowed effect error — fail the item through
	// OnError instead of advancing past it.
	if herr == nil {
		if pending := tracker.pending(); len(pending) > 0 {
			herr = &UnconfirmedEffectError{Op: pending[0]}
		}
	}
	if herr != nil {
		// Fencing/ownership outcomes redrive (F1): a handler
		// reporting lost ownership (op-level DoEffect stand-down,
		// adopted op, ancestor cancel) or an op in progress
		// elsewhere must never certify a terminal business
		// failure — the op stays adoptable/live and the item
		// must too. Conflict leaves cursor/K6 untouched;
		// redrive adopts past expiry (or awaits the live owner).
		var inProgress *EffectInProgressError
		if errors.Is(herr, idempotency.ErrFenced) || errors.As(herr, &inProgress) {
			return &DriverConflictError{}
		}
		return herr
	}
	return nil
}
