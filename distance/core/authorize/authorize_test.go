package authorize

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
	"github.com/PithomLabs/miniapps/distance/db/machine"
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

// fixture builds tenant/project/contact/conv + funded ledgers, returning
// IDs. The conversation stays new unless the test transitions it. The
// tenant-day ledger is funded generously (conv cap is the binding test
// variable); run ledgers are ensured by authorization itself.
func fixture(t *testing.T, s *store.Store, capMinor int64) (tenant, conv, run string) {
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
	if _, err := s.CreateLedger(ctx, tenant, "lg_"+conv, store.LedgerConversation, conv, "", capMinor); err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().Format("2006-01-02")
	if _, err := s.CreateLedger(ctx, tenant, "lg_tenant_"+tenant+"_"+day, store.LedgerTenant, tenant, day, 1000000); err != nil {
		t.Fatal(err)
	}
	rn, err := s.CreateAgentRun(ctx, tenant, mk(t, "rn"), conv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tenant, conv, rn.ID
}

func TestAuthorizeAllowPaysOnce(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	a := &Authorizer{Pool: p, Costs: map[string]int64{"book": 100}}
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv, rn0 := fixture(t, s, 1000)
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.Authorize(ctx, tn, ef.ID, rn0)
	if err != nil || !d.Allow {
		t.Fatalf("decision: %+v %v", d, err)
	}
	got, _ := s.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectAuthorized {
		t.Fatalf("effect: %+v", got)
	}
	l, _ := s.GetLedger(ctx, tn, "lg_"+cv)
	if l.SpentMinor != 100 {
		t.Fatalf("spent: %+v", l)
	}
	// Re-authorization allows without double-debit.
	d2, err := a.Authorize(ctx, tn, ef.ID, rn0)
	if err != nil || !d2.Allow {
		t.Fatalf("re-authorize: %+v %v", d2, err)
	}
	l, _ = s.GetLedger(ctx, tn, "lg_"+cv)
	if l.SpentMinor != 100 {
		t.Fatalf("double debit: %+v", l)
	}
}

func TestAuthorizeRefusals(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	a := &Authorizer{Pool: p, Costs: map[string]int64{"book": 100}}
	m := machine.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv, rn0 := fixture(t, s, 1000)
	// Stale: proposed at gen 0, conv moved to gen 1.
	stale, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cv, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cv, machine.Takeover, ""); err != nil {
		t.Fatal(err)
	}
	d, err := a.Authorize(ctx, tn, stale.ID, rn0)
	if err != nil || d.Allow || d.Reason != ReasonStaleGeneration {
		t.Fatalf("stale: %+v %v", d, err)
	}
	l, _ := s.GetLedger(ctx, tn, "lg_"+cv)
	if l.SpentMinor != 0 {
		t.Fatalf("stale debited: %+v", l)
	}
	// Unknown kind refuses without debit.
	weird, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "teleport", mk(t, "key"), 1)
	if err != nil {
		t.Fatal(err)
	}
	d, err = a.Authorize(ctx, tn, weird.ID, rn0)
	if err != nil || d.Allow || d.Reason != ReasonUnknownKind {
		t.Fatalf("unknown kind: %+v %v", d, err)
	}
	// Missing effect is NotFound (no phantom authorization).
	if _, err := a.Authorize(ctx, tn, "ef_nobody", rn0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestAuthorizeBudgetFailures(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	a := &Authorizer{Pool: p, Costs: map[string]int64{"book": 100}}
	ctx, cancel := ctxTest()
	defer cancel()
	// Exhausted cap: transient error (raise/resume re-drives), effect
	// stays pending, nothing debited.
	tn, cv, rn0 := fixture(t, s, 50)
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Authorize(ctx, tn, ef.ID, rn0)
	if !errors.Is(err, store.ErrBudgetExhausted) {
		t.Fatalf("exhausted: %v", err)
	}
	got, _ := s.GetEffect(ctx, tn, ef.ID)
	if got.Status != store.EffectPending {
		t.Fatalf("exhausted moved: %+v", got)
	}
	// Missing ledger: loud setup error, effect untouched.
	tn2 := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn2, "t"); err != nil {
		t.Fatal(err)
	}
	pr := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tn2, pr, "p"); err != nil {
		t.Fatal(err)
	}
	ct := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tn2, ct, "c"); err != nil {
		t.Fatal(err)
	}
	cv2 := mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tn2, cv2, pr, ct); err != nil {
		t.Fatal(err)
	}
	ef2, err := s.CreateEffect(ctx, tn2, mk(t, "ef"), cv2, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authorize(ctx, tn2, ef2.ID, ""); !errors.Is(err, ErrBudgetUnavailable) {
		t.Fatalf("missing ledger: %v", err)
	}
}

func TestAuthorizeConcurrentSingleDebit(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	a := &Authorizer{Pool: p, Costs: map[string]int64{"book": 100}}
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv, rn0 := fixture(t, s, 10000)
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := ctxTest()
			defer cancel()
			d, err := a.Authorize(c, tn, ef.ID, rn0)
			if err != nil {
				errs <- err
				return
			}
			if !d.Allow {
				errs <- errors.New("concurrent authorize refused")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent: %v", err)
	}
	l, _ := s.GetLedger(ctx, tn, "lg_"+cv)
	if l.SpentMinor != 100 {
		t.Fatalf("spent=%d, want exactly 100 (double debit)", l.SpentMinor)
	}
}
