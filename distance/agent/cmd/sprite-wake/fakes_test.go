package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeTasks is a Tasks-API double over a unix socket (same wire
// as /.sprite/api.sock): records every call with expiry values.
type fakeTasks struct {
	t      *testing.T
	mu     sync.Mutex
	calls  []taskCall
	create func(name string, expire int) int // status override (nil = 201)
}

type taskCall struct {
	Method string
	Name   string
	Expire int
	At     time.Time
}

func newFakeTasks(t *testing.T) (*fakeTasks, string) {
	t.Helper()
	ft := &fakeTasks{t: t}
	sock := filepath.Join(t.TempDir(), "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Name   string `json:"name"`
			Expire int    `json:"expire"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		st := http.StatusCreated
		if ft.create != nil {
			st = ft.create(b.Name, b.Expire)
		}
		ft.mu.Lock()
		ft.calls = append(ft.calls, taskCall{"POST", b.Name, b.Expire, time.Now()})
		ft.mu.Unlock()
		w.WriteHeader(st)
	})
	mux.HandleFunc("PUT /v1/tasks/{name}", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Expire int `json:"expire"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		ft.mu.Lock()
		ft.calls = append(ft.calls, taskCall{"PUT", r.PathValue("name"), b.Expire, time.Now()})
		ft.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("DELETE /v1/tasks/{name}", func(w http.ResponseWriter, r *http.Request) {
		ft.mu.Lock()
		ft.calls = append(ft.calls, taskCall{"DELETE", r.PathValue("name"), 0, time.Now()})
		ft.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ft, sock
}

func (f *fakeTasks) snapshot() []taskCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]taskCall(nil), f.calls...)
}

func (f *fakeTasks) count(method string) int {
	n := 0
	for _, c := range f.snapshot() {
		if c.Method == method {
			n++
		}
	}
	return n
}

// fakeAgent writes an executable script behaving per mode:
// "ok" exits 0, "slow:N" sleeps N then exits 0, "fenced" exits
// 2. It records argv, whether the bootstrap arrived under its
// configured name, and whether the wake bearer leaks anywhere
// in the child environment (it must not).
func fakeAgent(t *testing.T, mode, rec, bootstrap, bearer string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agent")
	body := "#!/bin/sh\n" +
		"echo \"argv:$*\" >> " + rec + "\n" +
		"if [ \"$DISTANCE_AGENT_BOOTSTRAP\" = \"" + bootstrap + "\" ]; then echo \"bootstrap:ok\" >> " + rec + "; else echo \"bootstrap:BAD\" >> " + rec + "; fi\n" +
		"if env | grep -q \"" + bearer + "\"; then echo \"LEAK:wake-bearer\" >> " + rec + "; fi\n"
	switch {
	case mode == "fenced":
		body += "exit 2\n"
	case mode == "envaudit":
		// Report env var NAMES only (never values — presence
		// proofs must not exfiltrate even synthetic secrets),
		// plus whether the bootstrap value matches expectation.
		// Absolute tool paths: the audited child intentionally
		// has no PATH (allowlist carries no PATH entry).
		body += "/usr/bin/env | /usr/bin/cut -d= -f1 | LC_ALL=C /usr/bin/sort | /usr/bin/uniq -c > " + rec + "\n"
		body += "echo \"bootstrap-match:$([ \"$DISTANCE_AGENT_BOOTSTRAP\" = \"" + bootstrap + "\" ] && echo yes || echo no)\" >> " + rec + "\n"
		body += "exit 0\n"
	case mode == "grandchild":
		// A background grandchild (model-subprocess shape) plus
		// a foreground sleep (keeps the agent alive for the kill).
		body += "sleep 30 &\necho \"grandchild:$!\" >> " + rec + "\nsleep 30\nexit 0\n"
	case len(mode) > 5 && mode[:5] == "slow:":
		body += "sleep " + mode[5:] + "\nexit 0\n"
	default:
		body += "exit 0\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// testConfig builds a valid Config with short timings (caller
// overrides fields as needed).
func testConfig(t *testing.T, sock, agentBin string) Config {
	t.Helper()
	return Config{
		Bind: "127.0.0.1", Port: 18080,
		CoreURL: "https://edge.invalid/_agent", Tenant: "tenant-test",
		AgentBin: agentBin, ModelScript: "/nonexistent-model.json",
		BootstrapEnv: "DISTANCE_AGENT_BOOTSTRAP", Bootstrap: "synthetic-bootstrap-test-value-00000",
		WakeBearer: "synthetic-wake-bearer-test-value-0000", ClaimedBy: "test",
		MaxInflight: 4, MaxRun: 30 * time.Second,
		TaskExpire: 5 * time.Second, Heartbeat: 100 * time.Millisecond,
		TasksSocket: sock, ShutdownWait: 2 * time.Second,
	}
}

// discardLogger sinks listener logs (tests assert files and
// API calls, never log text).
func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

func sha256Sum(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// freePort returns an available loopback port (bind-then-close;
// the caller dials it immediately — test-only).
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

func waitURL(t *testing.T, url string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		resp, err := http.Get(url) //nolint:gosec,noctx
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("never ready: %s", url)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
