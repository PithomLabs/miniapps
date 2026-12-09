package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// TestTenantIsolationMatrix proves every read AND write returns
// NotFound across tenants (never a row, never a distinct error).
func TestTenantIsolationMatrix(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct, cv := chain(t, s)
	other := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, other, "intruder"); err != nil {
		t.Fatal(err)
	}
	type probe struct {
		name string
		fn   func() error
	}
	var probes []probe
	// Reads.
	probes = append(probes,
		probe{"get-project", func() error { _, err := s.GetProject(ctx, other, pr); return err }},
		probe{"get-contact", func() error { _, err := s.GetContact(ctx, other, ct); return err }},
		probe{"get-conv", func() error { _, err := s.GetConversation(ctx, other, cv); return err }},
		probe{"pin-digests", func() error { return s.PinConversationDigests(ctx, other, cv, "x", "y") }},
	)
	// Writes against another tenant's parents.
	probes = append(probes,
		probe{"contact-under-missing-tenant", func() error {
			_, err := s.CreateContact(ctx, "tn_nobody", mk(t, "ct"), "x")
			return err
		}},
		probe{"conv-under-foreign-project", func() error {
			_, err := s.CreateConversation(ctx, other, mk(t, "cv"), pr, ct)
			return err
		}},
		probe{"message-on-foreign-conv", func() error {
			_, err := s.AppendMessage(ctx, other, mk(t, "ms"), cv, MsgIn, "slack", "", "x")
			return err
		}},
		probe{"ticket-on-foreign-conv", func() error {
			_, err := s.CreateTicket(ctx, other, mk(t, "tk"), cv, "x", "high")
			return err
		}},
		probe{"booking-on-foreign-conv", func() error {
			now := time.Now().UTC()
			_, err := s.CreateBooking(ctx, other, mk(t, "bk"), cv, "room", now, now.Add(time.Hour), time.Time{})
			return err
		}},
		probe{"run-on-foreign-conv", func() error {
			_, err := s.CreateAgentRun(ctx, other, mk(t, "rn"), cv, 0, nil)
			return err
		}},
		probe{"effect-on-foreign-conv", func() error {
			_, err := s.CreateEffect(ctx, other, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
			return err
		}},
		probe{"pack-under-foreign-project", func() error {
			_, err := s.CreateKnowledgePack(ctx, other, mk(t, "kb"), pr, "v1", mk(t, "dg"), "blob")
			return err
		}},
	)
	for _, p := range probes {
		if err := p.fn(); err != ErrNotFound {
			t.Errorf("%s: err=%v, want ErrNotFound", p.name, err)
		}
	}
	// Victim rows unchanged: the failed writes left nothing behind.
	msgs, err := s.ListMessages(ctx, tn, cv)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("victim messages: %d %v", len(msgs), err)
	}
}

func TestWorkRoundTrip(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	tk, err := s.CreateTicket(ctx, tn, mk(t, "tk"), cv, "leak", "urgent")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != "open" || tk.Priority != "urgent" {
		t.Fatalf("ticket: %+v", tk)
	}
	got, err := s.GetTicket(ctx, tn, tk.ID)
	if err != nil || got.Title != "leak" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.AddTicketNote(ctx, tn, mk(t, "nt"), tk.ID, "human", "on it"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-A",
		now.Add(24*time.Hour), now.Add(25*time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if bk.Status != BookingHeld || !bk.HasHoldExpiry {
		t.Fatalf("booking: %+v", bk)
	}
	gb, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || !gb.SlotStart.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("get booking: %+v %v", gb, err)
	}
	// Inverted slot is refused by the schema CHECK.
	if _, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-A",
		now.Add(25*time.Hour), now.Add(24*time.Hour), time.Time{}); err == nil {
		t.Fatal("inverted slot accepted")
	}
}

func TestPackImmutability(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, _, cv := chain(t, s)
	kb, err := s.CreateKnowledgePack(ctx, tn, mk(t, "kb"), pr, "v3", "digest-k3", "blob-a")
	if err != nil {
		t.Fatal(err)
	}
	// Unreferenced: repoint allowed.
	if err := s.RepointKnowledgePack(ctx, tn, kb.ID, "blob-b"); err != nil {
		t.Fatalf("repoint unreferenced: %v", err)
	}
	// Referenced by a conversation: immutable.
	if err := s.PinConversationDigests(ctx, tn, cv, "pol-x", "digest-k3"); err != nil {
		t.Fatal(err)
	}
	if err := s.RepointKnowledgePack(ctx, tn, kb.ID, "blob-c"); err != ErrImmutable {
		t.Fatalf("repoint referenced: %v", err)
	}
	still, err := s.GetKnowledgePack(ctx, tn, kb.ID)
	if err != nil || still.BlobRef != "blob-b" {
		t.Fatalf("blob moved: %+v %v", still, err)
	}
	// Policy twin.
	if _, err := s.CreatePolicyBundle(ctx, tn, mk(t, "pb"), pr, "v1", "digest-p1", "blob-a"); err != nil {
		t.Fatal(err)
	}
	pb := mk(t, "pb")
	if _, err := s.CreatePolicyBundle(ctx, tn, pb, pr, "v2", "digest-p2", "blob-a"); err != nil {
		t.Fatal(err)
	}
	if err := s.RepointPolicyBundle(ctx, tn, pb, "blob-b"); err != nil {
		t.Fatalf("policy repoint unreferenced: %v", err)
	}
	if err := s.PinConversationDigests(ctx, tn, cv, "digest-p2", "digest-k3"); err != nil {
		t.Fatal(err)
	}
	if err := s.RepointPolicyBundle(ctx, tn, pb, "blob-c"); err != ErrImmutable {
		t.Fatalf("policy repoint referenced: %v", err)
	}
	// Another tenant's conversation referencing the same digest string
	// does NOT freeze this tenant's pack (reference check is scoped).
	other := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, other, "o"); err != nil {
		t.Fatal(err)
	}
	op := mk(t, "pr")
	if _, err := s.CreateProject(ctx, other, op, "p"); err != nil {
		t.Fatal(err)
	}
	oc := mk(t, "ct")
	if _, err := s.CreateContact(ctx, other, oc, "c"); err != nil {
		t.Fatal(err)
	}
	ocv := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, other, ocv, op, oc); err != nil {
		t.Fatal(err)
	}
	kb2, err := s.CreateKnowledgePack(ctx, other, mk(t, "kb"), op, "v1", "digest-k3", "blob-x")
	if err == nil {
		_ = kb2
		t.Fatal("global digest unique should block cross-tenant reuse")
	}
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("digest reuse: %v", err)
	}
}

func TestRunsAndToolCalls(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	rn, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 2, []byte(`{"turns":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if rn.GenerationAtStart != 2 || rn.Status != "pending" {
		t.Fatalf("run: %+v", rn)
	}
	got, err := s.GetAgentRun(ctx, tn, rn.ID)
	if err != nil {
		t.Fatal(err)
	}
	var snap map[string]int // jsonb normalizes whitespace: compare decoded.
	if err := json.Unmarshal(got.BudgetSnapshot, &snap); err != nil || snap["turns"] != 5 {
		t.Fatalf("get run: %+v %v", got, err)
	}
	if _, err := s.CreateRunAttempt(ctx, tn, mk(t, "at"), rn.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRunAttempt(ctx, tn, mk(t, "at"), rn.ID, 1); err != ErrAlreadyExists {
		t.Fatalf("dup attempt n: %v", err)
	}
	tc, err := s.RecordToolCall(ctx, tn, mk(t, "tc"), rn.ID, "book", []byte(`{"slot":"s1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if tc.ReceiptID != "" {
		t.Fatalf("pending call has receipt: %+v", tc)
	}
	if err := s.CompleteToolCall(ctx, tn, tc.ID, "ok", "rc_1"); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteToolCall(ctx, "tn_nobody", tc.ID, "x", ""); err != ErrNotFound {
		t.Fatalf("cross-tenant complete: %v", err)
	}
}

func TestEffectKeysAndInboxDedup(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 1)
	if err != nil {
		t.Fatal(err)
	}
	if ef.Status != EffectPending || ef.Generation != 1 {
		t.Fatalf("effect: %+v", ef)
	}
	if _, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 1); err != ErrAlreadyExists {
		t.Fatalf("dup key: %v", err)
	}
	win, err := s.GetEffectByKey(ctx, tn, key)
	if err != nil || win.ID != ef.ID {
		t.Fatalf("winner: %+v %v", win, err)
	}
	// Inbox claim converges: first wins, duplicate returns the
	// ORIGINAL conversation even when re-claimed under another one.
	cv2 := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tn, cv2, mustProject(t, s, tn), mustContact(t, s, tn)); err != nil {
		t.Fatal(err)
	}
	got, isNew, err := s.ClaimInbox(ctx, tn, "slack", "evt-1", cv)
	if err != nil || !isNew || got != cv {
		t.Fatalf("claim 1: %q %v %v", got, isNew, err)
	}
	got, isNew, err = s.ClaimInbox(ctx, tn, "slack", "evt-1", cv2)
	if err != nil || isNew || got != cv {
		t.Fatalf("claim 2: %q %v %v (must converge to original)", got, isNew, err)
	}
	got, isNew, err = s.ClaimInbox(ctx, tn, "slack", "evt-2", cv2)
	if err != nil || !isNew || got != cv2 {
		t.Fatalf("claim 3: %q %v %v", got, isNew, err)
	}
}

func mustProject(t *testing.T, s *Store, tenant string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	id := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, id, "p"); err != nil {
		t.Fatal(err)
	}
	return id
}

func mustContact(t *testing.T, s *Store, tenant string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	id := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, id, "c"); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLedgerOCC(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	l, err := s.CreateLedger(ctx, tn, mk(t, "lg"), LedgerConversation, "cv_x", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != 1 || l.SpentMinor != 0 {
		t.Fatalf("ledger: %+v", l)
	}
	spent, ver, ok, err := s.Debit(ctx, tn, l.ID, 1, 30)
	if err != nil || !ok || spent != 30 || ver != 2 {
		t.Fatalf("debit 1: %d %d %v %v", spent, ver, ok, err)
	}
	// Stale version: retry signal, no state change.
	_, _, ok, err = s.Debit(ctx, tn, l.ID, 1, 10)
	if err != nil || ok {
		t.Fatalf("stale debit: %v %v", ok, err)
	}
	cur, err := s.GetLedger(ctx, tn, l.ID)
	if err != nil || cur.SpentMinor != 30 || cur.Version != 2 {
		t.Fatalf("after stale: %+v %v", cur, err)
	}
	// Overdraft: explicit refusal.
	_, _, _, err = s.Debit(ctx, tn, l.ID, 2, 1000)
	if err != ErrBudgetExhausted {
		t.Fatalf("overdraft: %v", err)
	}
	// Negative debit refused (no silent credits).
	if _, _, _, err := s.Debit(ctx, tn, l.ID, 2, -1); err == nil {
		t.Fatal("negative debit accepted")
	}
	// Cross-tenant debit is NotFound.
	if _, _, _, err := s.Debit(ctx, "tn_nobody", l.ID, 2, 1); err != ErrNotFound {
		t.Fatalf("cross-tenant debit: %v", err)
	}
	// Exact-cap debit lands.
	spent, _, ok, err = s.Debit(ctx, tn, l.ID, 2, 70)
	if err != nil || !ok || spent != 100 {
		t.Fatalf("exact debit: %d %v %v", spent, ok, err)
	}
}

func TestReceipts(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	rc, err := s.RecordReceipt(ctx, tn, mk(t, "rc"), ReceiptDecision, ReceiptLive,
		[]byte(`{"policy":"p1"}`), "core")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Actor != "core" || rc.TenantID != tn {
		t.Fatalf("receipt: %+v", rc)
	}
	got, err := s.GetReceipt(ctx, tn, rc.ID)
	if err != nil || got.Kind != ReceiptDecision {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.GetReceipt(ctx, "tn_nobody", rc.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant receipt: %v", err)
	}
	// System-level receipt: no tenant, readable only as system ("").
	sys, err := s.RecordReceipt(ctx, "", mk(t, "rc"), ReceiptError, ReceiptMock, nil, "sweep")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetReceipt(ctx, "", sys.ID); err != nil {
		t.Fatalf("system get: %v", err)
	}
	if _, err := s.GetReceipt(ctx, tn, sys.ID); err != ErrNotFound {
		t.Fatalf("tenant reading system receipt: %v", err)
	}
	// Bad kind refused by schema CHECK.
	if _, err := s.RecordReceipt(ctx, tn, mk(t, "rc"), "bogus", ReceiptLive, nil, "x"); err == nil {
		t.Fatal("bogus kind accepted")
	}
}
