package main

// Mom-through-executor proof (AP1-A-03): the REAL mom handlers
// (same functions, imported from ops/) driven through the REAL
// executor + HTTP ingress on Docker PG. Needs TEST_MOM_DATABASE_URL
// (task mompop:host:test provisions it); SKIPS honestly without it.
// This nested module never builds in the sandbox (parent ./...
// skips nested modules) — the sandbox proves the stdlib surface,
// this suite proves execution. Both green, different contexts.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/migrate"

	"github.com/PithomLabs/miniapps/mom-n-pop/ops"
)

// migrateUp prepares schema through the REAL release migrator
// (F-05: test setup uses release tooling, never MigrateTestDB).
func migrateUp(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	reg, err := miniappRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Migrate(ctx, pool, reg); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
}

func testMux(t *testing.T) *http.ServeMux {
	t.Helper()
	dsn := os.Getenv("TEST_MOM_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_MOM_DATABASE_URL unset (mom host leg NOT RUN here)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	migrateUp(t, ctx, pool)
	if _, err := pool.Exec(ctx, `TRUNCATE miniapp_command_results`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	mux, err := NewMux(pool)
	if err != nil {
		t.Fatal(err)
	}
	return mux
}

func post(t *testing.T, mux *http.ServeMux, pattern, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, pattern, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestMomCreateGetSearch(t *testing.T) {
	mux := testMux(t)
	// Create (real handler through real executor).
	rec := post(t, mux, "/estimate.create", `{"EstimateID":"e-9","Customer":"Test","AmountCents":500}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Status":"draft"`) {
		t.Fatalf("create: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Duplicate converges (same body → recorded, no re-execution).
	rec = post(t, mux, "/estimate.create", `{"EstimateID":"e-9","Customer":"Test","AmountCents":500}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Status":"draft"`) {
		t.Fatalf("dup: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Conflict (same key, different input) → 409.
	rec = post(t, mux, "/estimate.create", `{"EstimateID":"e-9","Customer":"Other","AmountCents":1}`)
	if rec.Code != 409 {
		t.Fatalf("conflict: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Invalid input → 422 definite business error.
	rec = post(t, mux, "/estimate.create", `{"EstimateID":"","Customer":"","AmountCents":0}`)
	if rec.Code != 422 {
		t.Fatalf("invalid: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Get a seeded draft → 200.
	rec = post(t, mux, "/estimate.get", `{"EstimateID":"e-001"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Rivera") {
		t.Fatalf("get: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Get a miss → 422 (definite not-found, not 500).
	rec = post(t, mux, "/estimate.get", `{"EstimateID":"missing"}`)
	if rec.Code != 422 {
		t.Fatalf("miss: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Search → 200 with stable demo rows.
	rec = post(t, mux, "/lead.search", `{"Query":"rewire"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "l-2") {
		t.Fatalf("search: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestMomFollowupE2E is the B slice proof: the REAL followup Job
// through the REAL Job runtime + worker + stub mailer,
// exactly-once end to end, then detached replay converges (no
// second job, no second provider call).
func TestMomFollowupE2E(t *testing.T) {
	dsn := os.Getenv("TEST_MOM_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_MOM_DATABASE_URL unset (mom B leg NOT RUN here)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"sent":true}`))
	}))
	t.Cleanup(srv.Close)
	migrateUp(t, ctx, pool)
	jr, err := NewJobRuntime(ctx, pool, dsn, srv.URL)
	if err != nil {
		t.Fatalf("jobs: %v", err)
	}
	t.Cleanup(jr.Close)
	for _, tbl := range []string{"miniapp_job_intake", "river_job", "kernel_idempotency",
		"kernel_effects", "kernel_attempts", "kernel_receipts", "miniapp_step_markers"} {
		if _, err := pool.Exec(ctx, `TRUNCATE `+tbl); err != nil {
			t.Fatalf("truncate %s: %v", tbl, err)
		}
	}
	if err := jr.Client.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = jr.Client.Stop(context.Background()) })
	src := execa.TriggerSource{Kind: "schedule", TriggerID: "mom-nightly", Occurrence: "e2e-1"}
	ref1, err := jr.Exec.StartDetached(ctx, "demo-tenant", "estimate.followup",
		ops.FollowupInput{EstimateID: "e-001"}, src)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	// Bounded wait on real state: the provider hit.
	deadline := time.Now().Add(30 * time.Second)
	for hits.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("followup never executed")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Replay converges: same ref, no second hit.
	ref2, err := jr.Exec.StartDetached(ctx, "demo-tenant", "estimate.followup",
		ops.FollowupInput{EstimateID: "e-001"}, src)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if ref1 != ref2 {
		t.Fatalf("refs diverged: %s vs %s", ref1, ref2)
	}
	time.Sleep(2 * time.Second) // redelivery window: hits must NOT grow
	if got := hits.Load(); got != 1 {
		t.Fatalf("mailer hits = %d, want exactly 1", got)
	}
}

// scratchDB creates an empty sibling database (fresh-DB legs:
// stale/drift refusal need isolation from the shared suite DB).
func scratchDB(t *testing.T, ctx context.Context, dsn, name string) (string, func()) {
	t.Helper()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	db := fmt.Sprintf("%s_%d", name, time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+pgxIdentifier(db)); err != nil {
		t.Fatalf("create db: %v", err)
	}
	// NOTE: pgx Config.ConnString() ignores a mutated Database
	// field (rebuilds the original URL) — switch by URL surgery.
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + db
	cleanup := func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		a, err := pgxpool.New(c, dsn)
		if err != nil {
			return
		}
		defer a.Close()
		_, _ = a.Exec(c, `DROP DATABASE IF EXISTS `+pgxIdentifier(db))
	}
	return u.String(), cleanup
}

func pgxIdentifier(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// TestHostRefusesStaleSchema: an unprepared database refuses
// startup with direction (never migrates itself, never runs
// against missing tables).
func TestHostRefusesStaleSchema(t *testing.T) {
	dsn := os.Getenv("TEST_MOM_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_MOM_DATABASE_URL unset (mom F-05b leg NOT RUN here)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sdsn, cleanup := scratchDB(t, ctx, dsn, "momstale")
	defer cleanup()
	pool, err := pgxpool.New(ctx, sdsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := requirePreparedSchema(ctx, pool); err == nil {
		t.Fatal("stale schema ACCEPTED (must refuse)")
	} else if !strings.Contains(err.Error(), "studio-migrate up") {
		t.Fatalf("refusal = %v (must direct to studio-migrate up)", err)
	}
	if _, err := NewJobRuntime(ctx, pool, sdsn, "http://127.0.0.1:1"); err == nil {
		t.Fatal("job runtime STARTED on stale schema (must refuse)")
	} else if !strings.Contains(err.Error(), "refusing start") {
		t.Fatalf("refusal = %v", err)
	}
}

// TestHostRefusesDrift: a checksum-tampered history refuses
// startup (drift detected — binary/DB skew, align the deploy).
func TestHostRefusesDrift(t *testing.T) {
	dsn := os.Getenv("TEST_MOM_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_MOM_DATABASE_URL unset (mom F-05b leg NOT RUN here)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sdsn, cleanup := scratchDB(t, ctx, dsn, "momdrift")
	defer cleanup()
	pool, err := pgxpool.New(ctx, sdsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	migrateUp(t, ctx, pool)
	if err := requirePreparedSchema(ctx, pool); err != nil {
		t.Fatalf("prepared schema refused: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE miniapp_schema_migrations
SET checksum = 'deadbeef' WHERE module = 'fx' AND version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := requirePreparedSchema(ctx, pool); err == nil {
		t.Fatal("drifted schema ACCEPTED (must refuse)")
	} else if !strings.Contains(err.Error(), "DRIFT") {
		t.Fatalf("refusal = %v (must name drift)", err)
	}
}
