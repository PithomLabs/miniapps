package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/PithomLabs/miniapps/distance/db/seed"
)

// testRefusePort serves the stale-schema refusal drill (fixed,
// loopback-only like the other drill ports).
const testRefusePort = 18091

// testNotifyPort serves the notify-stub sidecar (WP4 execution
// proof needs a real provider endpoint on the loop).
const testNotifyPort = 18092

func buildNotifyStub(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "notify-stub")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/notify-stub")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build notify-stub: %v\n%s", err, out)
	}
	return bin
}

// startNotifyStub runs the stub sidecar and waits for health.
func startNotifyStub(t *testing.T, bin string, port int) *os.Process {
	t.Helper()
	cmd := exec.Command(bin, "--port", fmt.Sprint(port))
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		t.Fatalf("start notify-stub: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(url); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return cmd.Process
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	t.Fatalf("notify-stub never healthy")
	return nil
}

// TestLifecycleDemoClassA proves the Class A demo path end to end
// with real processes and a real database: browser clicks Run on
// example A → UI relays → Core creates via the v3 Command and
// reads back via the Query → the result names the stored request.
// The acknowledgement Job row exists (enqueued atomically) AND
// executes exactly once against the notify-stub sidecar (WP4).
// The demo ingress bearer gate is proven too (direct
// unauthenticated calls 401).
func TestLifecycleDemoClassA(t *testing.T) {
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

	stubBin := buildNotifyStub(t)
	stubP := startNotifyStub(t, stubBin, testNotifyPort)
	defer func() { _ = stubP.Kill() }()
	notifyURL := fmt.Sprintf("http://127.0.0.1:%d", testNotifyPort)

	bin := buildServe(t)
	uiP := startRole(t, bin, dsn, RoleUI, testUIPort)
	core := startRole(t, bin, dsn, RoleCore, testCorePort,
		"DISTANCE_DEMO_NOTIFY_URL="+notifyURL,
	)
	defer func() { _ = uiP.Kill(); _ = core.Kill() }()
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	uiBase := fmt.Sprintf("http://127.0.0.1:%d", testUIPort)

	// Bearer gate first: direct Core calls without/with-bad auth 401.
	coreBase := fmt.Sprintf("http://127.0.0.1:%d", testCorePort)
	for name, tok := range map[string]string{"missing": "", "wrong": "wrong-token-32bytes-long-enough!!"} {
		req, _ := http.NewRequest("POST", coreBase+"/v1/demo/request.create",
			strings.NewReader(`{"request_id":"x","title":"x"}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("direct demo call (%s): %d (want 401)", name, resp.StatusCode)
		}
	}

	// Browser Run click.
	jar := &cookieJar{}
	browserGet(t, jar, uiBase+"/")
	req, _ := http.NewRequest("POST", uiBase+"/demo/a", strings.NewReader(`{"title":"drill faucet"}`))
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
		t.Fatalf("demo/a: %d %+v", resp.StatusCode, out)
	}
	got, _ := out["request"].(map[string]any)
	id, _ := got["id"].(string)
	if id == "" || got["title"] != "drill faucet" || got["status"] != "new" {
		t.Fatalf("demo result: %+v", out)
	}
	// Durable truth: the row + exactly one ack Job (atomic pair).
	var title string
	if err := pool.QueryRow(ctx, `SELECT title FROM service_requests
		WHERE id = $1 AND tenant_id = 'tn_demo01'`, id).Scan(&title); err != nil || title != "drill faucet" {
		t.Fatalf("row: %q %v", title, err)
	}
	var jobs int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM river_job
		WHERE kind = 'miniapp.job' AND args->>'operation' = 'request.acknowledge'
		AND args->>'key' = $1`, "ack:"+id).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("ack jobs: %d %v", jobs, err)
	}
	// WP4 execution: the Job runs its one Effect against the stub
	// sidecar (poll the stub's receipts for this request id).
	deadline := time.Now().Add(60 * time.Second)
	for {
		if stubReceived(t, notifyURL, id) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ack never reached the stub")
		}
		time.Sleep(300 * time.Millisecond)
	}
	// Settle window: a duplicate Effect would land within seconds.
	time.Sleep(3 * time.Second)
	if n := stubReceivedCount(t, notifyURL, id); n != 1 {
		t.Fatalf("stub receipts for %s: %d (want exactly 1)", id, n)
	}
}

// stubReceived reports whether the stub recorded id (one poll).
func stubReceived(t *testing.T, notifyURL, id string) bool {
	t.Helper()
	return stubReceivedCount(t, notifyURL, id) >= 1
}

// stubReceivedCount counts the stub's receipts for id.
func stubReceivedCount(t *testing.T, notifyURL, id string) int {
	t.Helper()
	resp, err := http.Get(notifyURL + "/received")
	if err != nil {
		t.Fatalf("stub received: %v", err)
	}
	defer resp.Body.Close()
	var rec []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&rec); err != nil {
		t.Fatalf("stub decode: %v", err)
	}
	n := 0
	for _, m := range rec {
		if m["request_id"] == id {
			n++
		}
	}
	return n
}

// TestServeRefusesStaleV3Schema proves the Core boot gate: against
// a database WITHOUT the v3 runtime schema, serve --role core
// exits non-zero with direction (never serves half-migrated). The
// drill database is fresh (CREATE DATABASE on the disposable
// server) — shared drill state is untouched, no cleanup needed.
func TestServeRefusesStaleV3Schema(t *testing.T) {
	dsn := testDSNLifecycle(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	fresh := fmt.Sprintf("drill_nov3_%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `CREATE DATABASE `+fresh); err != nil {
		t.Fatalf("create db: %v", err)
	}
	freshDSN := strings.Replace(dsn, "/testdb?", "/"+fresh+"?", 1)
	if freshDSN == dsn {
		t.Fatalf("dsn shape changed: %s", dsn)
	}

	bin := buildServe(t)
	cmd := exec.Command(bin, "--role", "core", "--port", fmt.Sprint(testRefusePort))
	cmd.Env = append(os.Environ(),
		"DISTANCE_DATABASE_URL="+freshDSN,
		"DISTANCE_AGENT_BOOTSTRAP="+testBootstrap,
		"DISTANCE_UI_SERVICE_TOKEN="+testServiceToken,
	)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = nil, &stderr
	err = cmd.Run()
	if err == nil {
		t.Fatalf("core booted on unprepared v3 schema (want refuse)")
	}
	if !strings.Contains(stderr.String(), "dbctl up") {
		t.Fatalf("refusal lacks direction: %q", stderr.String())
	}
}
