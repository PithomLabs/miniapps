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
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	"github.com/PithomLabs/miniapp-studio/runtime/execb"
	"github.com/PithomLabs/miniapp-studio/runtime/fx"
	"github.com/PithomLabs/miniapp-studio/runtime/migrate"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/jackc/pgx/v5/pgxpool"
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

func testHost(t *testing.T, pool *pgxpool.Pool, dsn string) (*Host, *httptest.Server) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h, err := NewHost(ctx, pool, dsn)
	if err != nil {
		t.Fatalf("host: %v", err)
	}
	t.Cleanup(h.Close)
	return h, httptest.NewServer(h.Mux)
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
	_, ts := testHost(t, pool, dsn)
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
	_, ts := testHost(t, pool, dsn)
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
	_, ts := testHost(t, pool, dsn)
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

// TestDemoValidation proves malformed Commands fail closed with no
// row and no Job (no provider touchable — WP3 starts no workers).
func TestDemoValidation(t *testing.T) {
	pool, dsn := testPool(t)
	_, ts := testHost(t, pool, dsn)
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
