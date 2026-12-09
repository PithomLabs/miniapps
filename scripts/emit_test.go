package scripts

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type probeCheck struct {
	Name string `json:"name"`
	Pass bool   `json:"pass"`
}

type probeEvidence struct {
	Ts     string       `json:"ts"`
	Head   string       `json:"head"`
	EstDir string       `json:"estdir"`
	Pass   int          `json:"pass"`
	Fail   int          `json:"fail"`
	Checks []probeCheck `json:"checks"`
}

// runProbeEmit drives the REAL probe_emit.sh lib (the exact code
// indep-probe.sh sources) with the given values. Values travel
// via environment (no shell interpolation of adversarial bytes).
// Returns the emitted artifact bytes.
func runProbeEmit(t *testing.T, ts, head, estdir string, checks []probeCheck) []byte {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "probe.json")
	lib, err := filepath.Abs(filepath.Join("mompop", "probe_emit.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("set -u\n. " + lib + "\n")
	for i := range checks {
		fmt.Fprintf(&b, "probe_check \"$PROBE_N_%d\" \"$PROBE_R_%d\"\n", i, i)
	}
	// Counts are DERIVED by the emitter from the records;
	// the driver never supplies them (no fabricated PASS).
	fmt.Fprintf(&b, "probe_emit \"$PROBE_OUT\" \"$PROBE_TS\" \"$PROBE_HEAD\" \"$PROBE_ESTDIR\"\n")
	cmd := exec.Command("bash", "-c", b.String())
	cmd.Env = append(os.Environ(),
		"PROBE_OUT="+out, "PROBE_TS="+ts,
		"PROBE_HEAD="+head, "PROBE_ESTDIR="+estdir)
	for i, c := range checks {
		r := "1"
		if c.Pass {
			r = "0"
		}
		cmd.Env = append(cmd.Env,
			fmt.Sprintf("PROBE_N_%d=%s", i, c.Name),
			fmt.Sprintf("PROBE_R_%d=%s", i, r))
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("emit: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func parseProbe(t *testing.T, raw []byte) probeEvidence {
	t.Helper()
	var ev probeEvidence
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ev); err != nil {
		t.Fatalf("evidence does not parse as JSON: %v\n%s", err, raw)
	}
	return ev
}

func TestProbeEmit_ParsesWithSchema(t *testing.T) {
	raw := runProbeEmit(t, "20261204T114531Z", "abc123def", "/tmp/mompop-export",
		[]probeCheck{{"go-deps-no-studio", true}, {"serve-clean-env-tls", true}})
	ev := parseProbe(t, raw)
	if ev.Ts != "20261204T114531Z" || ev.Head != "abc123def" || ev.EstDir != "/tmp/mompop-export" {
		t.Fatalf("scalar fields mangled: %+v", ev)
	}
	if ev.Pass != 2 || ev.Fail != 0 || len(ev.Checks) != 2 {
		t.Fatalf("counts/checks wrong: %+v", ev)
	}
}

func TestProbeEmit_AdversarialValues(t *testing.T) {
	estdir := "/tmp/with spaces/qu\"ote\\back\nnewline\t tab ☃ snowman"
	raw := runProbeEmit(t, "", "head\nwith\"q", estdir,
		[]probeCheck{
			{"plain", true},
			{"with space", true},
			{"quo\"te\\back", false},
			{"uni☃code", true},
		})
	ev := parseProbe(t, raw)
	if ev.Ts != "" || ev.Head != "head\nwith\"q" || ev.EstDir != estdir {
		t.Fatalf("adversarial scalars mangled: %+v", ev)
	}
	if ev.Pass != 3 || ev.Fail != 1 || len(ev.Checks) != 4 {
		t.Fatalf("counts wrong: %+v", ev)
	}
	for i, c := range []probeCheck{
		{"plain", true}, {"with space", true},
		{"quo\"te\\back", false}, {"uni☃code", true},
	} {
		if ev.Checks[i] != c {
			t.Fatalf("check %d = %+v, want %+v", i, ev.Checks[i], c)
		}
	}
}

func TestProbeEmit_NoManualJSON(t *testing.T) {
	// Static guard: no shell escaping may remain in the JSON
	// generation path (SB2 must not regress by edits).
	raw, err := os.ReadFile(filepath.Join("mompop", "probe_emit.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"%q", "{\\\"name\\\"", "checks=["} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("manual JSON construction %q present in probe_emit.sh", bad)
		}
	}
}

func TestProbeEmit_SourcedAbsolute(t *testing.T) {
	// The probe cds into ESTDIR before sourcing; a relative
	// source path silently yields "command not found" + a
	// bogus success (SB2 follow-up finding).
	raw, err := os.ReadFile(filepath.Join("mompop", "indep-probe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `. "$REPOROOT/scripts/mompop/probe_emit.sh"`) {
		t.Fatal("indep-probe.sh must source probe_emit.sh via absolute $REPOROOT")
	}
	if strings.Contains(string(raw), `$(dirname "$0")/probe_emit.sh`) {
		t.Fatal("relative probe_emit.sh source path regressed")
	}
}

func TestProbeWaitServe_Ready(t *testing.T) {
	lib, _ := filepath.Abs(filepath.Join("mompop", "probe_emit.sh"))
	// Plain-HTTP server stands in for the TLS app endpoint:
	// the helper only polls URL liveness + PID aliveness.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	srv := exec.Command("python3", "-m", "http.server", fmt.Sprint(port), "--bind", "127.0.0.1")
	srv.Dir = t.TempDir()
	srv.Stdout, srv.Stderr = nil, nil
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Process.Kill() }()
	cmd := exec.Command("bash", "-c", ". "+lib+"\nprobe_wait_serve http://127.0.0.1:"+fmt.Sprint(port)+"/ $SRVPID 10")
	cmd.Env = append(os.Environ(), fmt.Sprintf("SRVPID=%d", srv.Process.Pid))
	combined, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wait on live server: %v\n%s", err, combined)
	}
	if !strings.HasPrefix(string(combined), "ready-after ") {
		t.Fatalf("want ready-after, got %q", combined)
	}
}

func TestProbeWaitServe_DiedFast(t *testing.T) {
	lib, _ := filepath.Abs(filepath.Join("mompop", "probe_emit.sh"))
	// Process that exits 3 after 200ms; helper must abort long
	// before the 30s timeout and report death, not timeout.
	cmd := exec.Command("bash", "-c", ". "+lib+"\n(sleep 0.2; exit 3) & probe_wait_serve http://127.0.0.1:9/ $! 30")
	start := time.Now()
	combined, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("wait on dead process succeeded: %s", combined)
	}
	if code := err.(*exec.ExitError).ExitCode(); code != 1 {
		t.Fatalf("exit = %d, want 1\n%s", code, combined)
	}
	if !strings.HasPrefix(string(combined), "died-after ") {
		t.Fatalf("want died-after, got %q", combined)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("death abort took %v, want fast", elapsed)
	}
}

func TestProbeWaitServe_Timeout(t *testing.T) {
	lib, _ := filepath.Abs(filepath.Join("mompop", "probe_emit.sh"))
	// Live process, unroutable URL, 3s timeout.
	cmd := exec.Command("bash", "-c", ". "+lib+"\nsleep 30 & probe_wait_serve http://127.0.0.1:9/ $! 3; code=$?; kill $! 2>/dev/null; exit $code")
	combined, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("wait on silent port succeeded: %s", combined)
	}
	if code := err.(*exec.ExitError).ExitCode(); code != 2 {
		t.Fatalf("exit = %d, want 2\n%s", code, combined)
	}
	if !strings.Contains(string(combined), "timeout 3s") {
		t.Fatalf("want timeout line, got %q", combined)
	}
}

func TestProbeEmit_PartialRunStaysTruthful(t *testing.T) {
	// One executed check only: counts must describe exactly it.
	raw := runProbeEmit(t, "20261204T114531Z", "h", "/e",
		[]probeCheck{{"go-deps-no-studio", false}})
	ev := parseProbe(t, raw)
	if ev.Pass != 0 || ev.Fail != 1 || len(ev.Checks) != 1 {
		t.Fatalf("partial run misrepresented: %+v", ev)
	}
}
