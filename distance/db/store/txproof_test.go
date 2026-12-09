package store

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestMidTxRollbackLeavesNothing writes one row per repository inside
// a transaction, then rolls back: zero partial rows may survive.
func TestMidTxRollbackLeavesNothing(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	pr, ct := mk(t, "pr"), mk(t, "ct")
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
		t.Fatal(err)
	}
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := s.WithTx(tx)
	cv := mk(t, "cv")
	if _, err := ts.CreateConversation(ctx, tn, cv, pr, ct); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.AppendMessage(ctx, tn, mk(t, "ms"), cv, MsgIn, "slack", "", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.RecordEvent(ctx, tn, mk(t, "ev"), cv, "k", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	tk, err := ts.CreateTicket(ctx, tn, mk(t, "tk"), cv, "t", "n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.AddTicketNote(ctx, tn, mk(t, "nt"), tk.ID, "h", "b"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := ts.CreateBooking(ctx, tn, mk(t, "bk"), cv, "r", now, now.Add(time.Hour), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.CreateKnowledgePack(ctx, tn, mk(t, "kb"), pr, "v1", mk(t, "dg"), "b"); err != nil {
		t.Fatal(err)
	}
	rn, err := ts.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.CreateRunAttempt(ctx, tn, mk(t, "at"), rn.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.RecordToolCall(ctx, tn, mk(t, "tc"), rn.ID, "book", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ts.ClaimInbox(ctx, tn, "slack", mk(t, "evt"), cv); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.CreateNotification(ctx, tn, mk(t, "nf"), "d", "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.CreateLedger(ctx, tn, mk(t, "lg"), LedgerRun, rn.ID, "", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.RecordReceipt(ctx, tn, mk(t, "rc"), ReceiptDecision, ReceiptLive, nil, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.WriteProjection(ctx, tn, cv, "running_quietly", "t", "s", nil); err != nil {
		t.Fatal(err)
	}
	// Force the failure mid-transaction: a duplicate conversation ID.
	if _, err := ts.CreateConversation(ctx, tn, cv, pr, ct); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("dup did not fail: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Outside the aborted tx: nothing survived, in ANY table.
	if _, err := s.GetConversation(ctx, tn, cv); err != ErrNotFound {
		t.Fatalf("conv survived: %v", err)
	}
	msgs, err := s.ListMessages(ctx, tn, cv)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("messages survived: %d %v", len(msgs), err)
	}
	if _, err := s.GetProjection(ctx, tn, cv); err != ErrNotFound {
		t.Fatalf("projection survived: %v", err)
	}
	var left int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM interaction_events
		WHERE conversation_id = $1`, cv).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("events survived: %d", left)
	}
}

// TestDebitStormNeverOverdrafts hammers one ledger from 16 goroutines:
// concurrent debits serialize on OCC, every outcome classifies, and
// the final spent never exceeds the cap (no lost update: spent ==
// exactly unit * successes).
func TestDebitStormNeverOverdrafts(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	const capMinor, unit = 100, 10
	l, err := s.CreateLedger(ctx, tn, mk(t, "lg"), LedgerTenant, tn, "2026-12", capMinor)
	if err != nil {
		t.Fatal(err)
	}
	var okCount, exhausted, retries atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			for tries := 0; tries < 40; tries++ {
				cur, err := s.GetLedger(c, tn, l.ID)
				if err != nil {
					t.Errorf("read: %v", err)
					return
				}
				_, _, ok, err := s.Debit(c, tn, l.ID, cur.Version, unit)
				if err != nil {
					if errors.Is(err, ErrBudgetExhausted) {
						exhausted.Add(1)
						return
					}
					t.Errorf("debit: %v", err)
					return
				}
				if ok {
					okCount.Add(1)
					return
				}
				retries.Add(1) // stale version: re-read and retry
			}
			t.Error("debit starved after 40 retries")
		}()
	}
	wg.Wait()
	final, err := s.GetLedger(ctx, tn, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	okN := okCount.Load()
	if final.SpentMinor != unit*okN {
		t.Fatalf("spent=%d, want exactly %d (lost update)", final.SpentMinor, unit*okN)
	}
	if final.SpentMinor > capMinor {
		t.Fatalf("OVERDRAFT: spent=%d cap=%d", final.SpentMinor, capMinor)
	}
	if final.Version != 1+int(okN) {
		t.Fatalf("version=%d, want %d", final.Version, 1+int(okN))
	}
	if okN != capMinor/unit {
		t.Fatalf("successes=%d, want %d (cap/unit)", okN, capMinor/unit)
	}
	if exhausted.Load() != 16-okN {
		t.Fatalf("exhausted=%d, want %d", exhausted.Load(), 16-okN)
	}
	t.Logf("storm: ok=%d exhausted=%d version-retries=%d", okN, exhausted.Load(), retries.Load())
}

// TestDuplicateClaimsConvergeOneWinner races identical idempotency and
// inbox claims: exactly one winner row exists afterwards.
func TestDuplicateClaimsConvergeOneWinner(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	key := mk(t, "key")
	var won atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			_, err := s.CreateEffect(c, tn, mk(t, "ef"), cv, "book", key, 0)
			if err == nil {
				won.Add(1)
			} else if !errors.Is(err, ErrAlreadyExists) {
				t.Errorf("claim %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("effect winners: %d", won.Load())
	}
	win, err := s.GetEffectByKey(ctx, tn, key)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM effects WHERE idempotency_key = $1`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 || win.IdempotencyKey != key {
		t.Fatalf("effect rows: %d", n)
	}
	// Inbox race: N claimants, distinct conversations, one event —
	// all converge to the single original conversation.
	evt := mk(t, "evt")
	convs := make([]string, 8)
	for i := range convs {
		cc := mk(t, "cv")
		pr := mustProjectTx(t, s, tn)
		ct := mustContactTx(t, s, tn)
		c, cancel := ctxTest()
		if _, err := s.CreateConversation(c, tn, cc, pr, ct); err != nil {
			cancel()
			t.Fatal(err)
		}
		cancel()
		convs[i] = cc
	}
	type res struct {
		conv  string
		isNew bool
	}
	outs := make([]res, 8)
	for i := range convs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			got, isNew, err := s.ClaimInbox(c, tn, "slack", evt, convs[i])
			if err != nil {
				t.Errorf("inbox %d: %v", i, err)
				return
			}
			outs[i] = res{got, isNew}
		}(i)
	}
	wg.Wait()
	newCount := 0
	for _, o := range outs {
		if o.isNew {
			newCount++
		}
		if o.conv != outs[0].conv {
			t.Fatalf("inbox diverged: %+v", outs)
		}
	}
	if newCount != 1 {
		t.Fatalf("inbox isNew count: %d", newCount)
	}
	var inbox int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM inbox_dedup WHERE event_id = $1`, evt).Scan(&inbox); err != nil {
		t.Fatal(err)
	}
	if inbox != 1 {
		t.Fatalf("inbox rows: %d", inbox)
	}
}

func mustProjectTx(t *testing.T, s *Store, tenant string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	id := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, id, "p"); err != nil {
		t.Fatal(err)
	}
	return id
}

func mustContactTx(t *testing.T, s *Store, tenant string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	id := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, id, "c"); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestInterleavedMultiTenantWriters runs concurrent writers on two
// tenants: each sees exactly its own rows, never the other's.
func TestInterleavedMultiTenantWriters(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	mkTenant := func(tag string) (tn, pr, ct string) {
		tn = mk(t, "tn"+tag)
		if _, err := s.CreateTenant(ctx, tn, tag); err != nil {
			t.Fatal(err)
		}
		pr = mk(t, "pr")
		if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
			t.Fatal(err)
		}
		ct = mk(t, "ct")
		if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
			t.Fatal(err)
		}
		return tn, pr, ct
	}
	tnA, prA, ctA := mkTenant("a")
	tnB, prB, ctB := mkTenant("b")
	const perTenant = 8
	var wg sync.WaitGroup
	write := func(tn, pr, ct string) {
		defer wg.Done()
		for i := 0; i < perTenant; i++ {
			c, cancel := ctxTest()
			cv := mk(t, "cv")
			if _, err := s.CreateConversation(c, tn, cv, pr, ct); err != nil {
				cancel()
				t.Errorf("create: %v", err)
				return
			}
			if _, err := s.AppendMessage(c, tn, mk(t, "ms"), cv, MsgIn, "slack", "", "x"); err != nil {
				cancel()
				t.Errorf("message: %v", err)
				return
			}
			cancel()
		}
	}
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go write(tnA, prA, ctA)
		go write(tnB, prB, ctB)
	}
	wg.Wait()
	for _, tc := range []struct{ tn, other string }{{tnA, tnB}, {tnB, tnA}} {
		ids, err := s.ListConversationIDs(ctx, tc.tn)
		if err != nil {
			t.Fatal(err)
		}
		if len(ids) != 4*perTenant {
			t.Fatalf("tenant %s: %d convs, want %d", tc.tn, len(ids), 4*perTenant)
		}
		for _, id := range ids {
			if _, err := s.GetConversation(ctx, tc.other, id); err != ErrNotFound {
				t.Fatalf("cross-read %s by %s: %v", id, tc.other, err)
			}
		}
	}
}
