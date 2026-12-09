package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/internal/coressim"
)

// runCase executes run() against the shared sim with a script file.
func runCase(t *testing.T, sim *corresim.Sim, script string, extraArgs ...string) (int, map[string]any, string) {
	t.Helper()
	srv := httptest.NewServer(sim.Handler())
	t.Cleanup(srv.Close)
	var scriptPath string
	if script != "" {
		scriptPath = filepath.Join(t.TempDir(), "script.json")
		if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--core-url", srv.URL, "--tenant", "tn_sim",
		"--bootstrap-env", "AGENT_BOOTSTRAP_TEST", "--heartbeat", "20ms",
		"--max-wall", "30s", "--model-timeout", "5s", "--retry-base", "1ms"}
	if scriptPath != "" {
		args = append(args, "--model-script", scriptPath)
	}
	args = append(args, extraArgs...)
	env := func(k string) string {
		if k == "AGENT_BOOTSTRAP_TEST" {
			return "bootstrap-test"
		}
		return os.Getenv(k)
	}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, env, &stdout, &stderr)
	var rep map[string]any
	_ = json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &rep)
	return code, rep, stderr.String()
}

const doneScript = `[
 {"text":"booking","stop":"tool_use","tokens_in":10,"tokens_out":5,
  "calls":[{"name":"book","input":{"slot":"room@2030-01-01T10:00:00Z","contact_ref":"ct","idempotency_key":"ik"}}]},
 {"text":"ok","stop":"complete","tokens_in":5,"tokens_out":5}
]`

func TestRunDone(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	code, rep, stderr := runCase(t, sim, doneScript)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s rep=%v", code, stderr, rep)
	}
	if rep["outcome"] != "done" || rep["finished"] != true || rep["run_id"] != "rn_sim" {
		t.Fatalf("report: %v", rep)
	}
	if !strings.Contains(stderr, "outcome=done") {
		t.Fatalf("stderr: %s", stderr)
	}
	if n := sim.EffectCount(); n != 1 {
		t.Fatalf("effects: %d", n)
	}
}

func TestRunNoWork(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	sim.DrainStatus = 404
	code, rep, _ := runCase(t, sim, doneScript)
	if code != 0 || rep["outcome"] != "no_work" {
		t.Fatalf("exit=%d rep=%v (want 0/no_work)", code, rep)
	}
}

func TestRunFenced(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	sim.SubmitQ = []int{403}
	code, rep, _ := runCase(t, sim, doneScript)
	if code != 2 || rep["outcome"] != "fenced" {
		t.Fatalf("exit=%d rep=%v (want 2/fenced)", code, rep)
	}
}

func TestRunError(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	const outage = `[{"err":"outage"},{"err":"outage"},{"err":"outage"},{"err":"outage"},{"err":"outage"}]`
	code, rep, stderr := runCase(t, sim, outage, "--max-retries", "1")
	if code != 1 || rep["outcome"] != "error" {
		t.Fatalf("exit=%d rep=%v stderr=%s (want 1/error)", code, rep, stderr)
	}
}

func TestRunConnectorDefaultRefuses(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	code, rep, _ := runCase(t, sim, "") // no --model-script: keyless stub
	if code != 1 || rep["outcome"] != "error" {
		t.Fatalf("exit=%d rep=%v (want 1/error: no live model)", code, rep)
	}
}

func TestRunConfig(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	env := func(k string) string {
		if k == "AGENT_BOOTSTRAP_TEST" {
			return "b"
		}
		return ""
	}
	run := func(args ...string) int {
		var stdout, stderr bytes.Buffer
		return run(context.Background(), args, env, &stdout, &stderr)
	}
	base := []string{"--core-url", srv.URL, "--tenant", "tn_sim", "--bootstrap-env", "AGENT_BOOTSTRAP_TEST"}
	if got := run(base...); got != 1 {
		t.Fatalf("connector default: %d (want 1)", got)
	}
	for name, args := range map[string][]string{
		"no url":         {"--tenant", "t", "--bootstrap-env", "E"},
		"no tenant":      {"--core-url", srv.URL, "--bootstrap-env", "E"},
		"no bootenv":     {"--core-url", srv.URL, "--tenant", "t"},
		"bad url":        {"--core-url", "http://example.com", "--tenant", "t", "--bootstrap-env", "E"},
		"bad script":     append(append([]string{}, base...), "--model-script", "/nonexistent/x.json"),
		"zero turns":     append(append([]string{}, base...), "--max-turns", "0"),
		"bad transcript": append(append([]string{}, base...), "--transcript", "no-equals"),
	} {
		if got := run(args...); got != 1 {
			t.Fatalf("%s: %d (want 1)", name, got)
		}
	}
	// Empty bootstrap env value refuses.
	if got := run("--core-url", srv.URL, "--tenant", "t", "--bootstrap-env", "AGENT_EMPTY_TEST"); got != 1 {
		t.Fatalf("empty env: %d (want 1)", got)
	}
	// Malformed script JSON refuses.
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{oops"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := run(append(append([]string{}, base...), "--model-script", bad)...); got != 1 {
		t.Fatalf("bad json: %d (want 1)", got)
	}
}

func TestRunCanceled(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	script := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(script, []byte(doneScript), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // dead before drain: honest error (never checked for work)
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"--core-url", srv.URL, "--tenant", "tn_sim",
		"--bootstrap-env", "E", "--model-script", script},
		func(string) string { return "b" }, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit=%d (want 1)", code)
	}
}

// TestFlagSurface pins the no-credential-flag rule: no flag name may
// carry DSN/database/pool/secret/token/key material (the bootstrap
// arrives via a NAMED env var, never a value flag).
func TestFlagSurface(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`fs\.(?:String|Int(?:64)?|Duration|Var)\("([^"]+)"`)
	names := re.FindAllStringSubmatch(string(raw), -1)
	if len(names) == 0 {
		t.Fatal("no flags found (regex drift?)")
	}
	for _, m := range names {
		lower := strings.ToLower(m[1])
		for _, banned := range []string{"dsn", "database", "pool", "password", "secret", "token", "key", "credential", "ds-name"} {
			// --max-tokens counts MODEL tokens (usage bound),
			// not a credential: the one scoped exception.
			if banned == "token" && lower == "max-tokens" {
				continue
			}
			if strings.Contains(lower, banned) {
				t.Fatalf("flag %q carries %q", m[1], banned)
			}
		}
	}
}

// codeLines returns main.go stripped of line comments (prose may
// NAME prohibitions; code may not reference them).
func codeLines(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// TestNoDatabaseSurface pins the entrypoint DB-free in source (the
// go-list deps test below is the structural backstop).
func TestNoDatabaseSurface(t *testing.T) {
	code := codeLines(t)
	for _, banned := range []string{"DSN", "DATABASE_URL", "pgx", "riverqueue", "/store", "sql.Open", "database/sql", "pgxpool", "pool."} {
		if strings.Contains(code, banned) {
			t.Fatalf("main.go code contains %q (entrypoint must be DB-free)", banned)
		}
	}
}

// TestNoFileWrites pins the entrypoint write-free (script reads are
// configuration input, not state; reports go to stdout only).
func TestNoFileWrites(t *testing.T) {
	code := codeLines(t)
	for _, banned := range []string{"os.Create", "os.WriteFile", "os.Mkdir", "os.CreateTemp",
		"os.OpenFile", "O_CREATE", "O_RDWR", "O_APPEND", "os.Chmod", "os.Remove", "os.Rename", "os.Symlink"} {
		if strings.Contains(code, banned) {
			t.Fatalf("main.go code contains %q (entrypoint must not write)", banned)
		}
	}
}

// TestDepsHaveNoDatabase proves DB-freedom structurally: the
// entrypoint's full transitive dependency closure must not contain
// database drivers, pools, or the Core store.
func TestDepsHaveNoDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-deps", ".")
	cmd.Dir = "."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	deps := string(out)
	if !strings.Contains(deps, "distance/agent/turn") {
		t.Fatalf("sanity: turn package missing from deps")
	}
	for _, banned := range []string{"pgx", "riverqueue", "distance/db/store", "database/sql"} {
		for _, line := range strings.Split(deps, "\n") {
			if strings.Contains(line, banned) {
				t.Fatalf("dep %q in closure (entrypoint must be DB-free)", line)
			}
		}
	}
}
