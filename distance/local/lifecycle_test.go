package local

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	distancedb "github.com/PithomLabs/miniapps/distance/db"
)

// Test ports (fixed, loopback-only; bind conflicts fail loudly — the
// same fail-closed rule as production ports). No agent port exists:
// the agent role is a one-shot process, not a server (R3).
const (
	testUIPort   = 18081
	testCorePort = 18082
	// testAgentPort is the LEGACY agent-server port: nothing must
	// listen on it anymore (supervisor-must-not-serve proof).
	testAgentPort = 18083
)

// testBootstrap is the per-boot drain credential for Core role
// children (test-only value; 32+ bytes per the API minimum).
const testBootstrap = "test-bootstrap-credential-32bytes!"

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

func buildAgent(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "agent")
	cmd := exec.Command("go", "build", "-o", bin,
		"github.com/PithomLabs/miniapps/distance/agent/cmd/agent")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build agent: %v\n%s", err, out)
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

// startRole launches one server role; coreRoleEnv injects the drain
// credential the core role requires (ui needs none).
func startRole(t *testing.T, bin, dsn, role string, port int) *os.Process {
	t.Helper()
	cmd := exec.Command(bin, "--role", role, "--port", fmt.Sprint(port))
	cmd.Env = append(os.Environ(), "DISTANCE_DATABASE_URL="+dsn)
	if role == RoleCore {
		cmd.Env = append(cmd.Env, "DISTANCE_AGENT_BOOTSTRAP="+testBootstrap)
	}
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", role, err)
	}
	return cmd.Process
}

// assertCoreAPIMounted proves the Core server serves the Role 2b
// agent API: an unauthenticated drain hits AUTH (401), not 404
// (unmounted). UI must NOT mount it (404 there).
func assertCoreAPIMounted(t *testing.T, corePort, uiPort int) {
	t.Helper()
	resp, err := http.Post(
		fmt.Sprintf("http://127.0.0.1:%d/v1/drain", corePort),
		"application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("core drain: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("core drain unauthenticated = %d, want 401 (API mounted)", resp.StatusCode)
	}
	resp, err = http.Post(
		fmt.Sprintf("http://127.0.0.1:%d/v1/drain", uiPort),
		"application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("ui drain: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("ui drain unauthenticated = %d, want 404 (API must not mount on UI)", resp.StatusCode)
	}
}

// assertPortRefuses proves nothing listens on port (the legacy
// agent-server shape must be gone).
func assertPortRefuses(t *testing.T, port int) {
	t.Helper()
	_, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err == nil {
		t.Fatalf("port %d served (nothing must listen there)", port)
	}
}

// TestLifecycleKillRestart proves the local lifecycle shape: both
// server roles start healthy with the Core API mounted, a SIGKILLed
// server restarts healthy, the survivor is unaffected, and DB state
// converges (readiness re-checks it).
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
	defer func() {
		_ = ui.Kill()
		_ = core.Kill()
	}()
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	assertCoreAPIMounted(t, testCorePort, testUIPort)

	// SIGKILL core mid-life (Sprite sleep/wake analogue).
	if err := core.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if _, err := core.Wait(); err == nil {
		t.Log("killed core reaped clean")
	}
	// Survivor unaffected.
	waitHealthy(t, testUIPort, 10*time.Second)
	// Restart converges (API mount included).
	core2 := startRole(t, bin, dsn, RoleCore, testCorePort)
	defer func() { _ = core2.Kill() }()
	waitHealthy(t, testCorePort, 20*time.Second)
	assertCoreAPIMounted(t, testCorePort, testUIPort)
}

// TestLifecycleSupervisorStopsClean verifies --all starts the two
// server roles (and NO agent server) and SIGTERM stops all with no
// survivors (no orphan processes).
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
		"DISTANCE_AGENT_BOOTSTRAP="+testBootstrap,
		fmt.Sprintf("DISTANCE_UI_PORT=%d", testUIPort),
		fmt.Sprintf("DISTANCE_CORE_PORT=%d", testCorePort),
	)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		t.Fatalf("supervisor start: %v", err)
	}
	waitHealthy(t, testUIPort, 20*time.Second)
	waitHealthy(t, testCorePort, 20*time.Second)
	assertCoreAPIMounted(t, testCorePort, testUIPort)
	// The legacy agent server must NOT exist under --all.
	assertPortRefuses(t, testAgentPort)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("sigterm: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("supervisor exit: %v", err)
	}
	// No survivors: ports must refuse.
	deadline := time.Now().Add(10 * time.Second)
	for _, p := range []int{testUIPort, testCorePort} {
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
