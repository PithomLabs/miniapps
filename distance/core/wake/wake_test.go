package wake

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scriptBin writes an executable shell double that records its argv
// + a marker env var to outPath, prints one line, and exits code.
func scriptBin(t *testing.T, outPath string, code int) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agent")
	script := "#!/bin/sh\n" +
		"echo \"args=$* boot=${DISTANCE_AGENT_BOOTSTRAP:-unset}\" > " + outPath + "\n" +
		"echo agent-output-line\n" +
		"exit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestSidecarWake proves argv mapping (core URL, tenant, bootstrap
// name, model script), env inheritance, output logging, and the
// exit mapping (0/2 nil, 1 error).
func TestSidecarWake(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DISTANCE_AGENT_BOOTSTRAP", "test-bootstrap-value")

	out := filepath.Join(t.TempDir(), "argv.txt")
	modelScript := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(modelScript, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	w, err := New(Config{
		Bin: scriptBin(t, out, 0), CoreURL: "http://127.0.0.1:8082",
		BootstrapEnv: "DISTANCE_AGENT_BOOTSTRAP", ModelScript: modelScript,
		Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Wake(ctx, "tn_demo", "rn_1"); err != nil {
		t.Fatalf("wake: %v", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{
		"--core-url http://127.0.0.1:8082",
		"--tenant tn_demo",
		"--bootstrap-env DISTANCE_AGENT_BOOTSTRAP",
		"--model-script " + modelScript,
		"boot=test-bootstrap-value",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("argv/env missing %q in %q", want, got)
		}
	}
	if !strings.Contains(log.String(), "agent-output-line") {
		t.Fatalf("agent output not logged: %q", log.String())
	}
	// Exit mapping.
	w2, _ := New(Config{Bin: scriptBin(t, out, 2),
		CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E"})
	if err := w2.Wake(ctx, "t", "r"); err != nil {
		t.Fatalf("exit 2 (fenced) must be nil: %v", err)
	}
	w1, _ := New(Config{Bin: scriptBin(t, out, 1),
		CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E"})
	if err := w1.Wake(ctx, "t", "rn_x"); err == nil {
		t.Fatalf("exit 1 must error")
	} else if !strings.Contains(err.Error(), "rn_x") {
		t.Fatalf("error missing run id: %v", err)
	}
}

// TestSidecarCancel proves ctx death kills the child fast. The double
// execs (no intermediate shell holding pipes open) — the faithful
// shape, since the real agent binary is a direct child too.
func TestSidecarCancel(t *testing.T) {
	sleep := filepath.Join(t.TempDir(), "sleeper")
	if err := os.WriteFile(sleep, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Bin: sleep, CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = w.Wake(ctx, "t", "r")
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("cancel: err=%v after %v", err, time.Since(start))
	}
}

// TestSidecarConfig proves constructor validation fails fast
// (missing bin, non-loopback URL, missing script).
func TestSidecarConfig(t *testing.T) {
	bin := scriptBin(t, filepath.Join(t.TempDir(), "o.txt"), 0)
	for name, cfg := range map[string]Config{
		"no-bin":      {CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E"},
		"missing-bin": {Bin: "/nonexistent/agent", CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E"},
		"scheme":      {Bin: bin, CoreURL: "https://127.0.0.1:1", BootstrapEnv: "E"},
		"nonloopback": {Bin: bin, CoreURL: "http://10.0.0.1:1", BootstrapEnv: "E"},
		"no-bootenv":  {Bin: bin, CoreURL: "http://127.0.0.1:1"},
		"missing-js":  {Bin: bin, CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E", ModelScript: "/none/model.json"},
	} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("%s: accepted (want refuse)", name)
		}
	}
	if _, err := New(Config{Bin: bin, CoreURL: "http://127.0.0.1:1", BootstrapEnv: "E"}); err != nil {
		t.Fatalf("minimal valid: %v", err)
	}
}

// TestManualWake proves the no-binary waker is a silent pass
// (runs wait for explicit agent invocation; serve logs the mode).
func TestManualWake(t *testing.T) {
	if err := (Manual{}).Wake(context.Background(), "t", "r"); err != nil {
		t.Fatalf("manual wake: %v", err)
	}
}
