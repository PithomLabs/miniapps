package callbacks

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

func fixtureRun(t *testing.T, s *store.Store) (tenant, run string) {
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
	cv := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, cv, pr, ct); err != nil {
		t.Fatal(err)
	}
	rn, err := s.CreateAgentRun(ctx, tenant, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tenant, rn.ID
}

func TestToolResultConverges(t *testing.T) {
	s := store.New(testPool(t))
	r := New(s)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, rn := fixtureRun(t, s)
	tc := mk(t, "tc")
	applied, row, err := r.RecordToolResult(ctx, tn, rn, "book", tc, "ok", "rc_1")
	if err != nil || !applied || row.Outcome != "ok" || row.ReceiptID != "rc_1" {
		t.Fatalf("first: %v %+v %v", applied, row, err)
	}
	// Identical repeat converges to the same row.
	applied, row, err = r.RecordToolResult(ctx, tn, rn, "book", tc, "ok", "rc_1")
	if err != nil || applied || row.Outcome != "ok" {
		t.Fatalf("repeat: %v %+v %v", applied, row, err)
	}
	// CONFLICTING repeat keeps the first outcome (never overwrites).
	applied, row, err = r.RecordToolResult(ctx, tn, rn, "book", tc, "FAILED", "rc_evil")
	if err != nil || applied || row.Outcome != "ok" || row.ReceiptID != "rc_1" {
		t.Fatalf("conflict: %v %+v %v", applied, row, err)
	}
	// Same tool_call ID under another run is independent (namespaced).
	rnB, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), mustConv(t, s, tn), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	applied, _, err = r.RecordToolResult(ctx, tn, rnB.ID, "book", tc, "ok", "rc_2")
	if err != nil || !applied {
		t.Fatalf("cross-run namespacing: %v %v", applied, err)
	}
}

func mustConv(t *testing.T, s *store.Store, tenant string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	ids, err := s.ListConversationIDs(ctx, tenant)
	if err != nil || len(ids) == 0 {
		t.Fatal(err)
	}
	return ids[0]
}

func TestToolResultTenantIsolation(t *testing.T) {
	s := store.New(testPool(t))
	r := New(s)
	ctx, cancel := ctxTest()
	defer cancel()
	_, rn := fixtureRun(t, s)
	if _, _, err := r.RecordToolResult(ctx, "tn_nobody", rn, "book", mk(t, "tc"), "ok", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant: %v", err)
	}
}

func TestRunEventConverges(t *testing.T) {
	s := store.New(testPool(t))
	r := New(s)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, rn := fixtureRun(t, s)
	ev := mk(t, "ev")
	applied, err := r.RecordRunEvent(ctx, tn, rn, ev, "progress", []byte(`{"p":1}`))
	if err != nil || !applied {
		t.Fatalf("first: %v %v", applied, err)
	}
	applied, err = r.RecordRunEvent(ctx, tn, rn, ev, "progress", []byte(`{"p":2}`))
	if err != nil || applied {
		t.Fatalf("repeat: %v %v", applied, err)
	}
	pool := testPool(t)
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM interaction_events
		WHERE id LIKE 'cb/%' AND conversation_id = (SELECT conversation_id FROM agent_runs WHERE id = $1)`, rn).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("event rows: %d", n)
	}
	if _, err := r.RecordRunEvent(ctx, tn, "rn_nobody", mk(t, "ev"), "k", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing run: %v", err)
	}
}
