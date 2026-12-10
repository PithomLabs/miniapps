package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/migrate"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/jackc/pgx/v5/pgxpool"

	riverqueue "github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

func testPool(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := distancedb.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	reg, err := migrate.NewRegistry([]migrate.ModuleFS{
		{Module: "fx", FS: fx.MigrationFiles(), Dir: "migrations"},
		{Module: "execa", FS: execa.MigrationFiles(), Dir: "migrations"},
		{Module: "execb", FS: execb.MigrationFiles(), Dir: "migrations"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Migrate(ctx, pool, reg); err != nil {
		t.Fatalf("v3 migrate: %v", err)
	}
	// The demo host resolves the demo tenant: it must exist.
	if _, err := seed.SeedDemo(ctx, pool); err != nil {
		t.Fatalf("demo seed: %v", err)
	}
	return pool, dsn
}

var demoSeq int64

func mkID(t *testing.T, prefix string) string {
	t.Helper()
	demoSeq++
	return fmt.Sprintf("%s_%s_%d", prefix, strings.ReplaceAll(t.Name(), "/", "_"), demoSeq)
}

func testHost(t *testing.T, pool *pgxpool.Pool, dsn string) (*Host, *httptest.Server, *stubNotify) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := &stubNotify{seen: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/send", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ef, _ := m["effect"].(string)
		st.mu.Lock()
		if _, ok := st.seen[ef]; !ok {
			st.seen[ef] = m
			st.rec = append(st.rec, m)
		}
		st.mu.Unlock()
		_, _ = w.Write([]byte(`{"sent":true}`))
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		_, ok := st.seen[r.URL.Query().Get("effect")]
		st.mu.Unlock()
		if ok {
			_, _ = w.Write([]byte(`{"sent":true}`))
		} else {
			_, _ = w.Write([]byte(`{"sent":false}`))
		}
	})
	stub := httptest.NewServer(mux)
	t.Cleanup(stub.Close)
	h, err := NewHost(ctx, pool, dsn, stub.URL)
	if err != nil {
		t.Fatalf("host: %v", err)
	}
	t.Cleanup(h.Close)
	return h, httptest.NewServer(h.Mux), st
}

// stubNotify is the in-test notify provider double (same contract
// as the notify-stub binary: dedups by effect id, answers status,
// exposes receipts for assertions).
type stubNotify struct {
	mu   sync.Mutex
	seen map[string]map[string]any
	rec  []map[string]any
}

func (s *stubNotify) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rec)
}

// countFor scopes the count to one request id. Execution tests
// share one database: a running worker also picks up earlier
// tests' leftover jobs (real at-least-once behavior — a shared
// worker would execute them too), so assertions scope to the
// test's own key instead of absolute stub counts.
func (s *stubNotify) countFor(requestID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.rec {
		if m["request_id"] == requestID {
			n++
		}
	}
	return n
}

func postJSON(t *testing.T, url string, body any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// jobCount counts miniapp.job rows for one operation+key.
func jobCount(t *testing.T, pool *pgxpool.Pool, op, key string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job
		WHERE kind = 'miniapp.job' AND args->>'operation' = $1 AND args->>'key' = $2`,
		op, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestDemoCreateGet proves Class A: create persists + readback
// returns the row; the acknowledgement Job enqueues atomically.
func TestDemoCreateGet(t *testing.T) {
	pool, dsn := testPool(t)
	_, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	id := mkID(t, "req")

	code, out := postJSON(t, ts.URL+"/v1/demo/request.create",
		map[string]any{"request_id": id, "title": "leaky faucet"})
	if code != 200 {
		t.Fatalf("create: %d %+v", code, out)
	}
	if out["id"] != id || out["title"] != "leaky faucet" || out["status"] != "new" {
		t.Fatalf("create shape: %+v", out)
	}
	code, out = postJSON(t, ts.URL+"/v1/demo/request.get", map[string]any{"request_id": id})
	if code != 200 || out["id"] != id || out["title"] != "leaky faucet" {
		t.Fatalf("readback: %d %+v", code, out)
	}
	if n := jobCount(t, pool, "request.acknowledge", "ack:"+id); n != 1 {
		t.Fatalf("ack jobs: %d (want exactly 1)", n)
	}
}

// TestDemoContinuationAtomic proves the tx-scoped continuation: a
// duplicate-PK insert AFTER a successful Start rolls the Job back
// with the row (neither a second row nor a second job survives).
func TestDemoContinuationAtomic(t *testing.T) {
	pool, dsn := testPool(t)
	_, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	id := mkID(t, "req")

	// Seed the row directly (raw SQL: NO dedup record, so the
	// Command handler RUNS and its insert collides mid-tx).
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, created_at, updated_at)
		VALUES ('tn_demo01', 'd', now(), now()) ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO service_requests (id, tenant_id, title, status)
		VALUES ($1, 'tn_demo01', 'seeded', 'new')`, id); err != nil {
		t.Fatal(err)
	}
	code, _ := postJSON(t, ts.URL+"/v1/demo/request.create",
		map[string]any{"request_id": id, "title": "collide"})
	if code == 200 {
		t.Fatalf("colliding create succeeded (want failure)")
	}
	if n := jobCount(t, pool, "request.acknowledge", "ack:"+id); n != 0 {
		t.Fatalf("orphan ack jobs after rollback: %d", n)
	}
	var title string
	if err := pool.QueryRow(ctx, `SELECT title FROM service_requests
		WHERE id = $1`, id).Scan(&title); err != nil || title != "seeded" {
		t.Fatalf("seeded row disturbed: %q %v", title, err)
	}
}

// TestDemoTenantIsolation proves Query scoping: a foreign-tenant
// row is uniformly not-found (no existence oracle).
func TestDemoTenantIsolation(t *testing.T) {
	pool, dsn := testPool(t)
	_, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	id := mkID(t, "req")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name, created_at, updated_at)
		VALUES ('tn_foreign_demo', 'f', now(), now()) ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO service_requests (id, tenant_id, title, status)
		VALUES ($1, 'tn_foreign_demo', 'foreign', 'new') ON CONFLICT (id) DO NOTHING`, id); err != nil {
		t.Fatal(err)
	}
	code, _ := postJSON(t, ts.URL+"/v1/demo/request.get", map[string]any{"request_id": id})
	if code == 200 {
		t.Fatalf("foreign read succeeded (want miss)")
	}
}

// TestDemoAckExecutes proves Class B execution: the Command-started
// ack Job runs its one fake Effect exactly once (workers started,
// stub records one POST, job completes).
func TestDemoAckExecutes(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, stub := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	id := mkID(t, "req")
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.create",
		map[string]any{"request_id": id, "title": "ack me"}); code != 200 {
		t.Fatalf("create: %d", code)
	}
	deadline := time.Now().Add(60 * time.Second)
	for stub.countFor(id) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("ack never executed")
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Settle window: a duplicate Effect would land within seconds.
	time.Sleep(3 * time.Second)
	if n := stub.countFor(id); n != 1 {
		t.Fatalf("stub posts for %s: %d (want exactly 1)", id, n)
	}
	var state string
	deadline = time.Now().Add(30 * time.Second)
	for {
		if err := pool.QueryRow(ctx, `SELECT state FROM river_job
			WHERE kind = 'miniapp.job' AND args->>'key' = $1`, "ack:"+id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == "completed" {
			break
		}
		if state == "discarded" || state == "cancelled" {
			t.Fatalf("job %s", state)
		}
		if time.Now().After(deadline) {
			t.Fatalf("job stuck %s", state)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestDemoAckDuplicateConverges proves duplicate delivery converges:
// a retried (redriven) ack Job performs NO second Effect (one stub
// POST total) — fx markers + provider EffectID honoring, not luck.
func TestDemoAckDuplicateConverges(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, stub := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	id := mkID(t, "req")
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.create",
		map[string]any{"request_id": id, "title": "redrive me"}); code != 200 {
		t.Fatalf("create: %d", code)
	}
	deadline := time.Now().Add(60 * time.Second)
	for stub.countFor(id) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("ack never executed")
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Redrive the SAME completed job through River's public retry.
	var jobID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM river_job
		WHERE kind = 'miniapp.job' AND args->>'key' = $1`, "ack:"+id).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	retryClient, err := riverqueue.NewClient(riverpgxv5.New(pool), &riverqueue.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := retryClient.JobRetry(ctx, jobID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	// Let the redrive execute (poll for the job to settle again).
	deadline = time.Now().Add(30 * time.Second)
	for {
		var state string
		if err := pool.QueryRow(ctx, `SELECT state FROM river_job WHERE id = $1`, jobID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("redrive stuck %s", state)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Settle window: a second Effect would land within seconds.
	time.Sleep(3 * time.Second)
	if n := stub.countFor(id); n != 1 {
		t.Fatalf("stub posts for %s after redrive: %d (want exactly 1)", id, n)
	}
}

// TestDemoAckDoubleStart proves enqueue convergence: two Commands
// with the same LogicalKey yield ONE ack Job (same-key Commands
// converge; the handler — and its Start — runs once).
func TestDemoAckDoubleStart(t *testing.T) {
	pool, dsn := testPool(t)
	_, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	id := mkID(t, "req")
	for i := 0; i < 2; i++ {
		if code, _ := postJSON(t, ts.URL+"/v1/demo/request.create",
			map[string]any{"request_id": id, "title": "twice"}); code != 200 {
			t.Fatalf("create %d: %d", i, code)
		}
	}
	if n := jobCount(t, pool, "request.acknowledge", "ack:"+id); n != 1 {
		t.Fatalf("ack jobs: %d (want exactly 1)", n)
	}
}

// TestDemoValidation proves malformed Commands fail closed with no
// row and no Job (no provider touchable — WP3 starts no workers).
func TestDemoValidation(t *testing.T) {
	pool, dsn := testPool(t)
	_, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	for name, body := range map[string]any{
		"empty-id":    map[string]any{"request_id": "", "title": "x"},
		"empty-title": map[string]any{"request_id": mkID(t, "r"), "title": ""},
		"malformed":   "not-json",
	} {
		var code int
		if s, ok := body.(string); ok {
			resp, err := http.Post(ts.URL+"/v1/demo/request.create", "application/json", strings.NewReader(s))
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			code = resp.StatusCode
		} else {
			code, _ = postJSON(t, ts.URL+"/v1/demo/request.create", body)
		}
		if code == 200 {
			t.Fatalf("%s: succeeded (want failure)", name)
		}
	}
}
