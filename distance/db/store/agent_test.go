package store

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// drainableRun builds a running, digest-pinned run on an active_agent
// conversation: the exact preconditions TryClaimCandidate enforces.
func drainableRun(t *testing.T, p *pgxpool.Pool, s *Store) (tenant, conv, run string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	rn := mk(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn, rn, cv, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn, rn, RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SnapshotRunDigests(ctx, tn, rn, "pol-1", "kb-1"); err != nil {
		t.Fatal(err)
	}
	return tn, cv, rn
}

// drainTx mirrors the handler loop: find candidates, try each in
// its own tx, first win commits. Exhaustion returns ErrClaimSkip.
// Returns errors (never Fatals): safe from worker goroutines.
func drainTx(t *testing.T, p *pgxpool.Pool, s *Store, tn string, tok []byte) (*AgentClaim, string, error) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	cands, err := s.FindDrainCandidates(ctx, tn, 16)
	if err != nil {
		return nil, "", err
	}
	for _, cand := range cands {
		tx, err := p.Begin(ctx)
		if err != nil {
			return nil, "", err
		}
		c, err := s.WithTx(tx).TryClaimCandidate(ctx, tn, cand, HashClaimToken(tok), time.Minute, "t-agent")
		if err != nil {
			_ = tx.Rollback(ctx)
			if errors.Is(err, ErrClaimSkip) {
				continue
			}
			return nil, "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, "", err
		}
		return c, cand.RunID, nil
	}
	return nil, "", ErrClaimSkip
}

func TestDrainClaimHappy(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, rn := drainableRun(t, p, s)
	tok := []byte("test-token-32-bytes-long........")
	c, won, err := drainTx(t, p, s, tn, tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.Epoch != 1 || won != rn {
		t.Fatalf("claim: %+v %s", c, won)
	}
	ctx, cancel := ctxTest()
	defer cancel()
	if err := s.VerifyClaim(ctx, tn, rn, 1, tok); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := s.VerifyClaim(ctx, tn, rn, 1, []byte("wrong-token-32-bytes-long......")); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("wrong token: %v (want denied)", err)
	}
	if err := s.VerifyClaim(ctx, tn, rn, 2, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("wrong epoch: %v (want denied)", err)
	}
}

func TestDrainClaimEligibility(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tok := []byte("test-token-32-bytes-long........")

	// Each ineligible shape is excluded from candidates AND skipped
	// on a forced direct attempt (predicate + locked revalidation
	// agree — staleness can only ever skip).
	tryDirect := func(tn, cv, rn string) error {
		t.Helper()
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = s.WithTx(tx).TryClaimCandidate(ctx, tn, DrainCandidate{RunID: rn, ConvID: cv},
			HashClaimToken(tok), time.Minute, "t-agent")
		return err
	}
	assertIneligible := func(name, tn, cv, rn string) {
		t.Helper()
		cands, err := s.FindDrainCandidates(ctx, tn, 16)
		if err != nil || len(cands) != 0 {
			t.Fatalf("%s: candidates %+v %v (want none)", name, cands, err)
		}
		if err := tryDirect(tn, cv, rn); !errors.Is(err, ErrClaimSkip) {
			t.Fatalf("%s: %v (want skip)", name, err)
		}
	}

	// Pending (pre-gate) runs never drain: dispatch gating first.
	tn, _, _, cv := chain(t, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
		t.Fatal(err)
	}
	pending := mk(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn, pending, cv, 0, nil); err != nil {
		t.Fatal(err)
	}
	assertIneligible("pending", tn, cv, pending)

	tn2, cv2, rn2 := drainableRun(t, p, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1
		WHERE id = $1 AND tenant_id = $2`, cv2, tn2); err != nil {
		t.Fatal(err)
	}
	assertIneligible("stale", tn2, cv2, rn2)

	tn3, cv3, rn3 := drainableRun(t, p, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_human'
		WHERE id = $1 AND tenant_id = $2`, cv3, tn3); err != nil {
		t.Fatal(err)
	}
	assertIneligible("inactive", tn3, cv3, rn3)

	tn4, cv4, rn4 := drainableRun(t, p, s)
	past := time.Now().UTC().Add(-time.Hour)
	if _, err := p.Exec(ctx, `UPDATE agent_runs SET deadline = $1
		WHERE id = $2 AND tenant_id = $3`, past, rn4, tn4); err != nil {
		t.Fatal(err)
	}
	assertIneligible("past deadline", tn4, cv4, rn4)

	tn5, _, _, cv5 := chain(t, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
		WHERE id = $1 AND tenant_id = $2`, cv5, tn5); err != nil {
		t.Fatal(err)
	}
	nosnap := mk(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn5, nosnap, cv5, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgentRun(ctx, tn5, nosnap, RunRunning, nil, ""); err != nil {
		t.Fatal(err)
	}
	assertIneligible("unsnapshotted", tn5, cv5, nosnap)

	// Live claim skips a second claimant; expiry reclaims with epoch+1.
	tn6, _, rn6 := drainableRun(t, p, s)
	if _, _, err := drainTx(t, p, s, tn6, tok); err != nil {
		t.Fatal(err)
	}
	other := []byte("other-token-32-bytes-long........")
	if _, _, err := drainTx(t, p, s, tn6, other); !errors.Is(err, ErrClaimSkip) {
		t.Fatalf("duplicate drain: %v (want skip)", err)
	}
	if _, err := p.Exec(ctx, `UPDATE agent_claims SET expires_at = $1
		WHERE run_id = $2`, time.Now().UTC().Add(-time.Second), rn6); err != nil {
		t.Fatal(err)
	}
	c2, _, err := drainTx(t, p, s, tn6, other)
	if err != nil || c2.Epoch != 2 {
		t.Fatalf("reclaim: %+v %v (want epoch 2)", c2, err)
	}
	if err := s.VerifyClaim(ctx, tn6, rn6, 1, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("old token: %v (must die on reclaim)", err)
	}
}

func TestDrainConcurrentSingleWinner(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, _ := drainableRun(t, p, s)
	const racers = 8
	var won atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tok := make([]byte, 32)
			for j := range tok {
				tok[j] = byte('a' + i)
			}
			if _, _, err := drainTx(t, p, s, tn, tok); err == nil {
				won.Add(1)
			} else if !errors.Is(err, ErrClaimSkip) {
				t.Errorf("racer %d: %v (want skip or win)", i, err)
			}
		}(i)
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("winners: %d (want exactly 1)", won.Load())
	}
}

// TestConcurrentReclaimNoDeadlock races drains/reclaims against
// in-flight writes, expiry churn, and takeovers, asserting ZERO
// Postgres deadlock errors (40P01) plus liveness (drains keep
// winning, writes keep committing). The absence proof is the
// single global lock order (conv → run → claim) held by drains,
// writers, renewals, and takeovers alike (see TryClaimCandidate);
// this test is the tripwire that trips if anyone reorders.
func TestConcurrentReclaimNoDeadlock(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()

	// One tenant, three drainable runs (separate conversations).
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	pr := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tn, pr, "p"); err != nil {
		t.Fatal(err)
	}
	var runs, convs []string
	for i := 0; i < 3; i++ {
		ct := mk(t, "ct")
		if _, err := s.CreateContact(ctx, tn, ct, "c"); err != nil {
			t.Fatal(err)
		}
		cv := mk(t, "cv")
		if _, err := s.CreateConversation(ctx, tn, cv, pr, ct); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_agent'
			WHERE id = $1 AND tenant_id = $2`, cv, tn); err != nil {
			t.Fatal(err)
		}
		rn := mk(t, "rn")
		if _, err := s.CreateAgentRun(ctx, tn, rn, cv, 0, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateAgentRun(ctx, tn, rn, RunRunning, nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.SnapshotRunDigests(ctx, tn, rn, "pol-1", "kb-1"); err != nil {
			t.Fatal(err)
		}
		runs, convs = append(runs, rn), append(convs, cv)
	}
	idxOf := func(runID string) int {
		for i, r := range runs {
			if r == runID {
				return i
			}
		}
		return -1
	}

	// Claim registry: drain winners publish (writers read, possibly
	// stale — staleness still collides on locks, which is the point).
	type slot struct {
		mu    sync.Mutex
		epoch int64
		tok   []byte
	}
	slots := []*slot{{}, {}, {}}
	publish := func(runID string, c *AgentClaim, tok []byte) {
		i := idxOf(runID)
		if i < 0 {
			return
		}
		slots[i].mu.Lock()
		slots[i].epoch, slots[i].tok = c.Epoch, append([]byte(nil), tok...)
		slots[i].mu.Unlock()
	}
	// Seed one claim per run (sequential drains win oldest-first).
	for i := range runs {
		tok := []byte("seed-token-32-bytes-long.........")
		tok[0] = byte('a' + i)
		c, won, err := drainTx(t, p, s, tn, tok)
		if err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		publish(won, c, tok)
	}

	var wins, commits, deadlocks, strange atomic.Int64
	var wg sync.WaitGroup
	note := func(err error) {
		if err == nil {
			return
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			deadlocks.Add(1)
			return
		}
		if errors.Is(err, ErrClaimSkip) || errors.Is(err, ErrClaimDenied) ||
			errors.Is(err, ErrCheckpointConflict) || errors.Is(err, ErrNotFound) {
			return
		}
		strange.Add(1)
	}
	const workers, iters = 8, 60
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			tctx, cancel := ctxTest()
			defer cancel()
			for j := 0; j < iters; j++ {
				r := (w + j) % 3
				switch (w*7 + j) % 4 {
				case 0: // drain/reclaim
					tok := []byte("race-token-32-bytes-long.........")
					tok[0], tok[1] = byte('a'+w), byte('a'+j%26)
					c, won, err := drainTx(t, p, s, tn, tok)
					if err == nil {
						wins.Add(1)
						publish(won, c, tok)
					} else {
						note(err)
					}
				case 1: // locked write (verifyLocked shape + turn)
					func() {
						tx, err := p.Begin(tctx)
						if err != nil {
							note(err)
							return
						}
						defer func() { _ = tx.Rollback(tctx) }()
						ts := s.WithTx(tx)
						if _, err := ts.LockConversation(tctx, tn, convs[r]); err != nil {
							note(err)
							return
						}
						if _, err := ts.LockAgentRun(tctx, tn, runs[r]); err != nil {
							note(err)
							return
						}
						if _, err := ts.LockClaim(tctx, tn, runs[r]); err != nil {
							note(err)
							return
						}
						slots[r].mu.Lock()
						ep, tk := slots[r].epoch, slots[r].tok
						slots[r].mu.Unlock()
						_, _ = ts.RenewClaim(tctx, tn, runs[r], ep, tk, time.Minute)
						key := mk(t, "att") + string(rune('a'+w)) + string(rune('0'+j%10))
						_, _, err = ts.OpenTurn(tctx, tn, runs[r], key,
							[]byte(`{}`), "m", []TurnCall{{Tool: "book", Input: []byte(`{"slot":"s"}`)}})
						if err != nil {
							note(err)
							return
						}
						if err := tx.Commit(tctx); err != nil {
							note(err)
							return
						}
						commits.Add(1)
					}()
				case 2: // expiry churn (forces reclaims)
					_, err := p.Exec(tctx, `UPDATE agent_claims SET expires_at = now() - interval '1 second'
						WHERE run_id = $1`, runs[r])
					note(err)
				case 3: // takeover (run 2 only; runs 0-1 stay drainable for liveness)
					if r == 2 {
						_, err := p.Exec(tctx, `UPDATE conversations SET generation = generation + 1
							WHERE id = $1 AND tenant_id = $2`, convs[2], tn)
						note(err)
					}
				}
			}
		}(w)
	}
	wg.Wait()
	if d := deadlocks.Load(); d != 0 {
		t.Fatalf("deadlocks: %d (lock order violated)", d)
	}
	if st := strange.Load(); st != 0 {
		t.Fatalf("unclassified errors: %d", st)
	}
	if w := wins.Load(); w < 5 {
		t.Fatalf("drain wins: %d (liveness lost)", w)
	}
	if c := commits.Load(); c < 5 {
		t.Fatalf("write commits: %d (liveness lost)", c)
	}
}

// TestLockOrderInvertedDeadlocks proves the hazard class with a
// scripted opposite-order interleaving (barrier-synchronized, so
// the deadlock is deterministic, not timing-luck): run→conv vs
// conv→run MUST produce exactly one 40P01. This is what the old
// run-first drain selection risked against writers.
func TestLockOrderInvertedDeadlocks(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, cv, rn := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	aReady, bReady := make(chan struct{}), make(chan struct{})
	aDone, bDone := make(chan error, 1), make(chan error, 1)
	go func() { // run → conv (the old drain order)
		tx, err := p.Begin(ctx)
		if err != nil {
			aDone <- err
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_runs
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, rn, tn); err != nil {
			aDone <- err
			return
		}
		close(aReady)
		<-bReady
		_, err = tx.Exec(ctx, `SELECT 1 FROM conversations
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, cv, tn)
		aDone <- err
	}()
	go func() { // conv → run (the writer order)
		tx, err := p.Begin(ctx)
		if err != nil {
			bDone <- err
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM conversations
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, cv, tn); err != nil {
			bDone <- err
			return
		}
		close(bReady)
		<-aReady
		_, err = tx.Exec(ctx, `SELECT 1 FROM agent_runs
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, rn, tn)
		bDone <- err
	}()
	isDeadlock := func(err error) bool {
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && pgErr.Code == "40P01"
	}
	var aErr, bErr error
	timeout := time.After(30 * time.Second)
	select {
	case aErr = <-aDone:
	case <-timeout:
		t.Fatal("side A never resolved")
	}
	select {
	case bErr = <-bDone:
	case <-timeout:
		t.Fatal("side B never resolved")
	}
	// Exactly one side eats the deadlock (XOR); both-clean or
	// both-dead would disprove the barrier.
	if isDeadlock(aErr) == isDeadlock(bErr) {
		t.Fatalf("want exactly one deadlock: A=%v B=%v", aErr, bErr)
	}
}

// TestLockOrderAlignedSerializes proves the fix direction: identical
// conv → run order on both sides can only serialize (one waits,
// both commit) — never deadlock. No barriers (same-order locks
// would wedge a barrier); raw concurrency suffices.
func TestLockOrderAlignedSerializes(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, cv, rn := drainableRun(t, p, s)
	ctx, cancel := ctxTest()
	defer cancel()
	done := make(chan error, 2)
	one := func() {
		tx, err := p.Begin(ctx)
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM conversations
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, cv, tn); err != nil {
			done <- err
			return
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_runs
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, rn, tn); err != nil {
			done <- err
			return
		}
		done <- nil
	}
	go one()
	go one()
	timeout := time.After(30 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("aligned interleave failed: %v", err)
			}
		case <-timeout:
			t.Fatal("aligned interleave never resolved")
		}
	}
}

func TestOpenTurnAssignsStableIDs(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, rn := drainableRun(t, p, s)
	intent := []byte(`{"text":"hi","calls":[{"tool":"book"}]}`)
	calls := []TurnCall{{Tool: "book", Input: []byte(`{"slot":"a"}`)}}
	open := func(key string, in []byte, cs []TurnCall) (int64, []AssignedCall, error) {
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		// Serialize turns per run (the endpoint locks the run row).
		if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_runs
			WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, rn, tn); err != nil {
			t.Fatal(err)
		}
		seq, asg, err := s.WithTx(tx).OpenTurn(ctx, tn, rn, key, in, "fake-1", cs)
		if err != nil {
			return 0, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return seq, asg, nil
	}
	seq, asg, err := open("att-1", intent, calls)
	if err != nil || seq != 1 || len(asg) != 1 || asg[0].ToolCallID != "tc_1_0" {
		t.Fatalf("open: %d %+v %v", seq, asg, err)
	}
	// Idempotent resubmit: same key + intent returns recorded IDs.
	seq2, asg2, err := open("att-1", intent, calls)
	if err != nil || seq2 != 1 || len(asg2) != 1 || asg2[0].ToolCallID != "tc_1_0" {
		t.Fatalf("resubmit: %d %+v %v", seq2, asg2, err)
	}
	// Same key, different intent: conflict, never a second meaning.
	if _, _, err := open("att-1", []byte(`{"text":"other"}`), calls); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("conflict: %v (want ErrCheckpointConflict)", err)
	}
	// New key: next sequence.
	seq3, _, err := open("att-2", intent, calls)
	if err != nil || seq3 != 2 {
		t.Fatalf("turn 2: %d %v", seq3, err)
	}
	// Content check: identical converges, unknown is NotFound, mismatch conflicts.
	if err := s.CheckToolContent(ctx, tn, rn, "tc_1_0", "book", []byte(`{"slot":"a"}`)); err != nil {
		t.Fatalf("check identical: %v", err)
	}
	if err := s.CheckToolContent(ctx, tn, rn, "tc_9_9", "book", []byte(`{}`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v (want NotFound)", err)
	}
	if err := s.CheckToolContent(ctx, tn, rn, "tc_1_0", "book", []byte(`{"slot":"b"}`)); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("mismatch: %v (want conflict)", err)
	}
	// Checkpoint recovery: both turns in order, attempt keys served
	// (reclaim replay needs the recorded keys).
	cp, err := s.GetCheckpoint(ctx, tn, rn)
	if err != nil || len(cp) != 2 || cp[0].TurnSeq != 1 || cp[1].TurnSeq != 2 {
		t.Fatalf("checkpoint: %+v %v", cp, err)
	}
	if cp[0].AttemptKey != "att-1" || cp[1].AttemptKey != "att-2" {
		t.Fatalf("attempt keys: %q %q", cp[0].AttemptKey, cp[1].AttemptKey)
	}
}

func TestSnapshotRunDigests(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	rn := mk(t, "rn")
	if _, err := s.CreateAgentRun(ctx, tn, rn, cv, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SnapshotRunDigests(ctx, tn, rn, "pol-1", "kb-1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAgentRun(ctx, tn, rn)
	if err != nil || got.PolicyDigest == nil || *got.PolicyDigest != "pol-1" ||
		got.KnowledgeDigest == nil || *got.KnowledgeDigest != "kb-1" {
		t.Fatalf("snapshot: %+v %v", got, err)
	}
	// Identical re-snapshot converges; differing conflicts.
	if err := s.SnapshotRunDigests(ctx, tn, rn, "pol-1", "kb-1"); err != nil {
		t.Fatalf("identical: %v", err)
	}
	if err := s.SnapshotRunDigests(ctx, tn, rn, "pol-2", "kb-1"); !errors.Is(err, ErrDigestConflict) {
		t.Fatalf("differing: %v (want conflict)", err)
	}
}

func TestProposeResponseMessage(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	m, err := s.ProposeResponseMessage(ctx, tn, mk(t, "ms"), cv, "chat", "t1", "hello", "pr-1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Status == nil || *m.Status != "pending" || m.ProposalRef == nil || *m.ProposalRef != "pr-1" {
		t.Fatalf("proposal markers: %+v", m)
	}
	// Same ref + body converges on the recorded row.
	m2, err := s.ProposeResponseMessage(ctx, tn, mk(t, "ms"), cv, "chat", "t1", "hello", "pr-1")
	if err != nil || m2.ID != m.ID {
		t.Fatalf("resubmit: %+v %v", m2, err)
	}
	// Same ref + different body conflicts (never a second message).
	if _, err := s.ProposeResponseMessage(ctx, tn, mk(t, "ms"), cv, "chat", "t1", "other", "pr-1"); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("conflict: %v (want ErrCheckpointConflict)", err)
	}
	// Legacy traffic rows stay unmarked.
	leg, err := s.AppendMessage(ctx, tn, mk(t, "ms"), cv, MsgIn, "chat", "", "ping")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMessage(ctx, tn, leg.ID)
	if err != nil || got.Status != nil || got.ProposalRef != nil {
		t.Fatalf("legacy row marked: %+v %v", got, err)
	}
}

func TestPackByDigest(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, _, _ := chain(t, s)
	if _, err := s.CreateKnowledgePack(ctx, tn, mk(t, "kp"), pr, "v1", "d-kb-1", "blob-kb-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePolicyBundle(ctx, tn, mk(t, "pb"), pr, "v1", "d-pol-1", "blob-pol-1"); err != nil {
		t.Fatal(err)
	}
	kp, err := s.GetKnowledgePackByDigest(ctx, "d-kb-1")
	if err != nil || kp.BlobRef != "blob-kb-1" {
		t.Fatalf("pack: %+v %v", kp, err)
	}
	pb, err := s.GetPolicyBundleByDigest(ctx, "d-pol-1")
	if err != nil || pb.BlobRef != "blob-pol-1" {
		t.Fatalf("bundle: %+v %v", pb, err)
	}
	if _, err := s.GetKnowledgePackByDigest(ctx, "d-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v (want NotFound)", err)
	}
	// Content-addressed: same digest resolves identically regardless
	// of requesting tenant (authorization is the run's pin, not this read).
	kp2, err := s.GetKnowledgePackByDigest(ctx, "d-kb-1")
	if err != nil || kp2.ID != kp.ID {
		t.Fatalf("stable resolve: %+v %v", kp2, err)
	}
	// Ensure converges across tenants (first writer wins by digest).
	if err := s.EnsureKnowledgePack(ctx, tn, mk(t, "kp"), pr, "v9", "d-kb-1", "blob-other"); err != nil {
		t.Fatalf("ensure existing: %v", err)
	}
	kp3, _ := s.GetKnowledgePackByDigest(ctx, "d-kb-1")
	if kp3.BlobRef != "blob-kb-1" {
		t.Fatalf("ensure rewrote: %+v", kp3)
	}
}

func TestRenewClaim(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, rn := drainableRun(t, p, s)
	tok := []byte("test-token-32-bytes-long........")
	c, _, err := drainTx(t, p, s, tn, tok)
	if err != nil {
		t.Fatal(err)
	}
	renew := func(epoch int64, token []byte) (time.Time, error) {
		tx, err := p.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		next, err := s.WithTx(tx).RenewClaim(ctx, tn, rn, epoch, token, time.Minute)
		if err != nil {
			return time.Time{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return next, nil
	}
	next, err := renew(1, tok)
	if err != nil || !next.After(c.ExpiresAt) {
		t.Fatalf("renew: %v %v (must extend)", next, err)
	}
	if _, err := renew(1, []byte("wrong-token-32-bytes-long......")); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("wrong token renew: %v (want denied)", err)
	}
	if _, err := p.Exec(ctx, `UPDATE agent_claims SET expires_at = $1
		WHERE run_id = $2`, time.Now().UTC().Add(-time.Second), rn); err != nil {
		t.Fatal(err)
	}
	if _, err := renew(1, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("expired renew: %v (want denied)", err)
	}
}
