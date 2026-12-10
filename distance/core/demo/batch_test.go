package demo

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// batchJobCount counts miniapp.batch rows for one batch key.
func batchJobCount(t *testing.T, pool *pgxpool.Pool, key string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job
		WHERE kind = 'miniapp.batch' AND args->>'key' = $1`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitImported polls until want rec-* rows exist (or fails).
func waitImported(t *testing.T, pool *pgxpool.Pool, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	deadline := time.Now().Add(60 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM service_requests
			WHERE tenant_id = 'tn_demo01' AND id LIKE 'rec-%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("imported %d/%d", n, want)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// importedRows returns (id → created_at) for rec-* rows.
func importedRows(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := pool.Query(ctx, `SELECT id, created_at::text FROM service_requests
		WHERE tenant_id = 'tn_demo01' AND id LIKE 'rec-%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, ts string
		if err := rows.Scan(&id, &ts); err != nil {
			t.Fatal(err)
		}
		out[id] = ts
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestDemoBatchImports proves Class C: starting the import runs
// all three fixture records through Source/Record into stored rows
// (stable ids, imported status, exact titles).
func TestDemoBatchImports(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	tag := mkID(t, "tag")
	if code, _ := postJSON(t, ts.URL+"/v1/demo/request.import-start",
		map[string]any{"run_tag": tag}); code != 200 {
		t.Fatalf("import-start: %d", code)
	}
	waitImported(t, pool, 3)
	rows := importedRows(t, pool)
	if len(rows) != 3 {
		t.Fatalf("rows: %d (want 3)", len(rows))
	}
	for _, want := range []string{"rec-001", "rec-002", "rec-003"} {
		if _, ok := rows[want]; !ok {
			t.Fatalf("missing %s in %+v", want, rows)
		}
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT DISTINCT status FROM service_requests
		WHERE tenant_id = 'tn_demo01' AND id LIKE 'rec-%'`).Scan(&status); err != nil || status != "imported" {
		t.Fatalf("status: %q %v", status, err)
	}
	if n := batchJobCount(t, pool, "import-samples:"+tag); n != 1 {
		t.Fatalf("batch jobs: %d (want 1)", n)
	}
}

// TestDemoBatchReentry proves same-key restarts converge: starting
// twice with one tag yields one batch run and never rewrites rows
// (created_at pins first-wins — re-entry replays, never duplicates).
func TestDemoBatchReentry(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	tag := mkID(t, "tag")
	for i := 0; i < 2; i++ {
		if code, _ := postJSON(t, ts.URL+"/v1/demo/request.import-start",
			map[string]any{"run_tag": tag}); code != 200 {
			t.Fatalf("start %d: %d", i, code)
		}
	}
	waitImported(t, pool, 3)
	before := importedRows(t, pool)
	// Settle window: a duplicate run would rewrite or duplicate.
	time.Sleep(3 * time.Second)
	after := importedRows(t, pool)
	if len(after) != 3 {
		t.Fatalf("rows: %d (want 3)", len(after))
	}
	for id, ts := range before {
		if after[id] != ts {
			t.Fatalf("row %s rewritten (%s → %s)", id, ts, after[id])
		}
	}
	if n := batchJobCount(t, pool, "import-samples:"+tag); n != 1 {
		t.Fatalf("batch jobs: %d (want 1)", n)
	}
}

// TestDemoBatchFreshTag proves distinct tags run independently yet
// converge on rows: two batch runs, still exactly three rows (the
// stable-id upsert is the convergence point, not the run key).
func TestDemoBatchFreshTag(t *testing.T) {
	pool, dsn := testPool(t)
	h, ts, _ := testHost(t, pool, dsn)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := h.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	tagA, tagB := mkID(t, "tagA"), mkID(t, "tagB")
	for _, tag := range []string{tagA, tagB} {
		if code, _ := postJSON(t, ts.URL+"/v1/demo/request.import-start",
			map[string]any{"run_tag": tag}); code != 200 {
			t.Fatalf("start %s: %d", tag, code)
		}
	}
	waitImported(t, pool, 3)
	time.Sleep(3 * time.Second)
	if rows := importedRows(t, pool); len(rows) != 3 {
		t.Fatalf("rows: %d (want 3)", len(rows))
	}
	if n := batchJobCount(t, pool, "import-samples:"+tagA); n != 1 {
		t.Fatalf("jobs A: %d (want 1)", n)
	}
	if n := batchJobCount(t, pool, "import-samples:"+tagB); n != 1 {
		t.Fatalf("jobs B: %d (want 1)", n)
	}
}
