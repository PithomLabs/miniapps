package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/httpbound"
	"github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapp-studio/t1/webauth"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/server"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
	"github.com/jackc/pgx/v5"
	riverqueue "github.com/riverqueue/river"
)

// fakeRunner replicates the PINNED River Start semantics (S0):
// Start returns nil immediately once workers run in the
// background; it is not a lifetime signal. The supervisor
// under test is the genuine runServe path.
type fakeRunner struct {
	startErr  error
	stopCalls int
	stopErr   error
}

func (f *fakeRunner) Start(context.Context) error { return f.startErr }
func (f *fakeRunner) Stop(context.Context) error {
	f.stopCalls++
	return f.stopErr
}
func (f *fakeRunner) Client() *riverqueue.Client[pgx.Tx] { return nil }

var _ river.Runner = (*fakeRunner)(nil)

// serveRig overrides openAppFunc with a real HTTP server over
// memory ops plus a semantics-faithful runner. Returns the
// runner for shutdown assertions.
func serveRig(t *testing.T, ops *usecase.Ops, r river.Runner) {
	t.Helper()
	prev := openAppFunc
	openAppFunc = func(ctx context.Context, cfg AppConfig) (*app, error) {
		hb, err := server.New(server.Config{
			Ops: ops, Sessions: webauth.NewMemory(),
			OperatorToken: cfg.OpToken,
			WebhookToken:  cfg.WhToken,
			HTTP: httpbound.Config{ReadTimeout: 10 * time.Second,
				WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute,
				MaxBodyBytes: 1 << 20},
		})
		if err != nil {
			return nil, err
		}
		return &app{ops: ops, hb: hb, runner: r, addr: cfg.Addr}, nil
	}
	t.Cleanup(func() { openAppFunc = prev })
}

func serveEnv(t *testing.T, addr string) {
	t.Helper()
	t.Setenv("ESTIMATOR_DATABASE_URL", "postgres://dummy/dummy?sslmode=disable")
	t.Setenv("ESTIMATOR_OPERATOR_TOKEN", "op-test-token")
	t.Setenv("ESTIMATOR_WEBHOOK_TOKEN", "wh-test-token")
	t.Setenv("ESTIMATOR_ADDR", addr)
	t.Setenv("ESTIMATOR_TENANT", "t1")
	t.Setenv("ESTIMATOR_ACTOR", "tester")
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// waitServing polls the unauthenticated login page until it
// answers 200 or the deadline passes.
func waitServing(t *testing.T, addr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	url := "http://" + addr + "/login"
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			t.Fatalf("GET /login status = %d, want 200", resp.StatusCode)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("server on %s never answered /login", addr)
}

func TestServeStaysAliveAndServes(t *testing.T) {
	ops, _ := memoryRig(t)
	r := &fakeRunner{}
	serveRig(t, ops, r)
	addr := freeAddr(t)
	serveEnv(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- runServe(ctx, nil) }()

	waitServing(t, addr, 5*time.Second)

	// Still running: must NOT have exited already.
	select {
	case code := <-done:
		t.Fatalf("serve exited early with code %d; want still alive", code)
	default:
	}

	// Real response body, not just a bound port.
	resp, err := http.Get("http://" + addr + "/login")
	if err != nil {
		t.Fatalf("GET /login: %v", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "form") {
		t.Fatalf("GET /login = %d, want 200 with a login form", resp.StatusCode)
	}

	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("serve exit = %d after cancel, want %d", code, exitOK)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not shut down within 10s of cancel")
	}
	if r.stopCalls != 1 {
		t.Fatalf("runner.Stop calls = %d, want 1", r.stopCalls)
	}

	// Listener closed: connections refused after shutdown.
	time.Sleep(100 * time.Millisecond)
	if _, err := http.Get("http://" + addr + "/login"); err == nil {
		t.Fatal("server still accepts connections after shutdown")
	}
}

func TestServeOccupiedPortFails(t *testing.T) {
	ops, _ := memoryRig(t)
	serveRig(t, ops, &fakeRunner{})
	addr := freeAddr(t)
	hold, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	serveEnv(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- runServe(ctx, nil) }()
	select {
	case code := <-done:
		if code == exitOK {
			t.Fatal("serve on an occupied port exited 0; want failure")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("serve on an occupied port never reported failure")
	}
}

func TestServeRunnerStartErrorPropagates(t *testing.T) {
	ops, _ := memoryRig(t)
	serveRig(t, ops, &fakeRunner{startErr: fmt.Errorf("river down")})
	serveEnv(t, freeAddr(t))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- runServe(ctx, nil) }()
	select {
	case code := <-done:
		if code == exitOK {
			t.Fatal("serve with failing River start exited 0; want failure")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("serve with failing River start never exited")
	}
}

func TestServeCancelBeforeReady(t *testing.T) {
	ops, _ := memoryRig(t)
	r := &fakeRunner{}
	serveRig(t, ops, r)
	serveEnv(t, freeAddr(t))

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancelled before serve even starts
	done := make(chan int, 1)
	go func() { done <- runServe(ctx, nil) }()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("pre-cancelled serve exit = %d, want %d", code, exitOK)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("pre-cancelled serve never exited")
	}
	if r.stopCalls > 1 {
		t.Fatalf("runner.Stop calls = %d, want at most 1", r.stopCalls)
	}
}

func TestServeInternalStopDrainsWorkers(t *testing.T) {
	ops, _ := memoryRig(t)
	r := &fakeRunner{}
	var hb interface{ Close() error }
	prev := openAppFunc
	openAppFunc = func(ctx context.Context, cfg AppConfig) (*app, error) {
		srv, err := server.New(server.Config{
			Ops: ops, Sessions: webauth.NewMemory(),
			OperatorToken: cfg.OpToken,
			WebhookToken:  cfg.WhToken,
			HTTP: httpbound.Config{ReadTimeout: 10 * time.Second,
				WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute,
				MaxBodyBytes: 1 << 20},
		})
		if err != nil {
			return nil, err
		}
		hb = srv
		return &app{ops: ops, hb: srv, runner: r, addr: cfg.Addr}, nil
	}
	t.Cleanup(func() { openAppFunc = prev })
	addr := freeAddr(t)
	serveEnv(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- runServe(ctx, nil) }()
	waitServing(t, addr, 5*time.Second)

	// Server stops on its own (not via ctx): workers must
	// still drain and the exit must be clean, not a crash.
	if err := hb.Close(); err != nil {
		t.Fatalf("close server: %v", err)
	}
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("serve exit after internal stop = %d, want %d", code, exitOK)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not exit after internal server stop")
	}
	if r.stopCalls != 1 {
		t.Fatalf("runner.Stop calls = %d, want 1", r.stopCalls)
	}
}

func TestServeRepeatedStartStop(t *testing.T) {
	ops, _ := memoryRig(t)
	for i := 0; i < 2; i++ {
		r := &fakeRunner{}
		serveRig(t, ops, r)
		addr := freeAddr(t)
		serveEnv(t, addr)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan int, 1)
		go func() { done <- runServe(ctx, nil) }()
		waitServing(t, addr, 5*time.Second)
		cancel()
		select {
		case code := <-done:
			if code != exitOK {
				t.Fatalf("cycle %d: serve exit = %d, want %d", i, code, exitOK)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("cycle %d: serve did not stop", i)
		}
		if r.stopCalls != 1 {
			t.Fatalf("cycle %d: runner.Stop calls = %d, want 1", i, r.stopCalls)
		}
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}
