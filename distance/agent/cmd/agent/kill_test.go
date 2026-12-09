package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/internal/coressim"
)

func newTestServer(t *testing.T, sim *corresim.Sim) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(sim.Handler())
	t.Cleanup(srv.Close)
	return srv
}

// TestAgentHelperProcess re-executes run() in a CHILD process for
// the kill drills (standard helper-process pattern): the parent
// spawns the test binary with GO_WANT_AGENT_HELPER=1 plus argv/env,
// kills it mid-flight, and asserts the replacement converges.
func TestAgentHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_AGENT_HELPER") != "1" {
		return
	}
	var argv []string
	if err := json.Unmarshal([]byte(os.Getenv("AGENT_ARGV")), &argv); err != nil {
		os.Exit(3)
	}
	os.Exit(run(context.Background(), argv, os.Getenv, os.Stdout, os.Stderr))
}

type childRun struct {
	cmd    *exec.Cmd
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	done   chan error
}

// spawnAgent starts one agent child (separate OS process) against
// the sim URL with the script file, cwd-locked to workdir.
func spawnAgent(t *testing.T, coreURL, scriptPath, workdir string) *childRun {
	t.Helper()
	argv := []string{"--core-url", coreURL, "--tenant", "tn_sim",
		"--bootstrap-env", "AGENT_BOOTSTRAP_TEST", "--model-script", scriptPath,
		"--heartbeat", "50ms", "--max-wall", "60s", "--model-timeout", "10s",
		"--retry-base", "1ms", "--max-retries", "2"}
	enc, err := json.Marshal(argv)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run", "TestAgentHelperProcess", "-test.timeout", "90s")
	cmd.Dir = workdir
	cmd.Env = append(os.Environ(),
		"GO_WANT_AGENT_HELPER=1",
		"AGENT_ARGV="+string(enc),
		"AGENT_BOOTSTRAP_TEST=bootstrap-test",
	)
	cr := &childRun{cmd: cmd, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, done: make(chan error, 1)}
	cmd.Stdout = cr.stdout
	cmd.Stderr = cr.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { cr.done <- cmd.Wait() }()
	return cr
}

func waitDone(t *testing.T, cr *childRun, d time.Duration) error {
	t.Helper()
	select {
	case err := <-cr.done:
		return err
	case <-time.After(d):
		_ = cr.cmd.Process.Kill()
		t.Fatalf("child did not exit in %v (stdout=%q stderr=%q)", d, cr.stdout.String(), cr.stderr.String())
		return nil
	}
}

func waitArrival(t *testing.T, g *corresim.Gate, d time.Duration) corresim.Arrival {
	t.Helper()
	select {
	case a := <-g.Arrived:
		return a
	case <-time.After(d):
		t.Fatalf("no submit arrived in %v", d)
		return corresim.Arrival{}
	}
}

func diskFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

const killScript = `[
 {"text":"booking","stop":"tool_use","tokens_in":10,"tokens_out":5,
  "calls":[{"name":"book","input":{"slot":"room@2030-01-01T10:00:00Z","contact_ref":"ct","idempotency_key":"ik"}}]},
 {"text":"ok","stop":"complete","tokens_in":5,"tokens_out":5}
]`

func writeScript(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "script.json")
	if err := os.WriteFile(p, []byte(killScript), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestKillMidSubmitPreCommit kills the agent while its first
// proposal is in flight (never committed): the replacement must
// resubmit the SAME identity, converge on exactly ONE effect, and
// finish — with zero disk writes across both processes.
func TestKillMidSubmitPreCommit(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	gate := &corresim.Gate{Arrived: make(chan corresim.Arrival, 8), Release: make(chan struct{}, 8)}
	sim.PreCommit = gate
	srv := newTestServer(t, sim)
	script, workdir := writeScript(t), t.TempDir()

	c1 := spawnAgent(t, srv.URL, script, workdir)
	arr := waitArrival(t, gate, 15*time.Second)
	if arr.Key != "p5:rn_sim:tc_1_0" || arr.ToolCallID != "tc_1_0" {
		t.Fatalf("first submit identity: %+v", arr)
	}
	// Arrival ⟹ handler parked pre-mutation (gate rule): the kill
	// below lands strictly before any commit. (Never call Sim
	// accessors while parked — the gate holds Sim's lock.)
	if err := c1.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := waitDone(t, c1, 10*time.Second); err == nil {
		t.Fatal("killed child exited 0")
	}
	gate.Release <- struct{}{} // unpark the dead handler (sim survives)
	sim.DisarmPreCommit()      // the replacement must pass through, not park

	c2 := spawnAgent(t, srv.URL, script, workdir)
	if err := waitDone(t, c2, 20*time.Second); err != nil {
		t.Fatalf("replacement: %v stdout=%q stderr=%q", err, c2.stdout.String(), c2.stderr.String())
	}
	var rep map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(c2.stdout.Bytes()), &rep); err != nil {
		t.Fatalf("report: %v (%q)", err, c2.stdout.String())
	}
	if rep["outcome"] != "done" || rep["finished"] != true {
		t.Fatalf("report: %v", rep)
	}
	// Both processes submitted the identical identity (the corpse's
	// released request commits first — Disarm joins it — and the
	// replacement's resubmit converges on that same effect).
	submits := sim.Submits()
	if len(submits) != 2 || submits[0] != submits[1] {
		t.Fatalf("submits: %+v (want 2 identical)", submits)
	}
	if n := sim.EffectCount(); n != 1 {
		t.Fatalf("effects: %d (want exactly 1)", n)
	}
	if fin := sim.Finishes(); len(fin) != 1 || fin[0][0] != "done" {
		t.Fatalf("finishes: %+v", fin)
	}
	if left := diskFiles(t, workdir); len(left) != 0 {
		t.Fatalf("disk writes across kill+restart: %v", left)
	}
}

// TestKillLostResponsePostCommit kills the agent AFTER Core commits
// the proposal but BEFORE the response arrives: the replacement's
// resubmit must converge on the ORIGINAL effect + receipt (exactly
// one provider-side effect, original receipt recorded).
func TestKillLostResponsePostCommit(t *testing.T) {
	sim := corresim.New(corresim.Context(corresim.CtxOptions{}))
	gate := &corresim.Gate{Arrived: make(chan corresim.Arrival, 8), Release: make(chan struct{}, 8)}
	sim.PostCommit = gate
	srv := newTestServer(t, sim)
	script, workdir := writeScript(t), t.TempDir()

	c1 := spawnAgent(t, srv.URL, script, workdir)
	arr := waitArrival(t, gate, 15*time.Second)
	if arr.Key != "p5:rn_sim:tc_1_0" {
		t.Fatalf("submit identity: %+v", arr)
	}
	// PostCommit arrival ⟹ committed but unresponded (the arrival
	// sends strictly after the effect mutation, before the
	// response write): exactly one effect exists while the agent
	// sees nothing. (No Sim accessors while parked — gate rule.)
	if err := c1.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := waitDone(t, c1, 10*time.Second); err == nil {
		t.Fatal("killed child exited 0")
	}
	gate.Release <- struct{}{}
	sim.DisarmPostCommit() // the replacement must pass through, not park

	c2 := spawnAgent(t, srv.URL, script, workdir)
	if err := waitDone(t, c2, 20*time.Second); err != nil {
		t.Fatalf("replacement: %v stdout=%q stderr=%q", err, c2.stdout.String(), c2.stderr.String())
	}
	var rep map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(c2.stdout.Bytes()), &rep); err != nil {
		t.Fatalf("report: %v", err)
	}
	if rep["outcome"] != "done" || rep["finished"] != true {
		t.Fatalf("report: %v", rep)
	}
	submits := sim.Submits()
	if len(submits) != 2 || submits[0] != submits[1] {
		t.Fatalf("submits: %+v (want 2 identical)", submits)
	}
	// Still exactly one effect: the resubmit converged instead of
	// minting, and the ORIGINAL receipt (rc_1) is what got recorded.
	if n := sim.EffectCount(); n != 1 {
		t.Fatalf("effects: %d (want exactly 1)", n)
	}
	recs := sim.Records()
	if len(recs) != 1 || recs[0][0] != "tc_1_0" || recs[0][1] != "ok" || !strings.HasPrefix(recs[0][2], "rc_") {
		t.Fatalf("records: %+v (want tc_1_0 ok + original receipt)", recs)
	}
}
