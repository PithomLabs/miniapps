package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
	riverqueue "github.com/riverqueue/river"
)

// EffectClaimNamespace is the K6 namespace for effect execution
// claims, keyed by the effect's stable idempotency key.
const EffectClaimNamespace = "distance/effect"

// ExecuteWorker runs effect.execute following ADR-0001: K6 claim (or
// adopt-then-reconcile), authorize, execute outside any transaction,
// fenced record. UNKNOWN executions enqueue reconciliation and leave
// the K6 key undecided (same principle as stale: never decide what
// you cannot prove; expiry + adoption govern handoff).
type ExecuteWorker struct {
	riverqueue.WorkerDefaults[jobs.ExecuteArgs]
	Deps *Deps
}

// Timeout implements riverqueue.Worker.
func (ExecuteWorker) Timeout(*riverqueue.Job[jobs.ExecuteArgs]) time.Duration {
	return ExecuteTimeout
}

// Work implements riverqueue.Worker.
func (w *ExecuteWorker) Work(ctx context.Context, job *riverqueue.Job[jobs.ExecuteArgs]) error {
	d := w.Deps
	tenant, effectID := job.Args.TenantID, job.Args.EffectID
	ef, err := d.Store.GetEffect(ctx, tenant, effectID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return riverqueue.JobCancel(err)
		}
		return err
	}
	switch ef.Status {
	case store.EffectDone, store.EffectFailed, store.EffectRefused:
		return nil
	}
	key := idempotency.Key{Tenant: tenant, Namespace: EffectClaimNamespace, Key: ef.IdempotencyKey}
	proceed, generation, err := w.acquire(ctx, tenant, effectID, key)
	if err != nil {
		return err
	}
	if !proceed {
		return nil
	}
	decision, err := d.Authorizer.Authorize(ctx, tenant, effectID, job.Args.RunID)
	if err != nil {
		// Budget exhaustion is owner-actionable, not retryable:
		// cancel the job (the effect stays pending, the claim
		// lapses) instead of churning River attempts until the
		// budget dies. Owner raise + Resume re-drives through R1
		// recovery, which proves non-execution before
		// re-authorizing. Contention and infra errors keep
		// retrying (transient, self-resolving).
		if errors.Is(err, store.ErrBudgetExhausted) {
			return riverqueue.JobCancel(err)
		}
		return err
	}
	if !decision.Allow {
		return w.recordRefused(ctx, tenant, effectID, key, generation, decision.Reason)
	}
	if proceed, err := preExecutionFence(ctx, d.Claims, key, generation); err != nil || !proceed {
		return err
	}
	outcome, err := d.Executor.Execute(ctx, tenant, ef)
	if err != nil {
		return err
	}
	return w.record(ctx, tenant, effectID, key, generation, job.Args.RunID, job.Args.ConversationID, outcome)
}

// acquire wins the execution claim or converges: decided keys replay
// (reconciled domain state wins over a stale UNKNOWN record),
// live leases stand down for retry, expired leases adopt (the adopter
// reconciles before executing — enforced by the authorizer path, which
// re-reads domain state before recording).
func (w *ExecuteWorker) acquire(ctx context.Context, tenant, effectID string, key idempotency.Key) (bool, int64, error) {
	d := w.Deps
	held, out, err := d.Claims.Claim(ctx, key, d.leaseTTL())
	if err != nil {
		return false, 0, err
	}
	if held {
		return true, out.Generation, nil
	}
	if out.Completed || out.Failed {
		return false, 0, w.replay(ctx, tenant, effectID, out)
	}
	if time.Until(out.LeaseUntil) > 0 {
		return false, 0, errLeaseBusy
	}
	// Expired and undecided: adopt only with a recorded
	// authorized-retry naming this generation; otherwise defer to
	// reconciliation (ADR-0001 adopt path).
	proceed, generation, replayOut, err := adoptOrDefer(ctx, d, tenant, jobs.SubjectEffect, effectID, key)
	if err != nil || replayOut != nil {
		if replayOut != nil {
			return false, 0, w.replay(ctx, tenant, effectID, *replayOut)
		}
		return false, 0, err
	}
	if !proceed {
		return false, 0, nil
	}
	return true, generation, nil
}

// errLeaseBusy asks River to retry later: another worker owns the key.
var errLeaseBusy = errors.New("worker: effect claim leased elsewhere")

// replay applies a decided outcome without executing. When the domain
// row already moved past the recorded outcome (reconciled after an
// UNKNOWN execution), the domain row stands and nothing is rewritten.
func (w *ExecuteWorker) replay(ctx context.Context, tenant, effectID string, out idempotency.Outcome) error {
	d := w.Deps
	ef, err := d.Store.GetEffect(ctx, tenant, effectID)
	if err != nil {
		return err
	}
	switch ef.Status {
	case store.EffectDone, store.EffectFailed, store.EffectRefused:
		return nil
	}
	var rec recordedOutcome
	if err := json.Unmarshal(out.Result, &rec); err != nil {
		return err
	}
	return d.Store.SetEffectOutcome(ctx, tenant, effectID, rec.Status, rec.Ref)
}

// recordedOutcome is the K6 result encoding for decided executions.
type recordedOutcome struct {
	Status string `json:"status"`
	Ref    string `json:"ref"`
}

func encodeOutcome(status, ref string) []byte {
	raw, _ := json.Marshal(recordedOutcome{Status: status, Ref: ref})
	return raw
}

// recordRefused persists an authorization refusal (terminal, decided).
// The fence is verified first: a holder adopted-away mid-authorize
// stands down without recording (the new owner's flow proceeds).
func (w *ExecuteWorker) recordRefused(ctx context.Context, tenant, effectID string, key idempotency.Key, generation int64, reason string) error {
	d := w.Deps
	if err := idempotency.NewFence(d.Claims, key, generation).Check(ctx); err != nil {
		return nil
	}
	if err := d.Store.SetEffectOutcome(ctx, tenant, effectID, store.EffectRefused, reason); err != nil {
		return err
	}
	return d.Claims.Complete(ctx, key, encodeOutcome(store.EffectRefused, reason))
}

// record persists an execution outcome behind two fences: the K6 claim
// generation (adopted-away executions stand down silently) and the
// conversation generation (takeover/hand-back mid-flight disowns the
// result). Generation check and outcome write share ONE transaction
// holding the conversation row lock — the same boundary takeover uses
// — so no takeover can slip between check and record. A stale
// recording marks UNKNOWN with typed stale_generation, enqueues
// reconciliation, and leaves the K6 key undecided (ADR-0001: a stale
// worker must neither decide the effect nor poison the key; the
// provider may already have applied). Reconciled-terminal rows win
// over late records (read inside the tx). Done/failed decide the key
// after commit; UNKNOWN records the domain row, enqueues
// reconciliation, and leaves the key undecided for adopt-reconcile
// handoff. K6 decisions and River enqueues happen after commit (K6
// cannot join caller transactions); a crash between commit and
// follow-up converges via decided-key replay, reconcile routing, or
// the unknown sweep.
func (w *ExecuteWorker) record(ctx context.Context, tenant, effectID string, key idempotency.Key, generation int64, runID, convID string, outcome ExecOutcome) error {
	d := w.Deps
	if err := idempotency.NewFence(d.Claims, key, generation).Check(ctx); err != nil {
		return nil
	}
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	s := d.Store.WithTx(tx)
	ef, err := s.GetEffect(ctx, tenant, effectID)
	if err != nil {
		return err
	}
	switch ef.Status {
	case store.EffectDone, store.EffectFailed, store.EffectRefused:
		return nil
	}
	conv, err := s.LockConversation(ctx, tenant, ef.ConversationID)
	if err != nil {
		return err
	}
	if ef.Generation != conv.Generation {
		stale := fmt.Sprintf("stale_generation:%d->%d", ef.Generation, conv.Generation)
		if err := s.SetEffectOutcome(ctx, tenant, effectID, store.EffectUnknown, stale); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return enqueueReconcile(ctx, d, tenant, jobs.SubjectEffect, effectID)
	}
	switch outcome.Status {
	case store.EffectDone, store.EffectFailed:
		if err := s.SetEffectOutcome(ctx, tenant, effectID, outcome.Status, outcome.OutcomeRef); err != nil {
			return err
		}
		if outcome.ReceiptID != "" {
			if err := w.recordReceipt(ctx, s, tenant, runID, convID, outcome.ReceiptID); err != nil {
				return err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return d.Claims.Complete(ctx, key, encodeOutcome(outcome.Status, outcome.OutcomeRef))
	case store.EffectUnknown:
		if err := s.SetEffectOutcome(ctx, tenant, effectID, store.EffectUnknown, outcome.OutcomeRef); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return enqueueReconcile(ctx, d, tenant, jobs.SubjectEffect, effectID)
	default:
		return errors.New("worker: executor returned unknown status " + outcome.Status)
	}
}

// recordReceipt files the effect audit receipt (D-P4-05 owns richer
// digest binding; the worker records run/policy/knowledge linkage)
// inside the caller's record transaction.
func (w *ExecuteWorker) recordReceipt(ctx context.Context, s *store.Store, tenant, runID, convID, receiptID string) error {
	digests := []byte("{}")
	if convID != "" {
		if conv, err := s.GetConversation(ctx, tenant, convID); err == nil {
			digests, _ = json.Marshal(map[string]string{
				"run": runID, "policy": conv.PolicyDigest, "knowledge": conv.KnowledgeDigest,
			})
		}
	}
	_, err := s.RecordReceipt(ctx, tenant, receiptID, store.ReceiptEffect, store.ReceiptLive, digests, "core-worker")
	if errors.Is(err, store.ErrAlreadyExists) {
		return nil
	}
	return err
}
