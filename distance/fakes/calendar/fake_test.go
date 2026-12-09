package calendar

import (
	"errors"
	"testing"
	"time"
)

var calBase = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

func testFake() *Fake {
	now := calBase
	f := &Fake{Now: func() time.Time { return now }}
	f.Seed("room-a", []time.Time{calBase, calBase.Add(time.Hour)}, time.Hour)
	return f
}

func TestHoldConfirmCancelCycle(t *testing.T) {
	f := testFake()
	if got := f.Check("room-a", calBase, calBase.Add(2*time.Hour)); len(got) != 2 {
		t.Fatalf("check: %d slots", len(got))
	}
	s, err := f.Hold("room-a", calBase, "c-1", "k-1")
	if err != nil || s.State != StateHeld {
		t.Fatalf("hold: %+v %v", s, err)
	}
	// Same key converges.
	s2, err := f.Hold("room-a", calBase, "c-1", "k-1")
	if err != nil || s2.State != StateHeld {
		t.Fatalf("re-hold: %+v %v", s2, err)
	}
	// Same key, different holder refuses.
	if _, err := f.Hold("room-a", calBase, "c-2", "k-1"); !errors.Is(err, ErrIdempotent) {
		t.Fatalf("want idempotent refusal, got %v", err)
	}
	// Different key on held slot is busy.
	if _, err := f.Hold("room-a", calBase, "c-2", "k-2"); !errors.Is(err, ErrSlotBusy) {
		t.Fatalf("want busy, got %v", err)
	}
	// Mismatched confirm refuses without mutation.
	if _, err := f.Confirm("room-a", calBase, "c-2", "k-1"); !errors.Is(err, ErrHoldMismatch) {
		t.Fatalf("want mismatch, got %v", err)
	}
	s, err = f.Confirm("room-a", calBase, "c-1", "k-1")
	if err != nil || s.State != StateConfirmed {
		t.Fatalf("confirm: %+v %v", s, err)
	}
	if err := f.Cancel("room-a", calBase, "k-1"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if got := f.Check("room-a", calBase, calBase.Add(time.Hour)); len(got) != 1 {
		t.Fatalf("slot not free after cancel: %d", len(got))
	}
	if err := f.Cancel("room-a", calBase, "k-1"); !errors.Is(err, ErrUnknownHold) {
		t.Fatalf("want unknown hold, got %v", err)
	}
}

// TestConfirmAfterConfirmedRefuses pins the contract boundary the
// booking executor works around: Confirm is NOT idempotent —
// re-confirming an already-confirmed slot (even same args, same
// key) refuses with ErrHoldMismatch. Same-key redelivery converges
// only via the executor's Hold-first state check (see
// TestBookingConfirmCrashConverges).
func TestConfirmAfterConfirmedRefuses(t *testing.T) {
	f := testFake()
	if _, err := f.Hold("room-a", calBase, "c-1", "k-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Confirm("room-a", calBase, "c-1", "k-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Confirm("room-a", calBase, "c-1", "k-1"); !errors.Is(err, ErrHoldMismatch) {
		t.Fatalf("want mismatch on re-confirm, got %v", err)
	}
	// The converged replay path still works: Hold returns confirmed.
	s, err := f.Hold("room-a", calBase, "c-1", "k-1")
	if err != nil || s.State != StateConfirmed {
		t.Fatalf("re-hold confirmed: %+v %v", s, err)
	}
}

// TestInspectObservesWithoutMutating pins the read-only observation
// contract: own-key slots report their state (held AND confirmed),
// foreign/unknown/empty keys refuse — and no call mutates anything.
func TestInspectObservesWithoutMutating(t *testing.T) {
	f := testFake()
	if _, err := f.Hold("room-a", calBase, "c-1", "k-1"); err != nil {
		t.Fatal(err)
	}
	s, err := f.Inspect("room-a", calBase, "k-1")
	if err != nil || s.State != StateHeld {
		t.Fatalf("held inspect: %+v %v", s, err)
	}
	if _, err := f.Confirm("room-a", calBase, "c-1", "k-1"); err != nil {
		t.Fatal(err)
	}
	s, err = f.Inspect("room-a", calBase, "k-1")
	if err != nil || s.State != StateConfirmed {
		t.Fatalf("confirmed inspect: %+v %v", s, err)
	}
	for _, key := range []string{"k-2", "", "k-1 "} {
		if _, err := f.Inspect("room-a", calBase, key); !errors.Is(err, ErrUnknownHold) {
			t.Fatalf("key %q: got %v (want ErrUnknownHold)", key, err)
		}
	}
	if _, err := f.Inspect("room-a", calBase.Add(2*time.Hour), "k-1"); !errors.Is(err, ErrUnknownHold) {
		t.Fatalf("unseeding slot: got %v (want ErrUnknownHold)", err)
	}
	// Observation mutated nothing: the confirmed hold releases
	// exactly once, and a second release finds nothing.
	if err := f.Cancel("room-a", calBase, "k-1"); err != nil {
		t.Fatalf("cancel after inspect: %v", err)
	}
	if err := f.Cancel("room-a", calBase, "k-1"); !errors.Is(err, ErrUnknownHold) {
		t.Fatalf("double release: got %v (want ErrUnknownHold)", err)
	}
}

func TestExpireSweep(t *testing.T) {
	now := calBase
	f := &Fake{Now: func() time.Time { return now }}
	f.Seed("room-a", []time.Time{calBase}, time.Hour)
	if _, err := f.Hold("room-a", calBase, "c-1", "k-1"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	if n := f.ExpireSweep(now, time.Hour); n != 0 {
		t.Fatalf("premature expiry: %d", n)
	}
	now = now.Add(31 * time.Minute)
	if n := f.ExpireSweep(now, time.Hour); n != 1 {
		t.Fatalf("want 1 expiry, got %d", n)
	}
	if got := f.Check("room-a", calBase, calBase.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("expired slot listed free: %d", len(got))
	}
	if err := f.Cancel("room-a", calBase, "k-1"); err != nil {
		t.Fatalf("release expired: %v", err)
	}
	if got := f.Check("room-a", calBase, calBase.Add(time.Hour)); len(got) != 1 {
		t.Fatalf("slot not free after release: %d", len(got))
	}
}
