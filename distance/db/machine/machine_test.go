package machine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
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

// fresh builds tenant -> project -> contact -> conversation(new).
func fresh(t *testing.T, s *store.Store) (tenant, conv string) {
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

// eventsOf lists a conversation's event kinds (audit surface for
// side-effect assertions).
func eventsOf(t *testing.T, pool *pgxpool.Pool, conv string) []string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	rows, err := pool.Query(ctx, `SELECT kind FROM interaction_events
		WHERE conversation_id = $1 ORDER BY created_at, id`, conv)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	return out
}

// TestHappyPaths walks every legal A-10 edge with its side effects.
func TestHappyPaths(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	m := New(p)
	ctx, cancel := ctxTest()
	defer cancel()

	// new -> active_agent (no generation bump).
	tn, cv := fresh(t, s)
	moved, err := m.Transition(ctx, tn, cv, AcceptInbound, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvActiveAgent || moved.Generation != 0 {
		t.Fatalf("accept: %+v", moved)
	}

	// active_agent -> active_human -> active_agent (bumps each way).
	moved, err = m.Transition(ctx, tn, cv, Takeover, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvActiveHuman || moved.Generation != 1 {
		t.Fatalf("takeover: %+v", moved)
	}
	moved, err = m.Transition(ctx, tn, cv, HandBack, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvActiveAgent || moved.Generation != 2 {
		t.Fatalf("handback: %+v", moved)
	}

	// active_agent -> needs_owner (+ escalated marker) -> agent (+bump).
	moved, err = m.Transition(ctx, tn, cv, Escalate, "over budget")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvNeedsOwner || moved.Generation != 2 {
		t.Fatalf("escalate: %+v", moved)
	}
	if evs := eventsOf(t, p, cv); len(evs) != 1 || evs[0] != EventEscalated {
		t.Fatalf("escalate events: %v", evs)
	}
	moved, err = m.Transition(ctx, tn, cv, OwnerToAgent, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvActiveAgent || moved.Generation != 3 {
		t.Fatalf("owner-to-agent: %+v", moved)
	}

	// needs_owner -> active_human (no bump on the human return).
	if _, err := m.Transition(ctx, tn, cv, Escalate, "again"); err != nil {
		t.Fatal(err)
	}
	moved, err = m.Transition(ctx, tn, cv, OwnerToHuman, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvActiveHuman || moved.Generation != 3 {
		t.Fatalf("owner-to-human: %+v", moved)
	}

	// active_human -> resolved (+ completed marker + receipt).
	moved, err = m.Transition(ctx, tn, cv, HumanClose, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvResolved {
		t.Fatalf("human-close: %+v", moved)
	}
	found := false
	for _, k := range eventsOf(t, p, cv) {
		if k == EventCompleted {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing completed marker: %v", eventsOf(t, p, cv))
	}
	var receipts int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM audit_receipts
		WHERE tenant_id = $1 AND kind = 'decision'`, tn).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if receipts != 1 {
		t.Fatalf("completion receipts: %d", receipts)
	}

	// resolved -> closed (sealed) -> needs_owner (reopen).
	moved, err = m.Transition(ctx, tn, cv, SweepClose, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvClosed {
		t.Fatalf("sweep: %+v", moved)
	}
	if _, err := s.AppendMessage(ctx, tn, mk(t, "ms"), cv, store.MsgIn, "slack", "", "x"); err != store.ErrClosed {
		t.Fatalf("write to closed: %v", err)
	}
	moved, err = m.Transition(ctx, tn, cv, Reopen, "customer replied")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvNeedsOwner {
		t.Fatalf("reopen: %+v", moved)
	}
}

// TestIllegalTransitionsRefused proves illegal triggers fail with zero
// state change (state, generation, and side-effect markers untouched).
func TestIllegalTransitionsRefused(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	m := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fresh(t, s)
	if _, err := m.Transition(ctx, tn, cv, AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	illegal := []Trigger{AcceptInbound, HandBack, HumanClose,
		OwnerToAgent, OwnerToHuman, SweepClose, Reopen}
	for _, tg := range illegal {
		_, err := m.Transition(ctx, tn, cv, tg, "")
		var bad IllegalTransition
		if !errors.As(err, &bad) {
			t.Fatalf("%s: err=%v, want IllegalTransition", tg, err)
		}
	}
	cur, err := s.GetConversation(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != store.ConvActiveAgent || cur.Generation != 0 {
		t.Fatalf("state moved: %+v", cur)
	}
	if evs := eventsOf(t, p, cv); len(evs) != 0 {
		t.Fatalf("side effects leaked: %v", evs)
	}
	// Unknown trigger is illegal too.
	if _, err := m.Transition(ctx, tn, cv, Trigger("bogus"), ""); err == nil {
		t.Fatal("bogus trigger accepted")
	}
	// Missing/foreign conversations are NotFound (never illegal).
	if _, err := m.Transition(ctx, tn, "cv_nobody", Takeover, ""); err != store.ErrNotFound {
		t.Fatalf("missing conv: %v", err)
	}
	if _, err := m.Transition(ctx, "tn_nobody", cv, Takeover, ""); err != store.ErrNotFound {
		t.Fatalf("foreign conv: %v", err)
	}
}

// TestFailAndCancel covers the failure edges: dead-letter markers,
// cancel revocation of pending effects, and failed-state stickiness.
func TestFailAndCancel(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	m := New(p)
	ctx, cancel := ctxTest()
	defer cancel()

	tn, cv := fresh(t, s)
	if _, err := m.Transition(ctx, tn, cv, AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	moved, err := m.Transition(ctx, tn, cv, Fail, "attempts exhausted")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvFailed {
		t.Fatalf("fail: %+v", moved)
	}
	if evs := eventsOf(t, p, cv); len(evs) != 1 || evs[0] != EventDeadLetter {
		t.Fatalf("fail events: %v", evs)
	}
	// Failed is terminal except via reopen... which only serves
	// resolved/closed: failed conversations stay failed (replay op P4).
	if _, err := m.Transition(ctx, tn, cv, Reopen, ""); err == nil {
		t.Fatal("reopen from failed accepted")
	}

	// Cancel revokes pending/authorized effects, leaves the rest.
	tn2, cv2 := fresh(t, s)
	if _, err := m.Transition(ctx, tn2, cv2, AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEffect(ctx, tn2, mk(t, "ef"), cv2, "book", mk(t, "k"), 0); err != nil {
		t.Fatal(err)
	}
	done, err := s.CreateEffect(ctx, tn2, mk(t, "ef"), cv2, "book", mk(t, "k"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, `UPDATE effects SET status = 'done' WHERE id = $1`, done.ID); err != nil {
		t.Fatal(err)
	}
	moved, err = m.Transition(ctx, tn2, cv2, Cancel, "owner changed mind")
	if err != nil {
		t.Fatal(err)
	}
	if moved.State != store.ConvFailed || moved.Generation != 0 {
		t.Fatalf("cancel: %+v (no generation bump per A-10)", moved)
	}
	var pending, refused, doneN int
	if err := p.QueryRow(ctx, `SELECT
		COUNT(*) FILTER (WHERE status = 'pending'),
		COUNT(*) FILTER (WHERE status = 'refused'),
		COUNT(*) FILTER (WHERE status = 'done')
		FROM effects WHERE conversation_id = $1`, cv2).Scan(&pending, &refused, &doneN); err != nil {
		t.Fatal(err)
	}
	if pending != 0 || refused != 1 || doneN != 1 {
		t.Fatalf("revocation: pending=%d refused=%d done=%d", pending, refused, doneN)
	}
}

// TestReassignKeepsScope proves reassignment is a domain update, not a
// transition: state/generation untouched, runs keep their scope.
func TestReassignKeepsScope(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	m := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fresh(t, s)
	if _, err := m.Transition(ctx, tn, cv, AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cv, Takeover, ""); err != nil {
		t.Fatal(err)
	}
	rn, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	ct2 := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tn, ct2, "new"); err != nil {
		t.Fatal(err)
	}
	if err := s.ReassignConversation(ctx, tn, cv, ct2); err != nil {
		t.Fatal(err)
	}
	cur, err := s.GetConversation(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if cur.State != store.ConvActiveHuman || cur.Generation != 1 || cur.ContactID != ct2 {
		t.Fatalf("reassigned: %+v", cur)
	}
	still, err := s.GetAgentRun(ctx, tn, rn.ID)
	if err != nil || still.ConversationID != cv || still.GenerationAtStart != 1 {
		t.Fatalf("run scope moved: %+v %v", still, err)
	}
	gen, err := s.CurrentGeneration(ctx, tn, cv)
	if err != nil || gen != 1 {
		t.Fatalf("generation read: %d %v", gen, err)
	}
}

// TestConcurrentTransitionsSerialize fires racing transitions at one
// conversation: exactly one wins each race, no deadlock, no lost
// update, generation exact.
func TestConcurrentTransitionsSerialize(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	m := New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fresh(t, s)
	if _, err := m.Transition(ctx, tn, cv, AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	// Race 1: 8x Escalate from active_agent — exactly one wins.
	var wins atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			if _, err := m.Transition(c, tn, cv, Escalate, "race"); err == nil {
				wins.Add(1)
			} else {
				var bad IllegalTransition
				if !errors.As(err, &bad) {
					t.Errorf("race1 err: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("race1 wins: %d", wins.Load())
	}
	// Race 2: owner decision back to agent, then 8x Takeover — one wins.
	if _, err := m.Transition(ctx, tn, cv, OwnerToAgent, ""); err != nil {
		t.Fatal(err)
	}
	wins.Store(0)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			if _, err := m.Transition(c, tn, cv, Takeover, ""); err == nil {
				wins.Add(1)
			} else {
				var bad IllegalTransition
				if !errors.As(err, &bad) {
					t.Errorf("race2 err: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("race2 wins: %d", wins.Load())
	}
	cur, err := s.GetConversation(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	// gen: 0 accept, +1 owner-to-agent, +1 takeover = 2.
	if cur.State != store.ConvActiveHuman || cur.Generation != 2 {
		t.Fatalf("final: %+v", cur)
	}
}
