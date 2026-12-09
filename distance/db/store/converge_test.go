package store

import (
	"crypto/sha256"
	"errors"
	"testing"
)

// Convergent-write tests (P5 D-P5-02): duplicates converge inside
// one tx with no error (the raising P4 methods would abort the
// API's explicit tx on every repeat).

func TestEnsureEffectConvergent(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, cv, _ := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	key := mk(t, "key")
	applied, first, err := s.EnsureEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil || !applied || first.Status != EffectPending || first.IdempotencyKey != key {
		t.Fatalf("first: %v %+v %v", applied, first, err)
	}
	// Duplicate key: converges on the original, no second row, no error.
	applied, second, err := s.EnsureEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil || applied || second.ID != first.ID {
		t.Fatalf("dup: %v %+v %v (want original %s)", applied, second, err, first.ID)
	}
	var n int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM effects
		WHERE tenant_id = $1 AND idempotency_key = $2`,
		tn, key).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows: %d %v", n, err)
	}
	// Refused write (closed conversation): error, never a silent skip.
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'closed'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.EnsureEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0); err == nil {
		t.Fatal("closed conv accepted (want refusal)")
	}
}

func TestRecordToolOutcomeFirstWins(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, rn := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	row := mk(t, "tcrow")
	applied, out, rc, err := s.RecordToolOutcome(ctx, tn, row, rn, "book", "ok", "r1")
	if err != nil || !applied || out != "ok" || rc != "r1" {
		t.Fatalf("first: %v %q %q %v", applied, out, rc, err)
	}
	// Repeat with a different outcome: original wins, no error.
	applied, out, rc, err = s.RecordToolOutcome(ctx, tn, row, rn, "book", "refused", "r2")
	if err != nil || applied || out != "ok" || rc != "r1" {
		t.Fatalf("repeat: %v %q %q %v (want first-wins)", applied, out, rc, err)
	}
	var n int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM tool_calls
		WHERE tenant_id = $1 AND id = $2`, tn, row).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows: %d %v", n, err)
	}
}

func TestRecordRunEventAppliedIdempotent(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, cv, _ := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	row := mk(t, "evrow")
	applied, err := s.RecordRunEventApplied(ctx, tn, row, cv, "note", []byte(`{"m":1}`))
	if err != nil || !applied {
		t.Fatalf("first: %v %v", applied, err)
	}
	applied, err = s.RecordRunEventApplied(ctx, tn, row, cv, "note", []byte(`{"m":1}`))
	if err != nil || applied {
		t.Fatalf("repeat: %v %v (want applied=false)", applied, err)
	}
	var n int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM interaction_events
		WHERE tenant_id = $1 AND id = $2`, tn, row).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows: %d %v", n, err)
	}
}

func TestEnsureReceiptIdempotent(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, _ := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	rc := mk(t, "rcp")
	if err := s.EnsureReceipt(ctx, tn, rc, ReceiptDecision, ReceiptLive, []byte(`{}`), "t"); err != nil {
		t.Fatalf("first: %v", err)
	}
	if err := s.EnsureReceipt(ctx, tn, rc, ReceiptDecision, ReceiptLive, []byte(`{}`), "t"); err != nil {
		t.Fatalf("repeat: %v (want nil)", err)
	}
	var n int64
	if err := p.QueryRow(ctx, `SELECT count(*) FROM audit_receipts WHERE id = $1`, rc).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows: %d %v", n, err)
	}
	// Missing tenant fails closed (never a silent skip).
	if err := s.EnsureReceipt(ctx, "tn_nobody", mk(t, "rcp"), ReceiptDecision, ReceiptLive, []byte(`{}`), "t"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing tenant: %v (want NotFound)", err)
	}
}

func TestCheckToolContentCanonical(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, rn := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	pretty := []byte("{\n  \"slot\" : \"s\",\n  \"idempotency_key\"  :  \"k\",\n  \"contact_ref\" : \"c\"\n}")
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_runs
		WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, rn, tn); err != nil {
		t.Fatal(err)
	}
	ts := s.WithTx(tx)
	if _, _, err := ts.OpenTurn(ctx, tn, rn, "att-nc", []byte(`{}`), "m",
		[]TurnCall{{Tool: "book", Input: pretty}}); err != nil {
		t.Fatal(err)
	}
	// Cosmetic variants of the recorded input verify (whitespace,
	// key order — including whatever JSONB normalization did).
	compact := []byte(`{"contact_ref":"c","idempotency_key":"k","slot":"s"}`)
	if err := ts.CheckToolContent(ctx, tn, rn, "tc_1_0", "book", compact); err != nil {
		t.Fatalf("compact variant: %v (want accept)", err)
	}
	if err := ts.CheckToolContent(ctx, tn, rn, "tc_1_0", "book", pretty); err != nil {
		t.Fatalf("verbatim: %v", err)
	}
	// Genuinely different content still conflicts.
	other := []byte(`{"contact_ref":"c","idempotency_key":"k","slot":"OTHER"}`)
	if err := ts.CheckToolContent(ctx, tn, rn, "tc_1_0", "book", other); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("different content: %v (want conflict)", err)
	}
	// Wrong tool still conflicts.
	if err := ts.CheckToolContent(ctx, tn, rn, "tc_1_0", "escalate", compact); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("wrong tool: %v (want conflict)", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// The stored hash pins canonical bytes (not the raw pretty form).
	var hash []byte
	if err := p.QueryRow(ctx, `SELECT input_hash FROM turn_checkpoints
		WHERE run_id = $1 AND tool_call_id = 'tc_1_0'`, rn).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(compact)
	if string(hash) != string(sum[:]) {
		t.Fatal("input_hash is not the canonical hash")
	}
	// And the column really did normalize (the test exercises a
	// genuine round-trip, not byte-identical passthrough).
	var stored string
	if err := p.QueryRow(ctx, `SELECT input::text FROM turn_checkpoints
		WHERE run_id = $1 AND tool_call_id = 'tc_1_0'`, rn).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == string(pretty) {
		t.Fatal("JSONB did not normalize (test would prove nothing)")
	}
}

func TestOpenTurnCallsConflict(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, rn := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	intent := []byte(`{"text":"hi"}`)
	calls := []TurnCall{{Tool: "book", Input: []byte(`{"slot":"a"}`)}}
	open := func(key string, in []byte, model string, cs []TurnCall) error {
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_runs
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, rn, tn); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.WithTx(tx).OpenTurn(ctx, tn, rn, key, in, model, cs)
		if err == nil {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		return err
	}
	if err := open("att-c", intent, "m1", calls); err != nil {
		t.Fatalf("first: %v", err)
	}
	// Same content, different model tag: converges (provenance, not identity).
	if err := open("att-c", intent, "m2", calls); err != nil {
		t.Fatalf("model tag: %v (want convergence)", err)
	}
	// Same key + intent, different calls: conflict in every dimension.
	other := []TurnCall{{Tool: "book", Input: []byte(`{"slot":"b"}`)}}
	if err := open("att-c", intent, "m1", other); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("input: %v (want conflict)", err)
	}
	retool := []TurnCall{{Tool: "escalate", Input: []byte(`{"slot":"a"}`)}}
	if err := open("att-c", intent, "m1", retool); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("tool: %v (want conflict)", err)
	}
	multi := append(append([]TurnCall(nil), calls...), TurnCall{Tool: "book", Input: []byte(`{}`)})
	if err := open("att-c", intent, "m1", multi); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("count: %v (want conflict)", err)
	}
}
