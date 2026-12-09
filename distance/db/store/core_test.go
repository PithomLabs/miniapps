package store

import (
	"encoding/json"
	"testing"
	"time"
)

// P4 Core extension tests (D-P4-02 foundation): lifecycle updates the
// P3 surface omitted. Reuses the package harness.

func TestUpdateAgentRun(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	rn, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn.ID, RunRunning, []byte(`{"model_calls":1}`), ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAgentRun(ctx, tn, rn.ID)
	if err != nil {
		t.Fatal(err)
	}
	var usage map[string]int // jsonb normalizes whitespace: compare decoded.
	if got.Status != RunRunning || json.Unmarshal(got.Usage, &usage) != nil || usage["model_calls"] != 1 {
		t.Fatalf("updated: %+v", got)
	}
	if err := s.UpdateAgentRun(ctx, "tn_nobody", rn.ID, RunFailed, nil, "x"); err != ErrNotFound {
		t.Fatalf("cross-tenant update: %v", err)
	}
}

func TestSetAttemptOutcome(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	rn, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	at, err := s.CreateRunAttempt(ctx, tn, mk(t, "at"), rn.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAttemptOutcome(ctx, tn, at.ID, "completed"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAttemptOutcome(ctx, "tn_nobody", at.ID, "x"); err != ErrNotFound {
		t.Fatalf("cross-tenant attempt: %v", err)
	}
}

func TestTouchAndListStaleRuns(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	mkRun := func() string {
		rn, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateAgentRun(ctx, tn, rn.ID, RunRunning, nil, ""); err != nil {
			t.Fatal(err)
		}
		return rn.ID
	}
	past, future := time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(time.Hour)
	stale, fresh, done := mkRun(), mkRun(), mkRun()
	if err := s.TouchRun(ctx, tn, stale, &past); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchRun(ctx, tn, fresh, &future); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchRun(ctx, tn, done, &past); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, done, RunSucceeded, nil, ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListStaleRuns(ctx, tn, time.Now().UTC(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != stale {
		t.Fatalf("stale: %v", got)
	}
	// Clearing the lease removes it from sweep.
	if err := s.TouchRun(ctx, tn, stale, nil); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListStaleRuns(ctx, tn, time.Now().UTC(), 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("after clear: %v %v", got, err)
	}
	if err := s.TouchRun(ctx, "tn_nobody", fresh, &past); err != ErrNotFound {
		t.Fatalf("cross-tenant touch: %v", err)
	}
}

func TestGetSetEffect(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEffect(ctx, tn, ef.ID)
	if err != nil || got.Status != EffectPending {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.GetEffect(ctx, "tn_nobody", ef.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant get: %v", err)
	}
	if err := s.SetEffectOutcome(ctx, tn, ef.ID, EffectDone, "bk_1"); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil || got.Status != EffectDone || got.OutcomeRef != "bk_1" {
		t.Fatalf("set: %+v %v", got, err)
	}
	if err := s.SetEffectOutcome(ctx, tn, ef.ID, "bogus", ""); err == nil {
		t.Fatal("bogus status accepted (schema CHECK bypassed?)")
	}
	if err := s.SetEffectOutcome(ctx, "tn_nobody", ef.ID, EffectFailed, ""); err != ErrNotFound {
		t.Fatalf("cross-tenant set: %v", err)
	}
}

func TestSetNotificationOutcome(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNotificationOutcome(ctx, tn, n.ID, "sent", "pr_1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetNotificationOutcome(ctx, tn, n.ID, "delivered", "pr_1"); err != nil {
		t.Fatal(err)
	}
	var attempts int
	var status string
	pool := testPool(t)
	err = pool.QueryRow(ctx, `SELECT attempts, status FROM notifications
		WHERE id = $1`, n.ID).Scan(&attempts, &status)
	if err != nil || attempts != 2 || status != "delivered" {
		t.Fatalf("attempts=%d status=%s %v", attempts, status, err)
	}
	if err := s.SetNotificationOutcome(ctx, "tn_nobody", n.ID, "x", ""); err != ErrNotFound {
		t.Fatalf("cross-tenant: %v", err)
	}
}

func TestSetBookingStatus(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	now := time.Now().UTC()
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "r", now, now.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetBookingStatus(ctx, tn, bk.ID, BookingConfirmed, "pv_1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status != BookingConfirmed || got.ProviderRef != "pv_1" {
		t.Fatalf("set: %+v %v", got, err)
	}
	if err := s.SetBookingStatus(ctx, "tn_nobody", bk.ID, BookingCancelled, ""); err != ErrNotFound {
		t.Fatalf("cross-tenant: %v", err)
	}
}

func TestListConversationsByContact(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct, cv1 := chain(t, s)
	cv2 := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tn, cv2, pr, ct); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ListConversationsByContact(ctx, tn, ct)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("ids: %v", ids)
	}
	seen := map[string]bool{ids[0]: true, ids[1]: true}
	if !seen[cv1] || !seen[cv2] {
		t.Fatalf("ids: %v", ids)
	}
	empty, err := s.ListConversationsByContact(ctx, "tn_nobody", ct)
	if err != nil || len(empty) != 0 {
		t.Fatalf("cross-tenant list: %v %v", empty, err)
	}
}

func TestListStuckNotifications(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, _ := chain(t, s)
	stuck, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	unk, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNotificationOutcome(ctx, tn, unk.ID, "unknown", "u0"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-time.Hour)
	if _, err := p.Exec(ctx, `UPDATE notifications SET updated_at = $1
		WHERE id IN ($2, $3)`, old, stuck.ID, unk.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := s.ListStuckNotifications(ctx, tn, time.Now().UTC().Add(-5*time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != stuck.ID {
		t.Fatalf("stuck: %v (want only the old queued row)", ids)
	}
	_ = fresh
}
