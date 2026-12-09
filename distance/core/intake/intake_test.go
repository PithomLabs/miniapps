package intake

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

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/core/jobs"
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

// core wires intake on the shared pool: bare River client (insert-only,
// per the adapter's documented seam), Core tenant auth, machine.
func core(t *testing.T, p *pgxpool.Pool) *Core {
	t.Helper()
	s := store.New(p)
	client, err := riverqueue.NewClient(riverpgxv5.New(p), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return &Core{Pool: p, Client: client, Auth: auth.CoreTenantAuth{Store: s}, Mach: machine.New(p)}
}

func fixtureTenant(t *testing.T, s *store.Store) (tenant, project, contact string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tenant = mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tenant, "t"); err != nil {
		t.Fatal(err)
	}
	project = mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, project, "p"); err != nil {
		t.Fatal(err)
	}
	contact = mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, contact, "c"); err != nil {
		t.Fatal(err)
	}
	return tenant, project, contact
}

func count(t *testing.T, p *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	var n int
	if err := p.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAcceptNewConversation(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, s)
	got, err := c.Accept(ctx, Inbound{
		TenantID: tn, ProjectID: pr, Channel: "slack",
		EventID: mk(t, "evt"), ContactID: ct, Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsNew || !got.Dispatched || got.RunID == "" || got.MessageID == "" {
		t.Fatalf("acceptance: %+v", got)
	}
	conv, err := s.GetConversation(ctx, tn, got.ConversationID)
	if err != nil || conv.State != store.ConvActiveAgent {
		t.Fatalf("conv: %+v %v", conv, err)
	}
	rn, err := s.GetAgentRun(ctx, tn, got.RunID)
	if err != nil || rn.GenerationAtStart != 0 {
		t.Fatalf("run: %+v %v", rn, err)
	}
	// Exactly one dispatch job, tenant-stamped, on the agent queue.
	n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.dispatch'
		AND args->>'run_id' = $1 AND args->>'tenant_id' = $2 AND queue = 'agent'`,
		got.RunID, tn)
	if n != 1 {
		t.Fatalf("dispatch jobs: %d", n)
	}
	l, err := s.GetLedger(ctx, tn, "lg_"+got.ConversationID)
	if err != nil || l.CapMinor != 0 {
		t.Fatalf("ledger: %+v %v", l, err)
	}
}

func TestDuplicateConverges(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, s)
	dupEvt := mk(t, "evt")
	first, err := c.Accept(ctx, Inbound{
		TenantID: tn, ProjectID: pr, Channel: "slack",
		EventID: dupEvt, ContactID: ct, Body: "hi",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Same event re-presented against an UNKNOWN conversation claim:
	// NotFound (explicit convs must exist; no phantom routing).
	other := mk(t, "cv")
	if _, err := c.Accept(ctx, Inbound{
		TenantID: tn, ProjectID: pr, Channel: "slack",
		EventID: dupEvt, ContactID: ct, ConversationID: other, Body: "hi",
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown conv: %v", err)
	}
	// True duplicate: same event, routed (no explicit conv).
	third, err := c.Accept(ctx, Inbound{
		TenantID: tn, ProjectID: pr, Channel: "slack",
		EventID: dupEvt, ContactID: ct, Body: "hi",
	})
	if err != nil {
		t.Fatal(err)
	}
	if third.IsNew || third.ConversationID != first.ConversationID {
		t.Fatalf("duplicate: %+v want conv %s", third, first.ConversationID)
	}
	if third.RunID != "" || third.Dispatched {
		t.Fatalf("duplicate carried work: %+v", third)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM agent_runs WHERE conversation_id = $1`, first.ConversationID); n != 1 {
		t.Fatalf("runs: %d", n)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM messages WHERE conversation_id = $1`, first.ConversationID); n != 1 {
		t.Fatalf("messages: %d", n)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.dispatch' AND args->>'conversation_id' = $1`, first.ConversationID); n != 1 {
		t.Fatalf("jobs: %d", n)
	}
}

func TestFollowUpOnIntakeConversation(t *testing.T) {
	// Regression (D-P4-06 found it): two accepts routed to the SAME
	// intake-created conversation re-enter ledger creation. Raw
	// duplicate errors would abort the accept tx; Ensure converges.
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, s)
	first, err := c.Accept(ctx, Inbound{
		TenantID: tn, ProjectID: pr, Channel: "slack",
		EventID: mk(t, "evt"), ContactID: ct, Body: "one",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.Accept(ctx, Inbound{
		TenantID: tn, ProjectID: pr, Channel: "slack",
		EventID: mk(t, "evt"), ContactID: ct, Body: "two",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.ConversationID != first.ConversationID || !second.Dispatched {
		t.Fatalf("follow-up: %+v", second)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM messages WHERE conversation_id = $1`, first.ConversationID); n != 2 {
		t.Fatalf("messages: %d", n)
	}
}

func TestFollowUpDispatchMatrix(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	m := machine.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, s)
	newConv := func(t *testing.T) string {
		cv := mk(t, "cv")
		if _, err := s.CreateConversation(ctx, tn, cv, pr, ct); err != nil {
			t.Fatal(err)
		}
		return cv
	}
	accept := func(cv string) (*Acceptance, error) {
		return c.Accept(ctx, Inbound{TenantID: tn, ProjectID: pr,
			Channel: "slack", EventID: mk(t, "evt"), ContactID: ct,
			ConversationID: cv, Body: "x"})
	}
	// active_agent follow-up dispatches a second run.
	cvA := newConv(t)
	if _, err := m.Transition(ctx, tn, cvA, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	a, err := accept(cvA)
	if err != nil || !a.Dispatched || a.RunID == "" {
		t.Fatalf("follow-up: %+v %v", a, err)
	}
	// Human-held / needs-owner / terminal: message yes, dispatch no.
	cvH := newConv(t)
	if _, err := m.Transition(ctx, tn, cvH, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cvH, machine.Takeover, ""); err != nil {
		t.Fatal(err)
	}
	h, err := accept(cvH)
	if err != nil || h.Dispatched || h.RunID != "" {
		t.Fatalf("human-held: %+v %v", h, err)
	}
	cvN := newConv(t)
	if _, err := m.Transition(ctx, tn, cvN, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cvN, machine.Escalate, ""); err != nil {
		t.Fatal(err)
	}
	n, err := accept(cvN)
	if err != nil || n.Dispatched {
		t.Fatalf("needs-owner: %+v %v", n, err)
	}
	if k := count(t, p, `SELECT COUNT(*) FROM messages WHERE conversation_id = $1`, cvN); k != 1 {
		t.Fatalf("needs-owner messages: %d", k)
	}
	// Closed refuses loudly with zero new rows.
	cvC := newConv(t)
	if _, err := m.Transition(ctx, tn, cvC, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cvC, machine.Complete, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cvC, machine.SweepClose, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(cvC); err != store.ErrClosed {
		t.Fatalf("closed conv: %v", err)
	}
	if k := count(t, p, `SELECT COUNT(*) FROM messages WHERE conversation_id = $1`, cvC); k != 0 {
		t.Fatalf("closed messages: %d", k)
	}
}

func TestAcceptValidationAndAtomicity(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, pr, ct := fixtureTenant(t, s)
	for _, bad := range []Inbound{
		{Channel: "slack", EventID: mk(t, "evt"), ContactID: ct, ProjectID: pr},
		{TenantID: tn, EventID: mk(t, "evt"), ContactID: ct, ProjectID: pr},
		{TenantID: tn, Channel: "slack", ContactID: ct, ProjectID: pr},
		{TenantID: tn, Channel: "slack", EventID: mk(t, "evt"), ProjectID: pr},
		{TenantID: tn, Channel: "slack", EventID: mk(t, "evt"), ContactID: ct},
	} {
		if _, err := c.Accept(ctx, bad); err == nil {
			t.Fatalf("invalid accepted: %+v", bad)
		}
	}
	if _, err := c.Accept(ctx, Inbound{TenantID: "tn_nobody",
		ProjectID: pr, Channel: "slack", EventID: mk(t, "evt"), ContactID: ct}); err == nil {
		t.Fatal("unknown tenant accepted")
	}
	// Failed accepts leave zero rows anywhere.
	before := count(t, p, `SELECT COUNT(*) FROM messages WHERE tenant_id = $1`, tn)
	if _, err := c.Accept(ctx, Inbound{TenantID: tn, ProjectID: "pr_nobody",
		Channel: "slack", EventID: mk(t, "evt"), ContactID: ct}); err == nil {
		t.Fatal("bad project accepted")
	}
	after := count(t, p, `SELECT COUNT(*) FROM messages WHERE tenant_id = $1`, tn)
	if before != after {
		t.Fatalf("partial rows: %d -> %d", before, after)
	}
	if n := count(t, p, `SELECT COUNT(*) FROM agent_runs WHERE tenant_id = $1`, tn); n != 0 {
		t.Fatalf("partial runs: %d", n)
	}
}

func TestDispatchJobUniqueness(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, s)
	fixedRun := mk(t, "rn")
	mkArgs := func() *jobs.DispatchArgs {
		return &jobs.DispatchArgs{TenantArgs: &t1river.TenantArgs{},
			RunID: fixedRun, ConversationID: "cv_fixed"}
	}
	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := t1river.EnqueueTx(ctx, tx, c.Client, c.Auth, tn, mkArgs(), nil); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	tx2, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Same unique key re-inserted: River converges (no duplicate row,
	// no error) — defense-in-depth behind ClaimInbox.
	if _, err := t1river.EnqueueTx(ctx, tx2, c.Client, c.Auth, tn, mkArgs(), nil); err != nil {
		_ = tx2.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	n := count(t, p, `SELECT COUNT(*) FROM river_job WHERE kind = 'agent.dispatch'
		AND args->>'run_id' = $1`, fixedRun)
	if n != 1 {
		t.Fatalf("dispatch rows: %d", n)
	}
}

func TestCoreTenantAuth(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	c := core(t, p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _ := fixtureTenant(t, s)
	if err := c.Auth.VerifyTenant(ctx, tn); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := c.Auth.VerifyTenant(ctx, "tn_nobody"); err != t1river.ErrTenantUnknown {
		t.Fatalf("unknown: %v", err)
	}
}
