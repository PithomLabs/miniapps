package projector

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"reflect"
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

// TestBucketFor pins the A-15 bucket mapping for every A-10 state
// (pure, hermetic).
func TestBucketFor(t *testing.T) {
	cases := map[string]string{
		store.ConvNew:         BucketRunningQuietly,
		store.ConvActiveAgent: BucketRunningQuietly,
		store.ConvActiveHuman: BucketRunningQuietly,
		store.ConvNeedsOwner:  BucketNeedsYou,
		store.ConvFailed:      BucketNeedsYou,
		store.ConvResolved:    BucketDoneToday,
		store.ConvClosed:      BucketDoneToday,
	}
	if len(cases) != 7 {
		t.Fatalf("states: %d, want 7", len(cases))
	}
	for state, want := range cases {
		if got := BucketFor(state); got != want {
			t.Errorf("state %s: bucket %s, want %s", state, got, want)
		}
	}
	if got := BucketFor("bogus"); got != BucketRunningQuietly {
		t.Errorf("unknown state: %s (fail-open to the pipeline bucket by design)", got)
	}
}

// TestBuildPure proves derivation is deterministic and shaped (pure,
// hermetic).
func TestBuildPure(t *testing.T) {
	d := Domain{
		Conversation: store.Conversation{ID: "cv_1", TenantID: "tn_1", State: store.ConvActiveAgent},
		Contact:      store.Contact{DisplayName: "Ann"},
		Messages: []store.Message{
			{Direction: store.MsgIn, Channel: "slack"},
			{Direction: store.MsgOut, Channel: "slack"},
		},
		ReceiptRefs: []string{"rc_2", "rc_1"},
	}
	a, b := Build(d), Build(d)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("nondeterministic:\n%+v\n%+v", a, b)
	}
	if a.Title != "Ann" || a.Bucket != BucketRunningQuietly {
		t.Fatalf("item: %+v", a)
	}
	want := "active_agent · 2 messages · last out slack"
	if a.Subtitle != want {
		t.Fatalf("subtitle %q, want %q", a.Subtitle, want)
	}
	empty := Build(Domain{Conversation: store.Conversation{State: store.ConvNew}})
	if empty.Subtitle != "new · no messages yet" {
		t.Fatalf("empty subtitle %q", empty.Subtitle)
	}
	if empty.ReceiptRefs == nil {
		t.Fatal("nil receipt refs (must be [])")
	}
}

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
	if _, err := s.CreateContact(ctx, tenant, ct, "Ann"); err != nil {
		t.Fatal(err)
	}
	conv = mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, conv, pr, ct); err != nil {
		t.Fatal(err)
	}
	return tenant, conv
}

// TestRebuildRoundTrip proves projection<->domain consistency in the
// lawful direction: the row matches current domain state.
func TestRebuildRoundTrip(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	pr := New(s)
	m := machine.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fresh(t, s)
	if _, err := s.AppendMessage(ctx, tn, mk(t, "ms"), cv, store.MsgIn, "slack", "", "hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Transition(ctx, tn, cv, machine.AcceptInbound, ""); err != nil {
		t.Fatal(err)
	}
	rn, err := s.CreateAgentRun(ctx, tn, mk(t, "rn"), cv, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	tc, err := s.RecordToolCall(ctx, tn, mk(t, "tc"), rn.ID, "book", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteToolCall(ctx, tn, tc.ID, "ok", "rc_tool1"); err != nil {
		t.Fatal(err)
	}
	it, err := pr.Rebuild(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if it.Bucket != BucketRunningQuietly || it.Title != "Ann" {
		t.Fatalf("item: %+v", it)
	}
	if len(it.ReceiptRefs) != 1 || it.ReceiptRefs[0] != "rc_tool1" {
		t.Fatalf("refs: %+v", it)
	}
	stored, err := s.GetProjection(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Bucket != it.Bucket || stored.Title != it.Title || stored.Subtitle != it.Subtitle {
		t.Fatalf("stored != returned:\n%+v\n%+v", stored, it)
	}
	// State move re-projects: escalate lands in needs_you.
	if _, err := m.Transition(ctx, tn, cv, machine.Escalate, "help"); err != nil {
		t.Fatal(err)
	}
	it2, err := pr.Rebuild(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if it2.Bucket != BucketNeedsYou {
		t.Fatalf("escalated item: %+v", it2)
	}
	got, err := s.ListProjectionsByBucket(ctx, tn, BucketNeedsYou)
	if err != nil || len(got) != 1 || got[0].ConversationID != cv {
		t.Fatalf("bucket list: %+v %v", got, err)
	}
	// Cross-tenant: invisible and unbuildable.
	if _, err := pr.Rebuild(ctx, "tn_nobody", cv); err != store.ErrNotFound {
		t.Fatalf("foreign rebuild: %v", err)
	}
	if _, err := s.GetProjection(ctx, "tn_nobody", cv); err != store.ErrNotFound {
		t.Fatalf("foreign read: %v", err)
	}
	empty, err := s.ListProjectionsByBucket(ctx, "tn_nobody", BucketNeedsYou)
	if err != nil || len(empty) != 0 {
		t.Fatalf("foreign list: %+v %v", empty, err)
	}
}

// TestRebuildIdempotent proves repeated rebuilds converge
// byte-identical (modulo updated_at).
func TestRebuildIdempotent(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	pr := New(s)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fresh(t, s)
	if _, err := s.AppendMessage(ctx, tn, mk(t, "ms"), cv, store.MsgIn, "slack", "", "hi"); err != nil {
		t.Fatal(err)
	}
	first, err := pr.Rebuild(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	second, err := pr.Rebuild(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	a, b := *first, *second
	a.UpdatedAt, b.UpdatedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("diverged:\n%+v\n%+v", a, b)
	}
	// Full-tenant rebuild converges too (and counts honestly).
	n, err := pr.RebuildTenant(ctx, tn)
	if err != nil || n != 1 {
		t.Fatalf("rebuild-tenant: %d %v", n, err)
	}
	third, err := s.GetProjection(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if third.Bucket != first.Bucket || third.Subtitle != first.Subtitle {
		t.Fatalf("tenant rebuild diverged: %+v vs %+v", third, first)
	}
}

// TestProjectionNeverAuthoritative enforces the read-model-only
// contract in BOTH directions:
//  1. Compile-time: domain packages (store, machine, db, v1) never
//     import the projector (go list -deps assertion, hermetic).
//  2. Behavior: mutating a projection row changes NOTHING about the
//     domain (rebuild overwrites the lie from domain truth).
func TestProjectionNeverAuthoritative(t *testing.T) {
	domainPkgs := []string{
		"github.com/PithomLabs/miniapps/distance/db",
		"github.com/PithomLabs/miniapps/distance/db/store",
		"github.com/PithomLabs/miniapps/distance/db/machine",
		"github.com/PithomLabs/miniapps/distance/core/runtime/v1",
	}
	for _, pkg := range domainPkgs {
		out, err := exec.Command("go", "list", "-deps", pkg).CombinedOutput()
		if err != nil {
			t.Fatalf("go list %s: %v\n%s", pkg, err, out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "distance/db/projector") {
				t.Fatalf("%s depends on the projector (read-back path)", pkg)
			}
		}
	}

	p := testPool(t)
	s := store.New(p)
	pr := New(s)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fresh(t, s)
	if _, err := pr.Rebuild(ctx, tn, cv); err != nil {
		t.Fatal(err)
	}
	// Lie directly in the projection row (simulates a stale/wrong
	// read-model): the domain must not notice or care.
	if _, err := p.Exec(ctx, `UPDATE items_projection SET bucket = 'needs_you',
		title = 'LIAR', subtitle = 'lies' WHERE conversation_id = $1`, cv); err != nil {
		t.Fatal(err)
	}
	conv, err := s.GetConversation(ctx, tn, cv)
	if err != nil || conv.State != store.ConvNew {
		t.Fatalf("domain moved: %+v %v", conv, err)
	}
	// Rebuild overwrites the lie from domain truth.
	fixed, err := pr.Rebuild(ctx, tn, cv)
	if err != nil {
		t.Fatal(err)
	}
	if fixed.Bucket != BucketRunningQuietly || fixed.Title != "Ann" {
		t.Fatalf("rebuild kept the lie: %+v", fixed)
	}
}
