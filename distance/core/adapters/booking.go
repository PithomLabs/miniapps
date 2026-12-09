package adapters

import (
	"context"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// BookingExecutor implements worker.EffectExecutor for kind "book":
// it drives a Core booking row through hold/confirm/expiry against a
// calendar provider. The effect must name its subject
// (booking/<id>); unknown kinds and missing subjects fail explicitly
// (domain failures, never silent skips).
type BookingExecutor struct {
	Store *store.Store
	// Cal is the provider seam (interface, never a concrete fake:
	// production Core must not import fixture packages).
	Cal Calendar
	Now func() time.Time
}

// Compile-time seam conformance.
var _ worker.EffectExecutor = (*BookingExecutor)(nil)

func (e *BookingExecutor) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

// Execute implements worker.EffectExecutor.
func (e *BookingExecutor) Execute(ctx context.Context, tenant string, ef *store.Effect) (worker.ExecOutcome, error) {
	fail := func(ref string) (worker.ExecOutcome, error) {
		return worker.ExecOutcome{Status: store.EffectFailed, OutcomeRef: ref}, nil
	}
	if ef.Kind != "book" {
		return fail("unknown-effect-kind:" + ef.Kind)
	}
	if ef.SubjectType != "booking" || ef.SubjectID == "" {
		return fail("missing-subject")
	}
	bk, err := e.Store.GetBooking(ctx, tenant, ef.SubjectID)
	if err != nil {
		return fail("booking-missing")
	}
	// Expired holds release the provider slot and fail terminally
	// (re-proposal books a fresh slot; never resurrect expiry).
	if bk.HasHoldExpiry && !e.now().Before(bk.HoldExpiresAt) {
		_ = e.Cal.Cancel(bk.Resource, bk.SlotStart, ef.IdempotencyKey)
		if err := e.Store.SetBookingStatus(ctx, tenant, bk.ID, store.BookingExpired, bk.ProviderRef); err != nil {
			return fail("booking-expire-failed")
		}
		return fail("hold-expired")
	}
	slot, err := e.Cal.Hold(bk.Resource, bk.SlotStart, bk.ConversationID, ef.IdempotencyKey)
	if err != nil {
		return fail(fmt.Sprintf("provider-hold-refused:%v", err))
	}
	// Already-confirmed under our key converges (replay after a crash
	// between provider-confirm and row write must not mismatch-fail):
	// Confirm is NOT idempotent per the calendar contract, so replays
	// go Hold-first and skip Confirm when already confirmed — never
	// blind re-Confirm.
	if slot.State != StateConfirmed {
		if _, err := e.Cal.Confirm(bk.Resource, bk.SlotStart, bk.ConversationID, ef.IdempotencyKey); err != nil {
			// Confirmation outcome unknown: the provider may have
			// committed though the response was lost (timeout,
			// crash, or a concurrent confirm under our key).
			// Observe (read-only) instead of assuming failure:
			// confirmed under our key converges done; anything
			// else stays UNKNOWN for provider-state
			// reconciliation. NEVER blind-cancel here — cancelling
			// would release a booking that may already be
			// confirmed. Cancel happens only with authoritative
			// non-application evidence (row-expiry abandonment
			// above, per the accepted D-P4-07 expiry decision).
			if cur, oerr := e.Cal.Inspect(bk.Resource, bk.SlotStart, ef.IdempotencyKey); oerr == nil && cur.State == StateConfirmed {
				slot = cur
			} else {
				return worker.ExecOutcome{Status: store.EffectUnknown, OutcomeRef: "confirm-ambiguous"}, nil
			}
		}
	}
	ref := fmt.Sprintf("%s|%s|%s", slot.Resource, slot.Start.UTC().Format(time.RFC3339), ef.IdempotencyKey)
	if err := e.Store.SetBookingStatus(ctx, tenant, bk.ID, store.BookingConfirmed, ref); err != nil {
		return fail("booking-confirm-failed")
	}
	return worker.ExecOutcome{Status: store.EffectDone, OutcomeRef: ref}, nil
}
