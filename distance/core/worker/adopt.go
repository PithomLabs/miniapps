package worker

import (
	"context"
	"errors"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// adoptOrDefer resolves an expired, undecided execution claim — the
// ADR-0001 adopt path. The previous holder may have run the provider,
// so adoption executes ONLY with a recorded authorized-retry naming
// this exact K6 generation (single-use binding); otherwise it routes
// to reconciliation and defers.
//
// Returns (proceed, generation, replay, err):
//   - proceed=true: adopted with evidence; caller continues as owner.
//   - replay != nil: key decided meanwhile; caller replays it.
//   - all zero + nil error: deferred to reconciliation; caller returns nil.
//   - err: real failure; caller returns it for River retry.
func adoptOrDefer(ctx context.Context, d *Deps, tenant, subjectType, subjectID string, key idempotency.Key) (bool, int64, *idempotency.Outcome, error) {
	cur, err := d.Claims.Lookup(ctx, key)
	if err != nil {
		return false, 0, nil, err
	}
	if cur.Completed || cur.Failed {
		out := cur
		return false, 0, &out, nil
	}
	rec, err := d.Store.LatestReconcile(ctx, tenant, subjectType, subjectID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, 0, nil, err
	}
	if err == nil && rec.EvidenceType == store.ReconcileAuthorizedRetry && rec.Generation == cur.Generation {
		adopted, err := d.Claims.Adopt(ctx, key, d.leaseTTL())
		if err != nil {
			if errors.Is(err, idempotency.ErrAlreadyDecided) {
				out, lerr := d.Claims.Lookup(ctx, key)
				if lerr != nil {
					return false, 0, nil, lerr
				}
				return false, 0, &out, nil
			}
			return false, 0, nil, err
		}
		return true, adopted.Generation, nil, nil
	}
	// No qualifying authorization: route to reconciliation (convergent
	// keys make duplicate routes harmless) and defer.
	if err := enqueueReconcile(ctx, d, tenant, subjectType, subjectID); err != nil {
		return false, 0, nil, err
	}
	return false, 0, nil, nil
}

// enqueueReconcile schedules one reconcile job for a subject.
func enqueueReconcile(ctx context.Context, d *Deps, tenant, subjectType, subjectID string) error {
	rec := &jobs.ReconcileArgs{
		TenantArgs:  &t1river.TenantArgs{},
		SubjectType: subjectType,
		SubjectID:   subjectID,
	}
	_, err := t1river.Enqueue(ctx, d.Client, d.Auth, tenant, rec, nil)
	return err
}
