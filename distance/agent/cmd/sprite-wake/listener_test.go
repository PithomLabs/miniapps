package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// wake posts one wake (bearer empty = no header).
func wake(t *testing.T, h http.Handler, bearer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/wake", strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func testListener(t *testing.T, cfg Config, ft *fakeTasks) *Listener {
	t.Helper()
	return NewListener(cfg, NewTasksClient(cfg.TasksSocket), discardLogger())
}

// Auth: only the exact bearer wakes; failures spawn nothing
// and create no task.
func TestWakeAuth(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "ok", rec, "synthetic-bootstrap-test-value-00000", "synthetic-wake-bearer-test-value-0000"))
	l := testListener(t, cfg, ft)
	h := l.Routes()
	b := cfg.WakeBearer
	for _, tc := range []struct {
		name   string
		header string
		want   int
	}{
		{"missing", "", 401},
		{"wrong", "Bearer " + "wrongone", 401},
		{"short", "Bearer short", 401},
		{"wrong-scheme", "Token " + b, 401},
		{"bare", b, 401},
		{"empty-token", "Bearer ", 401},
		{"ok", "Bearer " + b, 202},
	} {
		req := httptest.NewRequest("POST", "/wake", strings.NewReader(`{"run_id":"r1"}`))
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: %d (want %d)", tc.name, rec.Code, tc.want)
		}
	}
	if n := ft.count("POST"); n != 1 {
		t.Fatalf("tasks created: %d (want exactly 1)", n)
	}
}

// Routes: exactly two paths, method-strict.
func TestListenerRoutes(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "ok", rec, "x", "y"))
	l := testListener(t, cfg, ft)
	h := l.Routes()
	req := httptest.NewRequest("GET", "/healthz", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	if recorder.Code != 200 || recorder.Body.String() != "ok" {
		t.Fatalf("healthz: %d %q", recorder.Code, recorder.Body.String())
	}
	for _, m := range [][2]string{
		{"GET", "/wake"},
		{"PUT", "/wake"},
		{"DELETE", "/wake"},
		{"POST", "/healthz"},
		{"GET", "/"},
		{"GET", "/admin"},
		{"POST", "/exec"},
		{"GET", "/wake/extra"},
	} {
		req := httptest.NewRequest(m[0], m[1], nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == 200 || rec.Code == 202 {
			t.Errorf("%s %s: %d (want refusal)", m[0], m[1], rec.Code)
		}
	}
	// Malformed wake body refuses (with valid bearer).
	if got := wake(t, h, cfg.WakeBearer, `{"run_id":`).Code; got != 400 {
		t.Fatalf("malformed body: %d (want 400)", got)
	}
	if n := ft.count("POST"); n != 0 {
		t.Fatalf("tasks created without a valid wake: %d", n)
	}
}

// Spawn shape: fixed argv from CONFIG (the body's tenant is
// ignored), bootstrap under its name, wake bearer absent.
func TestWakeSpawnShape(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	boot, bear := "synthetic-bootstrap-test-value-00000", "synthetic-wake-bearer-test-value-0000"
	cfg := testConfig(t, sock, fakeAgent(t, "ok", rec, boot, bear))
	l := testListener(t, cfg, ft)
	got := wake(t, l.Routes(), bear, `{"tenant":"EVIL-TENANT","run_id":"run-9"}`)
	if got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, _ := os.ReadFile(rec)
		if strings.Contains(string(raw), "argv:") {
			body := string(raw)
			for _, want := range []string{
				"--core-url https://edge.invalid/_agent",
				"--tenant tenant-test",
				"--bootstrap-env DISTANCE_AGENT_BOOTSTRAP",
				"--model-script /nonexistent-model.json",
				"--claimed-by test",
				"bootstrap:ok",
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("child record misses %q:\n%s", want, body)
				}
			}
			for _, no := range []string{"EVIL-TENANT", "LEAK:wake-bearer", "bootstrap:BAD"} {
				if strings.Contains(body, no) {
					t.Fatalf("child record contains %q:\n%s", no, body)
				}
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("agent never spawned")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The hold exists before the child starts (spawn without a
// hold could sleep mid-run).
func TestHoldBeforeSpawn(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "ok", rec, "x", "y"))
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, _ := os.ReadFile(rec)
		if strings.Contains(string(raw), "argv:") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("agent never spawned")
		}
		time.Sleep(20 * time.Millisecond)
	}
	calls := ft.snapshot()
	if len(calls) == 0 || calls[0].Method != "POST" {
		t.Fatalf("first tasks call is not create: %+v", calls)
	}
	// Create strictly precedes spawn: the create call's
	// timestamp predates the agent record file's mtime.
	st, _ := os.Stat(rec)
	if !calls[0].At.Before(st.ModTime()) && !calls[0].At.Equal(st.ModTime()) {
		t.Fatalf("create at %v, spawn record at %v (hold must come first)", calls[0].At, st.ModTime())
	}
}

// Heartbeat ticks while the child runs; DELETE lands on exit;
// every expiry sent is the bounded configured TTL.
func TestHeartbeatAndRelease(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "slow:1", rec, "x", "y"))
	cfg.Heartbeat = 50 * time.Millisecond
	cfg.TaskExpire = 5 * time.Second
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if ft.count("DELETE") == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no DELETE; calls: %+v", ft.snapshot())
		}
		time.Sleep(50 * time.Millisecond)
	}
	calls := ft.snapshot()
	puts := 0
	var names []string
	for _, c := range calls {
		names = append(names, c.Name)
		if c.Method == "PUT" {
			puts++
		}
		if (c.Method == "POST" || c.Method == "PUT") && c.Expire != 5 {
			t.Fatalf("unbounded expiry sent: %+v", c)
		}
	}
	if puts < 2 {
		t.Fatalf("heartbeats: %d (want >= 2 during a 1s run)", puts)
	}
	// All calls name the same hold.
	for _, n := range names[1:] {
		if n != names[0] {
			t.Fatalf("hold names diverge: %q", names)
		}
	}
}

// Concurrency cap: the N+1th concurrent wake gets 429 and
// creates no task; the slot frees on completion.
func TestWakeConcurrencyCap(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "slow:2", rec, "x", "y"))
	cfg.MaxInflight = 1
	l := testListener(t, cfg, ft)
	h := l.Routes()
	if got := wake(t, h, cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("first wake: %d", got.Code)
	}
	if got := wake(t, h, cfg.WakeBearer, `{"run_id":"r2"}`); got.Code != 429 {
		t.Fatalf("second wake: %d (want 429)", got.Code)
	}
	if n := ft.count("POST"); n != 1 {
		t.Fatalf("tasks created: %d (want 1)", n)
	}
	// Slot frees when the run ends.
	deadline := time.Now().Add(10 * time.Second)
	for ft.count("DELETE") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("run never released")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := wake(t, h, cfg.WakeBearer, `{"run_id":"r3"}`); got.Code != 202 {
		t.Fatalf("wake after free: %d", got.Code)
	}
}

// Task-create failure: 503, no spawn, no leak.
func TestWakeTaskCreateFails(t *testing.T) {
	ft, sock := newFakeTasks(t)
	ft.create = func(name string, expire int) int { return http.StatusInternalServerError }
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "ok", rec, "x", "y"))
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 503 {
		t.Fatalf("wake: %d (want 503)", got.Code)
	}
	time.Sleep(200 * time.Millisecond)
	if raw, _ := os.ReadFile(rec); len(raw) != 0 {
		t.Fatalf("spawned despite failed hold: %q", raw)
	}
}

// Spawn failure after hold: 500 and the hold is deleted.
func TestWakeSpawnFailsReleasesHold(t *testing.T) {
	ft, sock := newFakeTasks(t)
	cfg := testConfig(t, sock, "/nonexistent/agent-binary")
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 500 {
		t.Fatalf("wake: %d (want 500)", got.Code)
	}
	if n := ft.count("DELETE"); n != 1 {
		t.Fatalf("DELETEs: %d (want 1 — no leaked hold)", n)
	}
}

// Run cap: a runaway child is killed and its hold released.
func TestMaxRunKillsChild(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "slow:30", rec, "x", "y"))
	cfg.MaxRun = 200 * time.Millisecond
	cfg.Heartbeat = 50 * time.Millisecond
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for ft.count("DELETE") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("runaway hold never released")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Group kill: grandchildren die with the agent (an orphaned
// pipe-holder wedges cmd.Wait — the regression this pins).
func TestGroupKillReapsGrandchildren(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "grandchild", rec, "x", "y"))
	cfg.MaxRun = 300 * time.Millisecond
	cfg.Heartbeat = 50 * time.Millisecond
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for ft.count("DELETE") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("hold never released (Wait wedged on grandchild pipes?)")
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, _ := os.ReadFile(rec)
	pid := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "grandchild:"); ok {
			fmt.Sscanf(v, "%d", &pid)
		}
	}
	if pid == 0 {
		t.Fatalf("no grandchild recorded:\n%s", raw)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("grandchild %d survived the group kill", pid)
	}
}

// Shutdown terminates in-flight children and releases holds.
func TestShutdownReleasesHolds(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "slow:30", rec, "x", "y"))
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	time.Sleep(200 * time.Millisecond) // let the child start
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { l.Shutdown(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(9 * time.Second):
		t.Fatal("shutdown hung")
	}
	if n := ft.count("DELETE"); n != 1 {
		t.Fatalf("DELETEs: %d (want 1)", n)
	}
}

// Fenced agent exit (2) is a normal completion (Core owns the
// verdict via callbacks): hold still released.
func TestFencedExitReleasesHold(t *testing.T) {
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	cfg := testConfig(t, sock, fakeAgent(t, "fenced", rec, "x", "y"))
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"r1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for ft.count("DELETE") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("fenced run never released")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Child environment isolation (Finding 1): with a polluted
// parent (service bearer, unrelated secret, deployment
// credential, proxy vars, unknown junk, and a CONFLICTING
// bootstrap value), a wake through the REAL production spawn
// path yields a child whose environment is exactly the
// allowlist: one bootstrap entry with the configured value.
// Names are audited (never values); the bootstrap value itself
// is compared inside the child to a yes/no verdict.
func TestChildEnvAllowlisted(t *testing.T) {
	t.Setenv("SERVICE_WAKE_BEARER", "sentinel-service-bearer")
	t.Setenv("UNRELATED_API_SECRET", "sentinel-unrelated")
	t.Setenv("DEPLOYMENT_DB_CREDENTIAL", "sentinel-deploy")
	t.Setenv("HTTP_PROXY", "http://sentinel-proxy.invalid:8080")
	t.Setenv("HTTPS_PROXY", "http://sentinel-proxy.invalid:8080")
	t.Setenv("Z_UNKNOWN_JUNK", "sentinel-junk")
	t.Setenv("DISTANCE_AGENT_BOOTSTRAP", "sentinel-PARENT-VALUE (must not win)")
	t.Setenv("PATH", "/sentinel/bin:"+os.Getenv("PATH"))
	ft, sock := newFakeTasks(t)
	rec := filepath.Join(t.TempDir(), "rec")
	want := "synthetic-child-bootstrap-audit-value-00"
	cfg := testConfig(t, sock, fakeAgent(t, "envaudit", rec, want, "unused"))
	cfg.Bootstrap = want
	l := testListener(t, cfg, ft)
	if got := wake(t, l.Routes(), cfg.WakeBearer, `{"run_id":"env-audit-1"}`); got.Code != 202 {
		t.Fatalf("wake: %d", got.Code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, _ := os.ReadFile(rec)
		if strings.Contains(string(raw), "bootstrap-match:") {
			names := map[string]int{}
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "bootstrap-match:") {
					if !strings.HasSuffix(line, "yes") {
						t.Fatalf("bootstrap value wrong: %q", line)
					}
					continue
				}
				f := strings.Fields(line)
				if len(f) != 2 {
					continue
				}
				var n int
				fmt.Sscanf(f[0], "%d", &n)
				names[f[1]] = n
			}
			// Bootstrap present exactly once (parent's
			// conflicting value cannot leak or duplicate).
			if names["DISTANCE_AGENT_BOOTSTRAP"] != 1 {
				t.Fatalf("bootstrap entries: %d (want exactly 1)", names["DISTANCE_AGENT_BOOTSTRAP"])
			}
			// Every planted parent secret absent.
			for _, no := range []string{"SERVICE_WAKE_Bearer", "UNRELATED_API_SECRET",
				"DEPLOYMENT_DB_CREDENTIAL", "HTTP_PROXY", "HTTPS_PROXY",
				"Z_UNKNOWN_JUNK", "PATH"} {
				if _, ok := names[no]; ok {
					t.Fatalf("parent %s leaked into child env", no)
				}
			}
			// Nothing else inherited: the only other name a
			// POSIX shell reports is its self-synthesized PWD
			// (proven: `env -i sh -c env` still prints PWD).
			for name := range names {
				if name != "DISTANCE_AGENT_BOOTSTRAP" && name != "PWD" {
					t.Fatalf("unexpected inherited name: %q (%v)", name, names)
				}
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("audit child never ran")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// buildChildEnv is pure and minimal by construction.
func TestBuildChildEnvMinimal(t *testing.T) {
	cfg := Config{BootstrapEnv: "BOOT_TEST_X", Bootstrap: "v-test-1"}
	env := buildChildEnv(cfg)
	if len(env) != 1 || env[0] != "BOOT_TEST_X=v-test-1" {
		t.Fatalf("child env: %q", env)
	}
}

// Task names are unique, URL-safe, and bounded.
func TestTaskName(t *testing.T) {
	a, b := taskName("run-1"), taskName("run-1")
	if a == b {
		t.Fatal("task names collide")
	}
	for _, n := range []string{a, b, taskName(""), taskName("../../EVIL u!")} {
		if len(n) > 64 {
			t.Fatalf("name too long: %q", n)
		}
		for _, c := range n {
			if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' {
				t.Fatalf("unsafe char in %q", n)
			}
		}
		if strings.HasPrefix(n, "-") || strings.HasSuffix(n, "-") {
			t.Fatalf("dangling dash: %q", n)
		}
	}
}
