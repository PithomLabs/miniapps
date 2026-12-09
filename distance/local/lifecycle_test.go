package local

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	distancedb "github.com/PithomLabs/miniapps/distance/db"
)

// Test ports (fixed, loopback-only; bind conflicts fail loudly — the
// same fail-closed rule as production ports).
const (
	testUIPort    = 18081
	testCorePort  = 18082
	testAgentPort = 18083
)

func testDSNLifecycle(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (lifecycle drill runs under test-db.sh)")
	}
	return dsn
}

func buildServe(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "serve")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/serve")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build serve: %v\n%s", err, out)
	}
	return bin
}

func waitHealthy(t *testing.T, port int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	url := fmt.Sprintf("http://127.0.0.1:%d/readyz", port)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("port %d never ready", port)
}

func startRole(t *testing.T, bin, dsn, role string, port int) *os.Process {
	t.Helper()
	cmd := exec.Command(bin, "--role", role, "--port", fmt.Sprint(port))
	cmd.Env = append(os.Environ(), "DISTANCE_DATABASE_URL="+dsn)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", role, err)
	}
	return cmd.Process
}

// TestLifecycleKillRestart proves the local lifecycle shape: three roles
// start healthy, a SIGKILLed role restarts healthy, survivors are
// unaffected, and DB state converges (readiness re-checks it).
func TestLifecycleKillRestart(t *testing.T) {
	dsn := testDSNLifecycle(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := distancedb.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	bin := buildServe(t)
	ui := startRole(t, bin, dsn, RoleUI, testUIPort)
	core := startRole(t, bin, dsn, RoleCore, testCorePort)
	agent := startRole(t, bin, dsn, RoleAgent, testAgentPort)
	defer func() {
		_ = ui.Kill()
		_ = core.Kill()
	}()
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	waitHealthy(t, testAgentPort, 20*time.Second)

	// SIGKILL the agent mid-life (Sprite sleep/wake analogue).
	if err := agent.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if _, err := agent.Wait(); err == nil {
		t.Log("killed agent reaped clean")
	}
	// Survivors unaffected.
	waitHealthy(t, testUIPort, 10*time.Second)
	waitHealthy(t, testCorePort, 10*time.Second)
	// Restart converges.
	agent2 := startRole(t, bin, dsn, RoleAgent, testAgentPort)
	defer func() { _ = agent2.Kill() }()
	waitHealthy(t, testAgentPort, 20*time.Second)
}

// TestLifecycleSupervisorStopsClean verifies --all starts three roles
// and SIGTERM stops all with no survivors (no orphan processes).
func TestLifecycleSupervisorStopsClean(t *testing.T) {
	dsn := testDSNLifecycle(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := distancedb.Migrate(ctx, dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	bin := buildServe(t)
	cmd := exec.Command(bin, "--all")
	cmd.Env = append(os.Environ(),
		"DISTANCE_DATABASE_URL="+dsn,
		fmt.Sprintf("DISTANCE_UI_PORT=%d", testUIPort),
		fmt.Sprintf("DISTANCE_CORE_PORT=%d", testCorePort),
		fmt.Sprintf("DISTANCE_AGENT_PORT=%d", testAgentPort),
	)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		t.Fatalf("supervisor start: %v", err)
	}
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	waitHealthy(t, testAgentPort, 20*time.Second)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("sigterm: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("supervisor exit: %v", err)
	}
	// No survivors: ports must refuse.
	deadline := time.Now().Add(10 * time.Second)
	for _, p := range []int{testUIPort, testCorePort, testAgentPort} {
		for {
			_, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", p))
			if err != nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("port %d still served after supervisor stop", p)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}
