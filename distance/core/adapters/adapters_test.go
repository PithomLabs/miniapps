package adapters

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/kernel/idempotency"
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
	"github.com/PithomLabs/miniapps/distance/core/reconcile"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/PithomLabs/miniapps/distance/fakes/calendar"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
)

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
	idSeq    atomic.Int64
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := db.Migrate(ctx, dsn); err != nil {
			poolErr = err
			return
		}
		pool, poolErr = pgxpool.New(ctx, dsn)
	})
	if poolErr != nil {
		t.Fatalf("pool: %v", poolErr)
	}
	return pool
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// calSeam adapts the P2 calendar fake to the Core-owned Calendar
// seam. The shim lives in test code only: production Core depends
// on the Calendar interface, never on distance/fakes (role-guard
// enforced). The adapter tests still exercise the canonical P2
// fake semantics through the seam, so the seam is proven against
// the same double the rest of the suite uses.
type calSeam struct{ f *calendar.Fake }

var _ Calendar = calSeam{}

func (c calSeam) Hold(resource string, start time.Time, contactRef, key string) (CalSlot, error) {
	s, err := c.f.Hold(resource, start, contactRef, key)
	return CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

func (c calSeam) Confirm(resource string, start time.Time, contactRef, key string) (CalSlot, error) {
	s, err := c.f.Confirm(resource, start, contactRef, key)
	return CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

func (c calSeam) Cancel(resource string, start time.Time, key string) error {
	return c.f.Cancel(resource, start, key)
}

func (c calSeam) Inspect(resource string, start time.Time, key string) (CalSlot, error) {
	s, err := c.f.Inspect(resource, start, key)
	return CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

// TestCalendarSeamVocabulary pins the seam vocabulary to the P2
// fake's: if either side renames "confirmed", the seam must be
// updated deliberately, never drift into double-booking.
func TestCalendarSeamVocabulary(t *testing.T) {
	if StateConfirmed != calendar.StateConfirmed {
		t.Fatalf("seam drift: adapters=%q fake=%q", StateConfirmed, calendar.StateConfirmed)
	}
}

func mk(t *testing.T, prefix string) string {
	t.Helper()
	n := idSeq.Add(1)
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, t.Name())
	return fmt.Sprintf("%s_%s_%d", prefix, name, n)
}

func fixtureConv(t *testing.T, s *store.Store) (tenant, conv string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tenant = mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tenant, "t"); err != nil {
		t.Fatal(err)
	}
	pr := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, pr, "p"); err != nil {
		t.Fatal(err)
	}
	ct := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, ct, "c"); err != nil {
		t.Fatal(err)
	}
	conv = mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, conv, pr, ct); err != nil {
		t.Fatal(err)
	}
	return tenant, conv
}

// TestBookingConfirmCrashConverges is the crash-shape twin of the
// HoldConfirm replay: the provider confirmed under our key but the
// booking row was never updated (crash between provider-confirm and
// row write). Re-execution must converge via the Hold-first state
// check — never blind re-Confirm (which the contract refuses).
func TestBookingConfirmCrashConverges(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	// The lost attempt: hold + confirm reached the provider, then the
	// worker died before touching the booking row.
	if _, err := cal.Hold(bk.Resource, slot, bk.ConversationID, key); err != nil {
		t.Fatal(err)
	}
	if _, err := cal.Confirm(bk.Resource, slot, bk.ConversationID, key); err != nil {
		t.Fatal(err)
	}
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectDone {
		t.Fatalf("crash replay: %+v (must converge, never mismatch-fail)", out)
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status != store.BookingConfirmed || got.ProviderRef == "" {
		t.Fatalf("booking: %+v %v", got, err)
	}
}

// probeCal wraps a Calendar with fault injection + a Cancel counter.
// loseResponse: the first delegated Confirm commits, then reports a
// lost response (transport-style error). inspectFault: Inspect fails
// while set (transient observation outage). reenter: invoked inside
// the first Confirm before delegating (deterministic overlap without
// goroutines). Every Cancel is counted (must stay zero on all
// ambiguity paths).
type probeCal struct {
	Calendar
	cancels      atomic.Int64
	confirms     atomic.Int64
	loseResponse atomic.Bool
	inspectFault atomic.Bool
	reenter      func()
}

var _ Calendar = (*probeCal)(nil)

func (c *probeCal) Confirm(resource string, start time.Time, contactRef, key string) (CalSlot, error) {
	if c.confirms.Add(1) == 1 && c.reenter != nil {
		c.reenter()
	}
	s, err := c.Calendar.Confirm(resource, start, contactRef, key)
	if err == nil && c.loseResponse.CompareAndSwap(true, false) {
		return CalSlot{}, errors.New("probe: confirm response lost")
	}
	return s, err
}

func (c *probeCal) Cancel(resource string, start time.Time, key string) error {
	c.cancels.Add(1)
	return c.Calendar.Cancel(resource, start, key)
}

func (c *probeCal) Inspect(resource string, start time.Time, key string) (CalSlot, error) {
	if c.inspectFault.Load() {
		return CalSlot{}, errors.New("probe: observation unavailable")
	}
	return c.Calendar.Inspect(resource, start, key)
}

// TestBookingLostConfirmConvergesViaObservation: the provider commits
// the confirmation but the response is lost. The executor observes
// (read-only) instead of assuming failure: the committed slot is
// found, so it converges done — with no cancel (cancelling would
// undo the confirmed booking) and no false terminal failure. A
// replay then converges identically without re-confirming.
func TestBookingLostConfirmConvergesViaObservation(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	probe := &probeCal{Calendar: calSeam{cal}}
	probe.loseResponse.Store(true)
	ex := &BookingExecutor{Store: s, Cal: probe}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectDone {
		t.Fatalf("lost confirm: %+v (observation must converge done)", out)
	}
	if probe.cancels.Load() != 0 {
		t.Fatalf("cancels: %d (must never cancel around ambiguity)", probe.cancels.Load())
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status != store.BookingConfirmed || got.ProviderRef == "" {
		t.Fatalf("booking: %+v %v", got, err)
	}
	// Replay converges identically: no re-confirm, no cancel.
	out2, err := ex.Execute(ctx, tn, ef)
	if err != nil || out2.Status != store.EffectDone || out2.OutcomeRef != out.OutcomeRef {
		t.Fatalf("replay: %+v %v (must converge same ref)", out2, err)
	}
	if probe.cancels.Load() != 0 {
		t.Fatalf("cancels after replay: %d", probe.cancels.Load())
	}
}

// TestBookingUnobservableConfirmStaysUnknown: confirmation fails AND
// provider state cannot be observed (transient observation outage).
// This is genuine ambiguity: the executor must report UNKNOWN (never
// a terminal failure — the provider may have committed) and must NOT
// cancel. The booking row stays untouched for reconciliation.
func TestBookingUnobservableConfirmStaysUnknown(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	probe := &probeCal{Calendar: calSeam{cal}}
	probe.loseResponse.Store(true)
	probe.inspectFault.Store(true)
	ex := &BookingExecutor{Store: s, Cal: probe}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectUnknown {
		t.Fatalf("unobservable confirm: %+v (must be UNKNOWN, never terminal)", out)
	}
	if probe.cancels.Load() != 0 {
		t.Fatalf("cancels: %d (must never cancel on ambiguity)", probe.cancels.Load())
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status == store.BookingConfirmed {
		t.Fatalf("booking row moved on ambiguity: %+v %v", got, err)
	}
}

// TestBookingConcurrentConfirmConverges: two overlapping executions
// sharing one idempotency key (duplicate delivery). The loser's
// Confirm hits the winner's confirmation; it must converge to the
// SAME done outcome — never cancel the winner's booking, never fail.
// Overlap is deterministic via re-entrant Confirm (no goroutines,
// no timing).
func TestBookingConcurrentConfirmConverges(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	probe := &probeCal{Calendar: calSeam{cal}}
	ex := &BookingExecutor{Store: s, Cal: probe}
	var inner worker.ExecOutcome
	var innerErr error
	probe.reenter = func() {
		inner, innerErr = ex.Execute(ctx, tn, ef)
	}
	outer, err := ex.Execute(ctx, tn, ef)
	if err != nil || innerErr != nil {
		t.Fatalf("outer=%v inner=%v", err, innerErr)
	}
	if outer.Status != store.EffectDone || inner.Status != store.EffectDone {
		t.Fatalf("outer=%+v inner=%+v (both must converge done)", outer, inner)
	}
	if outer.OutcomeRef != inner.OutcomeRef {
		t.Fatalf("refs diverged: %q vs %q", outer.OutcomeRef, inner.OutcomeRef)
	}
	if probe.cancels.Load() != 0 {
		t.Fatalf("cancels: %d (loser must never cancel the winner)", probe.cancels.Load())
	}
	if probe.confirms.Load() != 2 {
		t.Fatalf("confirm attempts: %d (want exactly 2: winner + loser)", probe.confirms.Load())
	}
	got, _ := s.GetBooking(ctx, tn, bk.ID)
	if got.Status != store.BookingConfirmed {
		t.Fatalf("booking: %+v", got)
	}
}

// TestBookingUnknownReconcilesViaObservation: confirmation is lost AND
// executor-side observation is transiently out, so the executor
// reports UNKNOWN without cancelling. The REAL reconcile engine then
// observes (outage over) through a calendar-observing test Provider,
// finds the committed slot, and the worker applies done. The booking
// row converges via executor replay (mechanism demonstrated below).
// RESIDUAL R-BOOK-ROW: no production trigger re-drives the executor
// after a reconciled terminal today — that wiring
// (reconcile-driven replay or v3's engine-owned lifecycle) is future
// work, explicitly not smuggled in here. This test pins the current
// boundary: effect done, row pending until replayed.
func TestBookingUnknownReconcilesViaObservation(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	probe := &probeCal{Calendar: calSeam{cal}}
	probe.loseResponse.Store(true)
	probe.inspectFault.Store(true)
	ex := &BookingExecutor{Store: s, Cal: probe}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil || out.Status != store.EffectUnknown {
		t.Fatalf("unobservable confirm: %+v %v (must be UNKNOWN)", out, err)
	}
	if probe.cancels.Load() != 0 {
		t.Fatalf("cancels: %d (must never cancel on ambiguity)", probe.cancels.Load())
	}
	if err := s.SetEffectOutcome(ctx, tn, ef.ID, store.EffectUnknown, out.OutcomeRef); err != nil {
		t.Fatal(err)
	}
	probe.inspectFault.Store(false) // outage over: reconcile can observe

	eng := &reconcile.Reconciler{Store: s, Claims: idempotency.NewMemory(),
		Provider: &calObserveProvider{cal: cal, resource: bk.Resource, slot: slot, holder: bk.ConversationID}}
	rw := &worker.ReconcileWorker{Deps: &worker.Deps{Store: s, Reconciler: eng}}
	job := &riverqueue.Job[jobs.ReconcileArgs]{Args: jobs.ReconcileArgs{
		TenantArgs:  &t1river.TenantArgs{TenantID: tn},
		SubjectType: jobs.SubjectEffect, SubjectID: ef.ID,
	}}
	if err := rw.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	// Observation found the committed slot: effect done, no cancel.
	got, err := s.GetEffect(ctx, tn, ef.ID)
	if err != nil || got.Status != store.EffectDone {
		t.Fatalf("reconciled effect: %+v %v (want done)", got, err)
	}
	if probe.cancels.Load() != 0 {
		t.Fatalf("cancels: %d", probe.cancels.Load())
	}
	rec, err := s.LatestReconcile(ctx, tn, "effect", ef.ID)
	if err != nil || rec.EvidenceType != store.ReconcileApplied {
		t.Fatalf("record: %+v %v", rec, err)
	}
	// Residual R-BOOK-ROW pinned: the generic worker applies the
	// effect row only; the booking row converges on executor replay
	// (mechanism below), whose production trigger is future work.
	gotBk, _ := s.GetBooking(ctx, tn, bk.ID)
	if gotBk.Status == store.BookingConfirmed {
		t.Fatal("booking row confirmed without replay (residual changed — update this test deliberately)")
	}
	out2, err := ex.Execute(ctx, tn, ef)
	if err != nil || out2.Status != store.EffectDone {
		t.Fatalf("replay: %+v %v", out2, err)
	}
	gotBk, _ = s.GetBooking(ctx, tn, bk.ID)
	if gotBk.Status != store.BookingConfirmed {
		t.Fatalf("booking after replay: %+v", gotBk)
	}
}

// calObserveProvider is a calendar-observing reconcile Provider for
// tests: it answers from the fake's committed slot state (read-only)
// instead of scripts. Applied-path only — other evidence branches
// belong to the engine's own suite.
type calObserveProvider struct {
	cal      *calendar.Fake
	resource string
	slot     time.Time
	holder   string
}

func (c *calObserveProvider) Name() string { return "cal-observe" }

func (c *calObserveProvider) Capabilities() idempotency.IdempotencyKeys {
	return idempotency.IdempotencyNone
}

func (c *calObserveProvider) Query(_ context.Context, q reconcile.Query) (reconcile.Transcript, error) {
	// Converging Hold under our own key+holder: pure observation
	// when the slot is already decided (the probe drives only the
	// applied case; absent-path branches are engine-suite territory).
	s, err := c.cal.Hold(c.resource, c.slot, c.holder, q.Params["idempotency_key"])
	if err != nil {
		return reconcile.Transcript{}, errors.New("cal-observe: no slot state")
	}
	if s.State == calendar.StateConfirmed {
		return reconcile.Transcript{Raw: `{"observed":"confirmed"}`,
			Applied: true, Ref: "slot-confirmed"}, nil
	}
	return reconcile.Transcript{}, errors.New("cal-observe: slot not confirmed")
}

func TestBookingHoldConfirm(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectDone {
		t.Fatalf("outcome: %+v", out)
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status != store.BookingConfirmed || got.ProviderRef == "" {
		t.Fatalf("booking: %+v %v", got, err)
	}
	// Idempotent re-execution converges (same key replays the hold).
	out2, err := ex.Execute(ctx, tn, ef)
	if err != nil || out2.Status != store.EffectDone || out2.OutcomeRef != out.OutcomeRef {
		t.Fatalf("replay: %+v %v", out2, err)
	}
}

func TestBookingDoubleHoldRefused(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(72 * time.Hour)
	res := "room-" + mk(t, "r")
	mkBooked := func(t *testing.T) string {
		bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, res,
			slot, slot.Add(time.Hour), time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return bk.ID
	}
	bk1, bk2 := mkBooked(t), mkBooked(t)
	cal := &calendar.Fake{}
	cal.Seed(res, []time.Time{slot}, time.Hour)
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	mkEff := func(t *testing.T, bk string) *store.Effect {
		ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk); err != nil {
			t.Fatal(err)
		}
		ef, err = s.GetEffect(ctx, tn, ef.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ef
	}
	if out, err := ex.Execute(ctx, tn, mkEff(t, bk1)); err != nil || out.Status != store.EffectDone {
		t.Fatalf("first: %+v %v", out, err)
	}
	// Same slot, different booking + key: provider refuses.
	out, err := ex.Execute(ctx, tn, mkEff(t, bk2))
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectFailed {
		t.Fatalf("double-hold: %+v (must refuse, never double-book)", out)
	}
	got, _ := s.GetBooking(ctx, tn, bk2)
	if got.Status == store.BookingConfirmed {
		t.Fatalf("double booking confirmed: %+v", got)
	}
}

func TestBookingExpiryReleases(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(96 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectFailed {
		t.Fatalf("expired: %+v", out)
	}
	got, _ := s.GetBooking(ctx, tn, bk.ID)
	if got.Status != store.BookingExpired {
		t.Fatalf("booking: %+v", got)
	}
	// Unknown kinds and missing subjects fail explicitly, never silently.
	ef2, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "teleport", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	ef2, _ = s.GetEffect(ctx, tn, ef2.ID)
	out, err = ex.Execute(ctx, tn, ef2)
	if err != nil || out.Status != store.EffectFailed {
		t.Fatalf("unknown kind: %+v %v", out, err)
	}
}

func TestWebhookDeliveryBattery(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := []byte("test-hmac-key-32-bytes-long!!!!")
	fe := NewFakeEndpoint(t, key)
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: key, Roots: fe.Roots, Timeout: 5 * time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	mkNotif := func(t *testing.T, dest string) *store.Notification {
		n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), dest, "digest-1")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Happy path: verified, idempotent key carried.
	n := mkNotif(t, fe.TLSServer().URL+"/hook")
	out, err := sender.Send(ctx, tn, n)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "delivered" {
		t.Fatalf("send: %+v", out)
	}
	got := fe.Deliveries()
	if len(got) != 1 || !got[0].Verified || got[0].Key != n.ID {
		t.Fatalf("deliveries: %+v", got)
	}
	if got[0].Envelope.Version != WebhookBodyVersion || got[0].Envelope.Tenant != tn {
		t.Fatalf("envelope: %+v", got[0].Envelope)
	}
	// Signing key never travels: job args + envelope carry none.
	if strings.Contains(fmt.Sprintf("%+v", got[0]), "test-hmac-key") {
		t.Fatal("signing key leaked into delivery record")
	}
	// 500-class retries (error), 4xx fails terminally.
	fe.Behavior = []EndpointBehavior{{Status: http.StatusBadGateway}, {Status: http.StatusUnprocessableEntity}}
	if _, err := sender.Send(ctx, tn, mkNotif(t, fe.TLSServer().URL)); err == nil {
		t.Fatal("502 accepted")
	}
	out, err = sender.Send(ctx, tn, mkNotif(t, fe.TLSServer().URL))
	if err != nil || out.Status != "failed" {
		t.Fatalf("422: %+v %v", out, err)
	}
	// Oversize response refused.
	fe.Oversize = true
	out, err = sender.Send(ctx, tn, mkNotif(t, fe.TLSServer().URL))
	fe.Oversize = false
	if err != nil || out.Status != "failed" {
		t.Fatalf("oversize: %+v %v", out, err)
	}
}

func TestWebhookGatesDestinations(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: []byte("k"), Timeout: time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{
		"http://evil.example.com/hook",    // not allowlisted
		"http://127.0.0.1.evil.com/",      // suffix game
		"ftp://127.0.0.1/x",               // scheme
		"http://user:pass@127.0.0.1/",     // userinfo
		"http://[::1]/",                   // v6 loopback not listed
		"://missing-scheme",               // unparseable
		"https://127.0.0.1:1/unreachable", // refused conn is *transport* error, not fail — see below
	} {
		n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), dest, "d")
		if err != nil {
			t.Fatal(err)
		}
		out, err := sender.Send(ctx, tn, n)
		if dest == "https://127.0.0.1:1/unreachable" {
			if err == nil {
				t.Fatalf("%s: expected transport error", dest)
			}
			continue
		}
		if err != nil || out.Status != "failed" {
			t.Fatalf("%s: %+v %v (must fail closed)", dest, out, err)
		}
	}
}

func TestWebhookTimeoutIsUnknown(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := []byte("k")
	fe := NewFakeEndpoint(t, key)
	fe.Hang = 5 * time.Second
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: key, Roots: fe.Roots, Timeout: 200 * time.Millisecond}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), fe.TLSServer().URL, "d")
	if err != nil {
		t.Fatal(err)
	}
	out, err := sender.Send(ctx, tn, n)
	if err != nil {
		t.Fatalf("timeout must map to UNKNOWN, got error: %v", err)
	}
	if out.Status != "unknown" {
		t.Fatalf("timeout: %+v (must be unknown, never blind retry)", out)
	}
}

// TestWebhookHTTPSOnly: unencrypted HTTP is refused even for an
// allowlisted host (R3). TLS verification cannot protect a plaintext
// request, so the scheme gate — not the transport — enforces it.
func TestWebhookHTTPSOnly(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: []byte("k"), Timeout: time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "http://127.0.0.1:9/hook", "d")
	if err != nil {
		t.Fatal(err)
	}
	out, err := sender.Send(ctx, tn, n)
	if err != nil {
		t.Fatalf("http dest must fail closed, got transport error: %v", err)
	}
	if out.Status != "failed" || !strings.Contains(out.ProviderRef, "scheme") {
		t.Fatalf("http dest: %+v (must refuse on scheme)", out)
	}
}

// TestWebhookKeyDedup proves the receiver side of the webhook
// idempotency contract (R4): same-key redelivery is acknowledged but
// applied exactly once. Transmission of X-Distance-Key is not the
// proof — genuine receiver dedup is.
func TestWebhookKeyDedup(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := []byte("test-hmac-key-32-bytes-long!!!!")
	fe := NewFakeEndpoint(t, key)
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: key, Roots: fe.Roots, Timeout: 5 * time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), fe.TLSServer().URL+"/hook", "d")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		out, err := sender.Send(ctx, tn, n)
		if err != nil || out.Status != "delivered" {
			t.Fatalf("send %d: %+v %v", i, out, err)
		}
	}
	got := fe.Deliveries()
	if len(got) != 2 {
		t.Fatalf("deliveries: %d (both must arrive)", len(got))
	}
	applied := 0
	for _, d := range got {
		if !d.Verified {
			t.Fatal("delivery failed verification")
		}
		if !d.Duplicate {
			applied++
		}
	}
	if applied != 1 {
		t.Fatalf("applied %d times (want exactly once)", applied)
	}
}

func TestWebhookTLSVerified(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	fe := NewFakeEndpoint(t, []byte("k"))
	// Wrong roots: TLS verification must fail (proves we verify).
	bad := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: []byte("k"), Roots: nil, Timeout: 5 * time.Second}
	_ = bad
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	// Host roots do not trust the fake CA: transport error expected.
	// (Whether it surfaces as UNKNOWN-timeout or conn error depends on
	// the handshake path; either way delivery must NOT succeed.)
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), fe.TLSServer().URL, "d")
	if err != nil {
		t.Fatal(err)
	}
	out, err := bad.Send(ctx, tn, n)
	if err == nil && out.Status == "delivered" {
		t.Fatal("delivered with untrusted roots (TLS not verified)")
	}
}
