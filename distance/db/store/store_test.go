package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
	idSeq    atomic.Int64
)

// testPool migrates once and returns the shared pool. DB legs skip
// without DISTANCE_TEST_DATABASE_URL (hermetic-compatible).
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

// mk mints a unique row ID per test (tests share one database;
// uniqueness replaces truncation).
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

// chain builds tenant -> project -> contact -> conversation and
// returns their IDs.
func chain(t *testing.T, s *Store) (tenant, project, contact, conv string) {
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
	conv = mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, conv, project, contact); err != nil {
		t.Fatal(err)
	}
	return tenant, project, contact, conv
}

func TestNewIDShape(t *testing.T) {
	// Pure unit leg (no DB): shape + uniqueness only.
	a, err := NewID("cv")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewID("cv")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a, "cv_") || len(a) != 3+32 {
		t.Fatalf("bad shape %q", a)
	}
	if a == b {
		t.Fatal("IDs collided")
	}
	for _, c := range a[3:] {
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			continue
		}
		t.Fatalf("non-hex char %q in %q", c, a)
	}
}

func TestTenancyRoundTrip(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn := mk(t, "tn")
	if err := s.VerifyTenant(ctx, tn); err != ErrNotFound {
		t.Fatalf("verify missing: %v", err)
	}
	if _, err := s.CreateTenant(ctx, tn, "acme"); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyTenant(ctx, tn); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, err := s.CreateTenant(ctx, tn, "dup"); err != ErrAlreadyExists {
		t.Fatalf("dup tenant: %v", err)
	}
	pr := mk(t, "pr")
	p, err := s.CreateProject(ctx, tn, pr, "web")
	if err != nil {
		t.Fatal(err)
	}
	if p.TenantID != tn || p.Name != "web" {
		t.Fatalf("project: %+v", p)
	}
	got, err := s.GetProject(ctx, tn, pr)
	if err != nil || got.Name != "web" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.GetProject(ctx, "tn_nobody", pr); err != ErrNotFound {
		t.Fatalf("cross-tenant read: %v", err)
	}
	u, err := s.CreateUser(ctx, tn, mk(t, "us"), "op", "operator")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != "operator" {
		t.Fatalf("user: %+v", u)
	}
	gu, err := s.GetUserByHandle(ctx, tn, "op")
	if err != nil || gu.ID != u.ID {
		t.Fatalf("get user: %+v %v", gu, err)
	}
	if _, err := s.CreateUser(ctx, tn, mk(t, "us"), "op", "x"); err != ErrAlreadyExists {
		t.Fatalf("dup handle: %v", err)
	}
}

func TestContactsRoundTrip(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, _ := chain(t, s)
	ct := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tn, ct, "Ann"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetContact(ctx, tn, ct)
	if err != nil || got.DisplayName != "Ann" {
		t.Fatalf("get: %+v %v", got, err)
	}
	ci, err := s.CreateChannelIdentity(ctx, tn, mk(t, "ci"), ct, "slack", "U123")
	if err != nil {
		t.Fatal(err)
	}
	if ci.Channel != "slack" || ci.ExternalID != "U123" {
		t.Fatalf("identity: %+v", ci)
	}
	gci, err := s.GetChannelIdentity(ctx, tn, "slack", "U123")
	if err != nil || gci.ContactID != ct {
		t.Fatalf("resolve: %+v %v", gci, err)
	}
	// Same external ID on another tenant: the global unique blocks a
	// second row, so the second tenant sees NotFound (no leak).
	tn2 := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn2, "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetChannelIdentity(ctx, tn2, "slack", "U123"); err != ErrNotFound {
		t.Fatalf("cross-tenant resolve: %v", err)
	}
}

func TestConversationMessages(t *testing.T) {
	s := New(testPool(t))
	ctx, cancel := ctxTest()
	defer cancel()
	tn, _, _, cv := chain(t, s)
	c, err := s.GetConversation(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != ConvNew || c.Generation != 0 {
		t.Fatalf("fresh conv: %+v", c)
	}
	if _, err := s.AppendMessage(ctx, tn, mk(t, "ms"), cv, MsgIn, "slack", "", "hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendMessage(ctx, tn, mk(t, "ms"), cv, MsgOut, "slack", "thr1", "hello"); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Direction != MsgIn || msgs[1].ThreadRef != "thr1" {
		t.Fatalf("messages: %+v", msgs)
	}
	if _, err := s.RecordEvent(ctx, tn, mk(t, "ev"), cv, "dispatch", []byte(`{"run":"r1"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.PinConversationDigests(ctx, tn, cv, "pol1", "kb1"); err != nil {
		t.Fatal(err)
	}
	pinned, err := s.GetConversation(ctx, tn, cv)
	if err != nil || pinned.PolicyDigest != "pol1" || pinned.KnowledgeDigest != "kb1" {
		t.Fatalf("pinned: %+v %v", pinned, err)
	}
}
