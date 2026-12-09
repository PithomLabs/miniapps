package reconcile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
)

// RecoveryMaxAttempts bounds recorded recovery evaluations per subject.
// Anti-churn backstop, not a semantic limit: legitimate flows mint a
// handful of records (one recovery cycle per episode); an infinite
// recovery loop hits this within hours and goes terminal with
// ReconcileRecoveryExhausted evidence instead of minting records and
// jobs forever. Deferred UNKNOWN evaluations record nothing and are
// unaffected (insufficient evidence stays UNKNOWN per the stale
// observation-first rule; run deadlines backstop those).
const RecoveryMaxAttempts = 25

// Reconciler implements worker.SubjectReconciler: UNKNOWN effects and
// notifications resolve through provider evidence evaluated in K6
// vocabulary, and pending/queued subjects with expired undecided
// claims recover through adoption-first claim recovery (R1). Terminal
// resolutions record + decide; authorized retries re-enqueue
// execution; everything else defers (River retry) with its evidence
// recorded. Nothing here executes providers blindly and nothing
// re-executes without qualifying evidence.
type Reconciler struct {
	Pool     *pgxpool.Pool
	Store    *store.Store
	Claims   idempotency.Store
	Provider Provider
	Client   *riverqueue.Client[pgx.Tx]
	Auth     t1river.TenantAuth
	// AdoptTTL bounds quiescence adoptions (auth-absent path only).
	AdoptTTL time.Duration
}

// Compile-time seam conformance.
var _ worker.SubjectReconciler = (*Reconciler)(nil)

func (r *Reconciler) adoptTTL() time.Duration {
	if r.AdoptTTL > 0 {
		return r.AdoptTTL
	}
	return time.Minute
}

// adoptedClaim carries a recovery adoption the evidence path must
// reuse as its quiescence proof (never a second adoption against the
// live lease — acceptance constraint 1).
type adoptedClaim struct {
	generation int64
}

// ReconcileEffect implements worker.SubjectReconciler.
func (r *Reconciler) ReconcileEffect(ctx context.Context, tenant, effectID string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	ef, err := r.Store.GetEffect(ctx, tenant, effectID)
	if err != nil {
		return zero, err
	}
	key := idempotency.Key{Tenant: tenant, Namespace: worker.EffectClaimNamespace, Key: ef.IdempotencyKey}
	switch ef.Status {
	case store.EffectUnknown:
		conv, err := r.Store.GetConversation(ctx, tenant, ef.ConversationID)
		if err != nil {
			return zero, err
		}
		if ef.Generation != conv.Generation {
			return r.resolveStale(ctx, tenant, ef, key, nil)
		}
		params := map[string]string{"kind": ef.Kind, "idempotency_key": ef.IdempotencyKey}
		return r.resolve(ctx, tenant, jobs.SubjectEffect, effectID, key, params, store.EffectDone, store.EffectFailed,
			func() error {
				_, err := t1river.Enqueue(ctx, r.Client, r.Auth, tenant, &jobs.ExecuteArgs{
					TenantArgs: &t1river.TenantArgs{}, EffectID: effectID,
				}, nil)
				return err
			}, nil)
	case store.EffectPending, store.EffectAuthorized:
		return r.recoverEffect(ctx, tenant, ef, key)
	default:
		return zero, fmt.Errorf("reconcile: effect %s is %s, not unknown", effectID, ef.Status)
	}
}

// ReconcileNotification implements worker.SubjectReconciler.
func (r *Reconciler) ReconcileNotification(ctx context.Context, tenant, notifID string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	n, err := r.Store.GetNotification(ctx, tenant, notifID)
	if err != nil {
		return zero, err
	}
	key := idempotency.Key{Tenant: tenant, Namespace: worker.NotifyClaimNamespace, Key: notifID}
	switch n.Status {
	case "unknown":
		params := map[string]string{"dest": n.Dest, "body_digest": n.BodyDigest}
		return r.resolve(ctx, tenant, jobs.SubjectNotification, notifID, key, params, "delivered", "failed",
			func() error {
				_, err := t1river.Enqueue(ctx, r.Client, r.Auth, tenant, &jobs.NotifyArgs{
					TenantArgs: &t1river.TenantArgs{}, NotificationID: notifID,
				}, nil)
				return err
			}, nil)
	case "queued":
		return r.recoverNotification(ctx, tenant, n, key)
	default:
		return zero, fmt.Errorf("reconcile: notification %s is %s, not unknown", notifID, n.Status)
	}
}

// recoverEffect runs R1 claim recovery for a pending/authorized effect
// whose claim the worker observed expired and undecided. Ordering is
// the whole proof (ADR-0001 remediation amendment): dedup-check, then
// K6 Adopt with NO database lock held (only adoption kills the zombie
// generation — fence checks are generation-only, so lease expiry
// alone invalidates nothing), then lock the effect row and re-read.
// Still pending ⇒ the authorize transaction provably never committed
// (its flip is inside the tx the lock serialized against), so no
// provider call ran and an evidence-free authorized-retry for the NEW
// generation is sound. Authorized (or raced-to-unknown) ⇒ ambiguity:
// abandon the fast path for provider-evidence reconciliation that
// reuses this adoption as its quiescence proof.
func (r *Reconciler) recoverEffect(ctx context.Context, tenant string, ef *store.Effect, key idempotency.Key) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	cur, err := r.Claims.Lookup(ctx, key)
	if err != nil {
		if errors.Is(err, idempotency.ErrNoClaim) {
			return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
		}
		return zero, err
	}
	if cur.Completed || cur.Failed {
		return r.convergeDecided(ctx, tenant, jobs.SubjectEffect, ef.ID)
	}
	if time.Until(cur.LeaseUntil) > 0 {
		// Live lease: a holder owns progress (possibly our own
		// adoption from a sibling evaluation). Defer; bounded.
		return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
	}
	// Best-effort dedup: a standing authorized-retry for the live
	// generation only needs its requeue, not another adoption. The
	// conditional Adopt below stays the correctness backstop for
	// racers that both miss here (single winner).
	if rec, rerr := r.Store.LatestReconcile(ctx, tenant, jobs.SubjectEffect, ef.ID); rerr == nil &&
		rec.EvidenceType == store.ReconcileAuthorizedRetry && rec.Generation == cur.Generation {
		if err := r.requeueExecute(ctx, tenant, ef.ID); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
	} else if rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
		return zero, rerr
	}
	adopted, err := r.Claims.Adopt(ctx, key, r.adoptTTL())
	if err != nil {
		if errors.Is(err, idempotency.ErrAlreadyDecided) {
			return r.convergeDecided(ctx, tenant, jobs.SubjectEffect, ef.ID)
		}
		return zero, fmt.Errorf("reconcile: quiescence not established: %w", err)
	}
	pre := &adoptedClaim{generation: adopted.Generation}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	locked, err := r.Store.WithTx(tx).LockEffect(ctx, tenant, ef.ID)
	if err != nil {
		return zero, err
	}
	switch locked.Status {
	case store.EffectPending:
		if err := tx.Commit(ctx); err != nil {
			return zero, err
		}
		return r.grantFastRetry(ctx, tenant, ef, key, pre)
	case store.EffectAuthorized, store.EffectUnknown:
		if err := tx.Commit(ctx); err != nil {
			return zero, err
		}
		return r.resolveEvidence(ctx, tenant, locked, key, pre)
	default:
		// Terminal raced in after the worker's read: converge on it
		// (re-applying the same terminal values is idempotent).
		_ = tx.Rollback(ctx)
		return r.convergeDecided(ctx, tenant, jobs.SubjectEffect, ef.ID)
	}
}

// recoverNotification runs R1 claim recovery for a queued notification:
// same adoption-first ordering as effects, but NEVER the evidence-free
// fast path — queued is ambiguous (the send may have run), so recovery
// always goes through provider evidence. The post-adoption re-read is a
// plain read, not a lock: no transaction flips notification state the
// way authorize flips effects, and after our adoption no zombie can
// record (its fence fails), so the row is stable for us by generation.
func (r *Reconciler) recoverNotification(ctx context.Context, tenant string, n *store.Notification, key idempotency.Key) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	cur, err := r.Claims.Lookup(ctx, key)
	if err != nil {
		if errors.Is(err, idempotency.ErrNoClaim) {
			return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
		}
		return zero, err
	}
	if cur.Completed || cur.Failed {
		return r.convergeDecided(ctx, tenant, jobs.SubjectNotification, n.ID)
	}
	if time.Until(cur.LeaseUntil) > 0 {
		return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
	}
	if rec, rerr := r.Store.LatestReconcile(ctx, tenant, jobs.SubjectNotification, n.ID); rerr == nil &&
		rec.EvidenceType == store.ReconcileAuthorizedRetry && rec.Generation == cur.Generation {
		if err := r.requeueNotify(ctx, tenant, n.ID); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
	} else if rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
		return zero, rerr
	}
	adopted, err := r.Claims.Adopt(ctx, key, r.adoptTTL())
	if err != nil {
		if errors.Is(err, idempotency.ErrAlreadyDecided) {
			return r.convergeDecided(ctx, tenant, jobs.SubjectNotification, n.ID)
		}
		return zero, fmt.Errorf("reconcile: quiescence not established: %w", err)
	}
	pre := &adoptedClaim{generation: adopted.Generation}
	fresh, err := r.Store.GetNotification(ctx, tenant, n.ID)
	if err != nil {
		return zero, err
	}
	switch fresh.Status {
	case "queued", "unknown":
		params := map[string]string{"dest": fresh.Dest, "body_digest": fresh.BodyDigest}
		return r.resolve(ctx, tenant, jobs.SubjectNotification, n.ID, key, params, "delivered", "failed",
			func() error { return r.requeueNotify(ctx, tenant, n.ID) }, pre)
	default:
		return r.convergeDecided(ctx, tenant, jobs.SubjectNotification, n.ID)
	}
}

// grantFastRetry records the evidence-free authorized-retry for a
// still-pending effect (non-execution proven by the locked re-read)
// and requeues execution, unless the recovery backstop is hit.
func (r *Reconciler) grantFastRetry(ctx context.Context, tenant string, ef *store.Effect, key idempotency.Key, pre *adoptedClaim) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	opKey := idempotency.ProviderKey(tenant, key.Namespace, key.Key)
	over, err := r.overBudget(ctx, tenant, jobs.SubjectEffect, ef.ID)
	if err != nil {
		return zero, err
	}
	if over {
		return r.terminalForExhaustion(ctx, tenant, ef, opKey)
	}
	if err := r.record(ctx, tenant, jobs.SubjectEffect, ef.ID, opKey,
		store.ReconcileAuthorizedRetry, "no-provider-query: pending + locked re-read proves authorize never committed",
		"evidence-free retry authorized", pre.generation); err != nil {
		return zero, err
	}
	if err := r.requeueExecute(ctx, tenant, ef.ID); err != nil {
		return zero, err
	}
	return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
}

// resolveEvidence runs the provider-evidence path for an ambiguous
// subject (authorized/unknown effect, queued/unknown notification)
// reusing a recovery adoption as its quiescence proof.
func (r *Reconciler) resolveEvidence(ctx context.Context, tenant string, ef *store.Effect, key idempotency.Key, pre *adoptedClaim) (worker.ReconcileResolution, error) {
	if ef.Status == store.EffectUnknown {
		conv, err := r.Store.GetConversation(ctx, tenant, ef.ConversationID)
		if err != nil {
			var zero worker.ReconcileResolution
			return zero, err
		}
		if ef.Generation != conv.Generation {
			return r.resolveStale(ctx, tenant, ef, key, pre)
		}
	}
	params := map[string]string{"kind": ef.Kind, "idempotency_key": ef.IdempotencyKey}
	return r.resolve(ctx, tenant, jobs.SubjectEffect, ef.ID, key, params, store.EffectDone, store.EffectFailed,
		func() error { return r.requeueExecute(ctx, tenant, ef.ID) }, pre)
}

// resolveStale reconciles a stale UNKNOWN effect observation-first
// (acceptance constraint 2): applied ⇒ done; confirmed terminal
// failure ⇒ failed; authoritative absence with proven quiescence plus
// stale generation ⇒ refused; anything less ⇒ stays UNKNOWN. A stale
// effect is NEVER re-executed — not even on idempotent-safe evidence,
// which only permits retry, never confirms outcome.
func (r *Reconciler) resolveStale(ctx context.Context, tenant string, ef *store.Effect, key idempotency.Key, pre *adoptedClaim) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	opKey := idempotency.ProviderKey(tenant, key.Namespace, key.Key)
	params := map[string]string{"kind": ef.Kind, "idempotency_key": ef.IdempotencyKey}
	t, err := r.Provider.Query(ctx, Query{
		Tenant: tenant, Namespace: key.Namespace, Op: jobs.SubjectEffect,
		Key: opKey, Params: params,
	})
	if err != nil {
		return zero, err
	}
	if t.Applied {
		if err := r.record(ctx, tenant, jobs.SubjectEffect, ef.ID, opKey, store.ReconcileApplied, t.Raw, "provider-confirmed applied", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: store.EffectDone, OutcomeRef: t.Ref}, nil
	}
	if t.TerminalFailure {
		if err := r.record(ctx, tenant, jobs.SubjectEffect, ef.ID, opKey, store.ReconcileTerminal, t.Raw, "provider-terminal refusal", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: store.EffectFailed, OutcomeRef: t.Ref}, nil
	}
	if t.Type == idempotency.EvidenceAuthoritativeAbsent {
		if pre == nil {
			if _, err := r.Claims.Adopt(ctx, key, r.adoptTTL()); err != nil {
				if errors.Is(err, idempotency.ErrAlreadyDecided) {
					return r.convergeDecided(ctx, tenant, jobs.SubjectEffect, ef.ID)
				}
				return zero, fmt.Errorf("reconcile: quiescence not established: %w", err)
			}
		}
		if err := r.record(ctx, tenant, jobs.SubjectEffect, ef.ID, opKey, store.ReconcileStaleRefused, t.Raw, "provider-absent + quiescence + stale generation: refused without execution", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: store.EffectRefused, OutcomeRef: t.Ref}, nil
	}
	// Insufficient evidence (including idempotent-safe, which permits
	// retry but proves nothing, and retry is forbidden for stale):
	// stays UNKNOWN. Bounded River retries, then the sweep re-reaps.
	return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
}

// resolve runs one UNKNOWN subject through query → evaluate → apply.
// Terminal paths decide the K6 key; retry paths leave it undecided.
// resolve evaluates one UNKNOWN subject. The reconciler records,
// decides K6 keys, and requeues; the WORKER applies resolutions to
// domain rows (single writer per row kind — never both). When pre is
// non-nil the caller already adopted: reuse it as the quiescence
// proof (no second adoption against the live lease) and bind the
// retry record to its generation.
func (r *Reconciler) resolve(ctx context.Context, tenant, subjectType, subjectID string, key idempotency.Key, params map[string]string, doneStatus, failedStatus string, requeue func() error, pre *adoptedClaim) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	opKey := idempotency.ProviderKey(tenant, key.Namespace, key.Key)
	t, err := r.Provider.Query(ctx, Query{
		Tenant: tenant, Namespace: key.Namespace, Op: subjectType,
		Key: opKey, Params: params,
	})
	if err != nil {
		return zero, err
	}
	// Terminal paths deliberately do NOT Complete the execution key:
	// only executors decide keys. Late duplicates route through
	// reconcile (adoptOrDefer finds no authorized-retry record) and
	// converge on the terminal domain row. Stale leases expire
	// harmlessly; nothing replays from them.
	if t.Applied {
		if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileApplied, t.Raw, "provider-confirmed applied", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: doneStatus, OutcomeRef: t.Ref}, nil
	}
	if t.TerminalFailure {
		if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileTerminal, t.Raw, "provider-terminal refusal", 0); err != nil {
			return zero, err
		}
		return worker.ReconcileResolution{Status: failedStatus, OutcomeRef: t.Ref}, nil
	}
	// Ambiguous: quiescence for auth-absent via adoption (proves expiry
	// + advances the fence in one conditional statement), or reuse of
	// the caller's recovery adoption.
	fenceAdvanced, leaseExpired := false, false
	if pre != nil {
		fenceAdvanced, leaseExpired = true, true
	} else if t.Type == idempotency.EvidenceAuthoritativeAbsent {
		if _, err := r.Claims.Adopt(ctx, key, r.adoptTTL()); err != nil {
			// Held elsewhere or already decided: not quiescent now.
			// Already-decided converges via the domain row below.
			if errors.Is(err, idempotency.ErrAlreadyDecided) {
				return r.convergeDecided(ctx, tenant, subjectType, subjectID)
			}
			return zero, fmt.Errorf("reconcile: quiescence not established: %w", err)
		}
		fenceAdvanced, leaseExpired = true, true
	}
	n, err := r.Store.CountReconcileAttempts(ctx, tenant, subjectType, subjectID)
	if err != nil {
		return zero, err
	}
	ev := idempotency.ReconcileEvidence{
		Provider: r.Provider.Name(), Key: opKey,
		Type: t.Type, Transcript: t.Raw, Attestation: t.Attestation,
	}
	rec, err := ev.Evaluate(idempotency.ReconcileInput{
		Tenant: tenant, Namespace: key.Namespace, Op: subjectType,
		ProviderCaps: r.Provider.Capabilities(), Params: params,
		CurrentAttempt: n + 1, FenceAdvanced: fenceAdvanced, LeaseExpired: leaseExpired,
	})
	if err != nil {
		_ = r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileRefused, t.Raw, err.Error(), 0)
		return zero, fmt.Errorf("reconcile: evidence refused: %w", err)
	}
	// Recovery backstop: no further re-execution grants past the
	// budget — terminal with history instead of churning.
	over, err := r.overBudget(ctx, tenant, subjectType, subjectID)
	if err != nil {
		return zero, err
	}
	if over {
		return r.terminalForOverBudget(ctx, tenant, subjectType, subjectID, opKey, t.Raw)
	}
	// Authorized: bind the record to the live generation (single-use;
	// UNKNOWN implies a live claim — executors claim before recording
	// ambiguity, so a missing key is a loud invariant break, not a
	// defaultable case). A recovery adoption binds to its own
	// generation instead of re-reading the key.
	bindGen := int64(0)
	if pre != nil {
		bindGen = pre.generation
	} else {
		cur, err := r.Claims.Lookup(ctx, key)
		if err != nil {
			return zero, fmt.Errorf("reconcile: live claim required: %w", err)
		}
		bindGen = cur.Generation
	}
	if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileAuthorizedRetry, t.Raw, rec, bindGen); err != nil {
		return zero, err
	}
	if err := requeue(); err != nil {
		return zero, err
	}
	return worker.ReconcileResolution{RetryAfter: time.Minute}, nil
}

// overBudget reports whether a subject exhausted its recovery budget.
func (r *Reconciler) overBudget(ctx context.Context, tenant, subjectType, subjectID string) (bool, error) {
	n, err := r.Store.CountReconcileAttempts(ctx, tenant, subjectType, subjectID)
	if err != nil {
		return false, err
	}
	return n >= RecoveryMaxAttempts, nil
}

// terminalForOverBudget ends a subject whose recovery budget is spent:
// failed with ReconcileRecoveryExhausted evidence — or refused with
// ReconcileStaleRefused when the effect is stale (stale effects are
// never executed, so they must not fail as if attempted).
func (r *Reconciler) terminalForOverBudget(ctx context.Context, tenant, subjectType, subjectID, opKey, transcript string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	if subjectType == jobs.SubjectEffect {
		ef, err := r.Store.GetEffect(ctx, tenant, subjectID)
		if err != nil {
			return zero, err
		}
		conv, err := r.Store.GetConversation(ctx, tenant, ef.ConversationID)
		if err != nil {
			return zero, err
		}
		if ef.Generation != conv.Generation {
			eval := "recovery budget exhausted while stale: refused without execution"
			if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileStaleRefused, transcript, eval, 0); err != nil {
				return zero, err
			}
			return worker.ReconcileResolution{Status: store.EffectRefused, OutcomeRef: "recovery-exhausted-stale"}, nil
		}
	}
	eval := "recovery budget exhausted: failed with history instead of churning"
	if err := r.record(ctx, tenant, subjectType, subjectID, opKey, store.ReconcileRecoveryExhausted, transcript, eval, 0); err != nil {
		return zero, err
	}
	if subjectType == jobs.SubjectEffect {
		return worker.ReconcileResolution{Status: store.EffectFailed, OutcomeRef: "recovery-exhausted"}, nil
	}
	return worker.ReconcileResolution{Status: "failed", OutcomeRef: "recovery-exhausted"}, nil
}

// terminalForExhaustion ends a fast-path subject whose recovery budget
// is already spent (same vocabulary as terminalForOverBudget).
func (r *Reconciler) terminalForExhaustion(ctx context.Context, tenant string, ef *store.Effect, opKey string) (worker.ReconcileResolution, error) {
	return r.terminalForOverBudget(ctx, tenant, jobs.SubjectEffect, ef.ID, opKey, "fast-path budget check")
}

// convergeDecided maps an already-decided execution key to the live
// domain outcome (terminal rows win; anything else defers).
func (r *Reconciler) convergeDecided(ctx context.Context, tenant, subjectType, subjectID string) (worker.ReconcileResolution, error) {
	var zero worker.ReconcileResolution
	if subjectType == jobs.SubjectEffect {
		ef, err := r.Store.GetEffect(ctx, tenant, subjectID)
		if err != nil {
			return zero, err
		}
		switch ef.Status {
		case store.EffectDone:
			return worker.ReconcileResolution{Status: store.EffectDone, OutcomeRef: ef.OutcomeRef}, nil
		case store.EffectFailed:
			return worker.ReconcileResolution{Status: store.EffectFailed, OutcomeRef: ef.OutcomeRef}, nil
		case store.EffectRefused:
			// Preserve terminal truth: re-applying refused must not
			// rewrite it to failed (the worker applies refused
			// verbatim since the R2 stale-terminal path).
			return worker.ReconcileResolution{Status: store.EffectRefused, OutcomeRef: ef.OutcomeRef}, nil
		default:
			return zero, fmt.Errorf("reconcile: key decided but domain still %s", ef.Status)
		}
	}
	n, err := r.Store.GetNotification(ctx, tenant, subjectID)
	if err != nil {
		return zero, err
	}
	switch n.Status {
	case "delivered", "failed":
		// Domain-native vocabulary (the worker applies these verbatim).
		return worker.ReconcileResolution{Status: n.Status, OutcomeRef: n.ProviderRef}, nil
	default:
		return zero, fmt.Errorf("reconcile: key decided but domain still %s", n.Status)
	}
}

// requeueExecute re-enqueues one effect execution (convergent keys).
func (r *Reconciler) requeueExecute(ctx context.Context, tenant, effectID string) error {
	_, err := t1river.Enqueue(ctx, r.Client, r.Auth, tenant, &jobs.ExecuteArgs{
		TenantArgs: &t1river.TenantArgs{}, EffectID: effectID,
	}, nil)
	return err
}

// requeueNotify re-enqueues one notification send (convergent keys).
func (r *Reconciler) requeueNotify(ctx context.Context, tenant, notifID string) error {
	_, err := t1river.Enqueue(ctx, r.Client, r.Auth, tenant, &jobs.NotifyArgs{
		TenantArgs: &t1river.TenantArgs{}, NotificationID: notifID,
	}, nil)
	return err
}

func (r *Reconciler) record(ctx context.Context, tenant, subjectType, subjectID, opKey, kind, transcript, evaluation string, generation int64) error {
	id, err := store.NewID("rc")
	if err != nil {
		return err
	}
	_, err = r.Store.RecordReconcile(ctx, tenant, id, subjectType, subjectID,
		r.Provider.Name(), opKey, kind, transcript, evaluation, generation)
	return err
}
