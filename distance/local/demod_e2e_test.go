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

// TestLifecycleDemoFlow proves the Class D demo path end to end
// with real processes and a real database: browser starts two
// approvals, approves one and rejects the other, and both results
// report the readback-verified applied status. Duplicate/stale
// safety and the durable-wait proof live in the demo package
// battery; this drill proves the served path for both outcomes.
func TestLifecycleDemoFlow(t *testing.T) {
	dsn := testDSNLifecycle(t)
	migrateAll(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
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
	call := func(path, body string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest("POST", uiBase+path, strings.NewReader(body))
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
			t.Fatalf("POST %s: %d %+v", path, resp.StatusCode, out)
		}
		return out
	}
	for _, tc := range []struct{ decision, status string }{
		{"approve", "approved"},
		{"reject", "rejected"},
	} {
		started := call("/demo/d-start", `{"title":"drill approval"}`)
		reqID, _ := started["request_id"].(string)
		ref, _ := started["exec_ref"].(string)
		if reqID == "" || ref == "" {
			t.Fatalf("started: %+v", started)
		}
		decided := call("/demo/d-decide", fmt.Sprintf(
			`{"exec_ref":%q,"request_id":%q,"decision":%q}`, ref, reqID, tc.decision))
		if decided["decision"] != tc.decision || decided["status"] != tc.status {
			t.Fatalf("decided: %+v (want %s)", decided, tc.status)
		}
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM service_requests
			WHERE id = $1 AND tenant_id = 'tn_demo01'`, reqID).Scan(&status); err != nil || status != tc.status {
			t.Fatalf("row: %q %v (want %s)", status, err, tc.status)
		}
	}
}
