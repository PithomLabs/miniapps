package local

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapps/distance/db/seed"
)

// TestLifecycleDemoBatch proves the Class C demo path end to end
// with real processes and a real database: browser clicks Run on
// example C → UI relays → Core starts the import batch → the
// worker stores all three fixture records → the result reports
// the readback-verified count. Per-record convergence and
// re-entry are proven in the demo package battery; this drill
// proves the served path.
func TestLifecycleDemoBatch(t *testing.T) {
	dsn := testDSNLifecycle(t)
	migrateAll(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := seed.SeedDemo(ctx, pool); err != nil {
		t.Fatalf("demo seed: %v", err)
	}

	bin := buildServe(t)
	uiP := startRole(t, bin, dsn, RoleUI, testUIPort)
	core := startRole(t, bin, dsn, RoleCore, testCorePort)
	defer func() { _ = uiP.Kill(); _ = core.Kill() }()
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	uiBase := fmt.Sprintf("http://127.0.0.1:%d", testUIPort)

	jar := &cookieJar{}
	browserGet(t, jar, uiBase+"/")
	req, _ := http.NewRequest("POST", uiBase+"/demo/c", strings.NewReader(`{}`))
	jar.apply(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", jar.csrf())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 {
		t.Fatalf("demo/c: %d %+v", resp.StatusCode, out)
	}
	if out["imported"] != float64(3) || out["key"] == "" {
		t.Fatalf("demo result: %+v", out)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM service_requests
		WHERE tenant_id = 'tn_demo01' AND id LIKE 'rec-%' AND status = 'imported'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("imported rows: %d %v", n, err)
	}
}
