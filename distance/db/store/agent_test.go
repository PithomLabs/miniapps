package store

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// drainableRun builds a running, digest-pinned run on an active_agent
// conversation: the exact preconditions ClaimRun enforces.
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

func claimTx(t *testing.T, p *pgxpool.Pool, s *Store, tn, rn string, tok []byte) (*AgentClaim, error) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, err := s.WithTx(tx).ClaimRun(ctx, tn, rn, HashClaimToken(tok), time.Minute, "t-agent")
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return c, nil
}

func TestClaimRunHappy(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, rn := drainableRun(t, p, s)
	tok := []byte("test-token-32-bytes-long........")
	c, err := claimTx(t, p, s, tn, rn, tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.Epoch != 1 {
		t.Fatalf("epoch: %d", c.Epoch)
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

func TestClaimRunEligibility(t *testing.T) {
	p := testPool(t)
	s := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tok := []byte("test-token-32-bytes-long........")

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
	if _, err := claimTx(t, p, s, tn, pending, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("pending run: %v (want denied)", err)
	}

	// Stale generation, inactive conversation, past deadline, and
	// never-snapshotted runs are all refused.
	tn2, cv2, rn2 := drainableRun(t, p, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET generation = 1
		WHERE id = $1 AND tenant_id = $2`, cv2, tn2); err != nil {
		t.Fatal(err)
	}
	if _, err := claimTx(t, p, s, tn2, rn2, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("stale run: %v (want denied)", err)
	}
	tn3, cv3, rn3 := drainableRun(t, p, s)
	if _, err := p.Exec(ctx, `UPDATE conversations SET state = 'active_human'
		WHERE id = $1 AND tenant_id = $2`, cv3, tn3); err != nil {
		t.Fatal(err)
	}
	if _, err := claimTx(t, p, s, tn3, rn3, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("inactive conv: %v (want denied)", err)
	}
	tn4, _, rn4 := drainableRun(t, p, s)
	past := time.Now().UTC().Add(-time.Hour)
	if _, err := p.Exec(ctx, `UPDATE agent_runs SET deadline = $1
		WHERE id = $2 AND tenant_id = $3`, past, rn4, tn4); err != nil {
		t.Fatal(err)
	}
	if _, err := claimTx(t, p, s, tn4, rn4, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("past deadline: %v (want denied)", err)
	}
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
	if _, err := claimTx(t, p, s, tn5, nosnap, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("unsnapshotted run: %v (want denied)", err)
	}

	// Live claim blocks a second claimant; expiry reclaims with epoch+1.
	tn6, _, rn6 := drainableRun(t, p, s)
	if _, err := claimTx(t, p, s, tn6, rn6, tok); err != nil {
		t.Fatal(err)
	}
	other := []byte("other-token-32-bytes-long........")
	if _, err := claimTx(t, p, s, tn6, rn6, other); !errors.Is(err, ErrClaimConflict) {
		t.Fatalf("duplicate drain: %v (want conflict)", err)
	}
	if _, err := p.Exec(ctx, `UPDATE agent_claims SET expires_at = $1
		WHERE run_id = $2`, time.Now().UTC().Add(-time.Second), rn6); err != nil {
		t.Fatal(err)
	}
	c2, err := claimTx(t, p, s, tn6, rn6, other)
	if err != nil || c2.Epoch != 2 {
		t.Fatalf("reclaim: %+v %v (want epoch 2)", c2, err)
	}
	if err := s.VerifyClaim(ctx, tn6, rn6, 1, tok); !errors.Is(err, ErrClaimDenied) {
		t.Fatalf("old token: %v (must die on reclaim)", err)
	}
}

func TestClaimConcurrentSingleWinner(t *testing.T) {
	p := testPool(t)
	s := New(p)
	tn, _, rn := drainableRun(t, p, s)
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
			if _, err := claimTx(t, p, s, tn, rn, tok); err == nil {
				won.Add(1)
			} else if !errors.Is(err, ErrClaimConflict) {
				t.Errorf("racer %d: %v (want conflict or win)", i, err)
			}
		}(i)
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("winners: %d (want exactly 1)", won.Load())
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
	c, err := claimTx(t, p, s, tn, rn, tok)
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
