package budgets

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

	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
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

func testBudgets(t *testing.T, p *pgxpool.Pool) *Budgets {
	t.Helper()
	s := store.New(p)
	client, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return &Budgets{Store: s, Client: client, Auth: auth.CoreTenantAuth{Store: s}}
}

// fixture builds tenant/project/contact/conv + funded conv ledger,
// returning IDs. Tenant-day ledgers auto-create cap-0 (fail-closed)
// unless the test funds them.
func fixture(t *testing.T, s *store.Store, convCap int64) (tenant, conv string) {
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
	if _, err := s.CreateLedger(ctx, tenant, "lg_"+conv, store.LedgerConversation, conv, "", convCap); err != nil {
		t.Fatal(err)
	}
	return tenant, conv
}

func fundTenantDay(t *testing.T, s *store.Store, tenant string, cap int64) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	day := WindowDay(time.Now().UTC())
	if _, err := s.CreateLedger(ctx, tenant, TenantLedgerID(tenant, time.Now().UTC()), store.LedgerTenant, tenant, day, cap); err != nil && !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatal(err)
	}
}

func mkRun(t *testing.T, s *store.Store, tenant, conv string) string {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	rn, err := s.CreateAgentRun(ctx, tenant, mk(t, "rn"), conv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rn.ID
}

func TestSpendAtomicAcrossScopes(t *testing.T) {
	p := testPool(t)
	b := testBudgets(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixture(t, b.Store, 1000)
	fundTenantDay(t, b.Store, tn, 100000)
	rn := mkRun(t, b.Store, tn, cv)
	// Seed the run ledger as authorization would (remainder of conv).
	if _, err := b.Store.CreateLedger(ctx, tn, "lg_run_"+rn, store.LedgerRun, rn, "", 1000); err != nil {
		t.Fatal(err)
	}
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ok, err := SpendTx(ctx, store.New(nil).WithTx(tx), tn, rn, cv, 100)
	if err != nil || !ok {
		t.Fatalf("spend: %v %v", ok, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// All three scopes moved together — a torn write would diverge them.
	for _, id := range []string{"lg_run_" + rn, "lg_" + cv, TenantLedgerID(tn, time.Now().UTC())} {
		l, err := b.Store.GetLedger(ctx, tn, id)
		if err != nil || l.SpentMinor != 100 {
			t.Fatalf("%s: %+v %v", id, l, err)
		}
	}
	// Overdraft on ANY leg fails the whole spend with zero movement.
	tx2, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback(ctx) }()
	_, err = SpendTx(ctx, store.New(nil).WithTx(tx2), tn, rn, cv, 100000)
	if !errors.Is(err, store.ErrBudgetExhausted) {
		t.Fatalf("overdraft: %v", err)
	}
	l, _ := b.Store.GetLedger(ctx, tn, "lg_"+cv)
	if l.SpentMinor != 100 {
		t.Fatalf("partial debit: %+v", l)
	}
}

func TestSpendStormNeverOverdrafts(t *testing.T) {
	p := testPool(t)
	b := testBudgets(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixture(t, b.Store, 100)
	fundTenantDay(t, b.Store, tn, 100000)
	const workers, unit = 16, 10
	runs := make([]string, workers)
	for i := range runs {
		runs[i] = mkRun(t, b.Store, tn, cv)
		if _, err := b.Store.CreateLedger(ctx, tn, "lg_run_"+runs[i], store.LedgerRun, runs[i], "", 100); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	oks := make(chan bool, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			rn := runs[i]
			for range 10 {
				tx, err := p.Begin(c)
				if err != nil {
					t.Errorf("begin: %v", err)
					return
				}
				ok, err := SpendTx(c, store.New(nil).WithTx(tx), tn, rn, cv, unit)
				if err != nil {
					_ = tx.Rollback(c)
					if errors.Is(err, store.ErrBudgetExhausted) {
						oks <- false
						return
					}
					t.Errorf("spend: %v", err)
					return
				}
				if !ok {
					_ = tx.Rollback(c)
					continue
				}
				if err := tx.Commit(c); err != nil {
					t.Errorf("commit: %v", err)
					return
				}
				oks <- true
				return
			}
			t.Error("spend starved")
		}(i)
	}
	wg.Wait()
	close(oks)
	var okN int
	for ok := range oks {
		if ok {
			okN++
		}
	}
	l, _ := b.Store.GetLedger(ctx, tn, "lg_"+cv)
	if l.SpentMinor != int64(unit*okN) || l.SpentMinor > 100 {
		t.Fatalf("spent=%d ok=%d (overdraft or lost update)", l.SpentMinor, okN)
	}
	if okN != 10 {
		t.Fatalf("successes=%d, want 10 (cap/unit)", okN)
	}
}

func TestRaiseAndResume(t *testing.T) {
	p := testPool(t)
	b := testBudgets(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixture(t, b.Store, 0) // exhausted from birth
	ef, err := b.Store.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	// Equal re-raise converges (no-op, no error).
	applied, err := b.RaiseCap(ctx, tn, "lg_"+cv, 0)
	if err != nil || applied {
		t.Fatalf("equal raise: %v %v", applied, err)
	}
	applied, err = b.RaiseCap(ctx, tn, "lg_"+cv, 500)
	if err != nil || !applied {
		t.Fatalf("raise: %v %v", applied, err)
	}
	// Lower-than-current refuses loudly.
	if _, err := b.RaiseCap(ctx, tn, "lg_"+cv, 100); err == nil {
		t.Fatal("decrease accepted")
	}
	if _, err := b.Store.GetLedger(ctx, tn, "lg_"+cv); err != nil {
		t.Fatal(err)
	}
	// Resume re-drives the pending effect (convergent enqueue).
	n, err := b.Resume(ctx, tn, cv)
	if err != nil || n != 1 {
		t.Fatalf("resume: %d %v", n, err)
	}
	var jobs int
	if err := p.QueryRow(ctx, `SELECT COUNT(*) FROM river_job WHERE kind = 'effect.execute'
		AND args->>'effect_id' = $1`, ef.ID).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("resume jobs: %d %v", jobs, err)
	}
	if _, err := b.RaiseCap(ctx, "tn_nobody", "lg_"+cv, 999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant raise: %v", err)
	}
	_ = ef
}

func TestGateHardStopAndNeedsYou(t *testing.T) {
	p := testPool(t)
	b := testBudgets(t, p)
	g := &Gate{Store: b.Store, Mach: machine.New(p)}
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixture(t, b.Store, 0) // exhausted
	rn := mkRun(t, b.Store, tn, cv)
	if _, err := machine.New(p).Transition(ctx, tn, cv, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.AuthorizeDispatch(ctx, tn, rn); !errors.Is(err, store.ErrBudgetExhausted) {
		t.Fatalf("exhausted gate: %v", err)
	}
	// Best-effort Needs-you: the active conv escalated for the owner.
	conv, err := b.Store.GetConversation(ctx, tn, cv)
	if err != nil || conv.State != store.ConvNeedsOwner {
		t.Fatalf("no escalation: %+v %v", conv, err)
	}
	// Funded conv dispatches; unknown tenant refuses.
	tn2, cv2 := fixture(t, b.Store, 1000)
	rn2 := mkRun(t, b.Store, tn2, cv2)
	if err := g.AuthorizeDispatch(ctx, tn2, rn2); err != nil {
		t.Fatalf("funded gate: %v", err)
	}
	if err := g.AuthorizeDispatch(ctx, "tn_nobody", rn2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown tenant: %v", err)
	}
	_ = cv2
}

func TestAdvisoryBudgetsIgnored(t *testing.T) {
	p := testPool(t)
	b := testBudgets(t, p)
	g := &Gate{Store: b.Store, Mach: machine.New(p)}
	ctx, cancel := ctxTest()
	defer cancel()
	// Lying agent fixture: run snapshot claims vast remaining budget
	// while every real ledger is empty. Enforcement reads ledgers only.
	tn, cv := fixture(t, b.Store, 0)
	rn, err := b.Store.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, []byte(`{"turns":999999,"cap_minor":999999999}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.AuthorizeDispatch(ctx, tn, rn.ID); !errors.Is(err, store.ErrBudgetExhausted) {
		t.Fatalf("lying snapshot honored: %v", err)
	}
}

func TestLimitsAssess(t *testing.T) {
	// Pure policy (no DB): enforced boundaries + unbounded convention.
	l := Limits{Turns: 9, ModelCalls: 20, ToolCalls: 50, RepeatSig: 3, ResponseBytes: 1 << 16}
	if ok, _ := l.Assess(Usage{Turns: 9, ModelCalls: 20, ToolCalls: 50, RepeatSig: 3, ResponseBytes: 1 << 16}); !ok {
		t.Fatal("at-cap usage refused")
	}
	if ok, name := l.Assess(Usage{Turns: 10}); ok || name != "turns" {
		t.Fatalf("turns: %v %s", ok, name)
	}
	if ok, name := l.Assess(Usage{ResponseBytes: (1 << 16) + 1}); ok || name != "response_bytes" {
		t.Fatalf("bytes: %v %s", ok, name)
	}
	open := Limits{Turns: -1, ModelCalls: -1, ToolCalls: -1, RepeatSig: -1, ResponseBytes: -1}
	if ok, _ := open.Assess(Usage{Turns: 1 << 30, ResponseBytes: 1 << 40}); !ok {
		t.Fatal("unbounded refused")
	}
	zero := Limits{}
	if ok, _ := zero.Assess(Usage{}); !ok {
		t.Fatal("zero usage against zero limits refused")
	}
	if ok, _ := zero.Assess(Usage{Turns: 1}); ok {
		t.Fatal("zero limit allowed use")
	}
}
