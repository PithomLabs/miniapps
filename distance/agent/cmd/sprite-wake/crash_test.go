package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Crash mid-run: SIGKILL the listener while a child runs. The
// platform reaps via the bounded task TTL — proven here by (a)
// NO delete call ever arriving (nothing survives to send one)
// and (b) the created hold carrying the bounded configured
// expiry (the reaping mechanism itself is platform-owned,
// documented behavior).
func TestCrashExpiresHold(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess crash test (needs build)")
	}
	ft, sock := newFakeTasks(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "sprite-wake")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = "."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	rec := filepath.Join(dir, "rec")
	agent := fakeAgent(t, "slow:30", rec, "synthetic-bootstrap-crash-value-0000", "synthetic-wake-bearer-crash-value-000")
	model := filepath.Join(dir, "model.json")
	if err := os.WriteFile(model, []byte(`{"scripted":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	digest := sha256File(t, model)
	cfgPath := filepath.Join(dir, "wake.json")
	const crashBearer = "synthetic-wake-bearer-crash-value-000"
	js, _ := json.Marshal(map[string]string{
		"wake_bearer":     crashBearer,
		"agent_bootstrap": "synthetic-bootstrap-crash-value-0000",
	})
	if err := os.WriteFile(cfgPath, js, 0o600); err != nil {
		t.Fatal(err)
	}
	ln := freePort(t)
	proc := exec.Command(bin,
		"--bind", "127.0.0.1", "--port", ln,
		"--config", cfgPath,
		"--core-url", "https://edge.invalid/_agent",
		"--tenant", "tenant-test",
		"--agent-bin", agent,
		"--model-script", model, "--model-script-sha256", digest,
		"--tasks-socket", sock,
		"--task-expire", "5m", "--heartbeat", "50ms",
		"--max-run", "10m",
	)
	proc.Stdout, proc.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
	if err := proc.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = proc.Process.Kill() }()
	base := "http://127.0.0.1:" + ln
	waitURL(t, base+"/healthz", 10*time.Second)
	// Wake it (slow agent holds the run open).
	req, _ := http.NewRequest("POST", base+"/wake", strings.NewReader(`{"run_id":"crash-1"}`))
	req.Header.Set("Authorization", "Bearer "+crashBearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("wake: %d", resp.StatusCode)
	}
	// Wait for the hold + first heartbeat (proves the run is live).
	deadline := time.Now().Add(10 * time.Second)
	for ft.count("PUT") == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("run never went live: %+v", ft.snapshot())
		}
		time.Sleep(50 * time.Millisecond)
	}
	// SIGKILL mid-run (uncatchable — no cleanup path executes).
	if err := proc.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	_ = proc.Wait()
	time.Sleep(500 * time.Millisecond) // any post-crash traffic would land here
	calls := ft.snapshot()
	for _, c := range calls {
		if c.Method == "DELETE" {
			t.Fatalf("DELETE arrived after SIGKILL (impossible — test bug): %+v", calls)
		}
		if (c.Method == "POST" || c.Method == "PUT") && c.Expire != 300 {
			t.Fatalf("unbounded expiry: %+v", c)
		}
	}
	if ft.count("POST") != 1 {
		t.Fatalf("holds created: %d (want 1)", ft.count("POST"))
	}
	// The orphaned child is the supervisor's problem, not the
	// platform's: the hold expires on its 5m TTL (documented
	// platform behavior — reaped without our process).
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256Sum(raw)
	return sum
}
