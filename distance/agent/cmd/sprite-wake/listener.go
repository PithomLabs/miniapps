package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Listener serves the two wake routes and supervises agent
// children (one wake = at most one child; in-flight runs are
// capped; every run holds exactly one task for its lifetime).
type Listener struct {
	cfg   Config
	tasks *TasksClient
	log   *log.Logger

	sem  chan struct{} // in-flight cap
	wg   sync.WaitGroup
	mu   sync.Mutex
	kids map[*exec.Cmd]context.CancelFunc
}

// Config is the validated startup configuration (all callers
// construct via loadConfig — never half-built).
type Config struct {
	Bind         string
	Port         int
	CoreURL      string
	Tenant       string
	AgentBin     string
	ModelScript  string
	BootstrapEnv string
	Bootstrap    string // agent drain credential (child env only)
	WakeBearer   string
	ClaimedBy    string
	MaxInflight  int
	MaxRun       time.Duration
	TaskExpire   time.Duration
	Heartbeat    time.Duration
	TasksSocket  string
	ShutdownWait time.Duration
}

func NewListener(cfg Config, tasks *TasksClient, logger *log.Logger) *Listener {
	return &Listener{
		cfg: cfg, tasks: tasks, log: logger,
		sem: make(chan struct{}, cfg.MaxInflight), kids: map[*exec.Cmd]context.CancelFunc{},
	}
}

// Routes wires exactly two paths (method-strict; the mux 404s
// everything else — no admin, shell, fs, or debug surface).
func (l *Listener) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /wake", l.handleWake)
	return mux
}

// wakeRequest is the informational wake body (the tenant slot
// is IGNORED — the listener's fixed startup tenant wins; the
// run id names logs/tasks only).
type wakeRequest struct {
	Tenant string `json:"tenant"`
	RunID  string `json:"run_id"`
}

func (l *Listener) handleWake(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(authToken(r)), []byte(l.cfg.WakeBearer)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var req wakeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	select {
	case l.sem <- struct{}{}:
	default:
		w.WriteHeader(http.StatusTooManyRequests) // dispatch retries
		return
	}
	task := taskName(req.RunID)
	// The hold MUST exist before the child starts (a spawn
	// without a hold can sleep mid-run when the sprite idles).
	if err := l.tasks.Create(task, l.cfg.TaskExpire); err != nil {
		<-l.sem
		l.log.Printf("wake %s: task create: %v", task, err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	l.log.Printf("wake %s: task hold created (ttl %s)", task, l.cfg.TaskExpire)
	ctx, cancel := context.WithCancel(context.Background())
	args := []string{"--core-url", l.cfg.CoreURL, "--tenant", l.cfg.Tenant,
		"--bootstrap-env", l.cfg.BootstrapEnv, "--model-script", l.cfg.ModelScript,
		"--claimed-by", l.cfg.ClaimedBy}
	cmd := exec.CommandContext(ctx, l.cfg.AgentBin, args...)
	// Process-group execution: cancellation kills the whole
	// tree. Grandchildren (model subprocesses) MUST die with
	// the agent — an orphaned pipe-holder wedges cmd.Wait() in
	// awaitGoroutines, leaking the hold and the slot (found
	// red: a surviving sleep grandchild hung supervision).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// Backstop: supervision never wedges on I/O, even if a
	// grandchild outruns the group kill by forking mid-teardown.
	cmd.WaitDelay = 5 * time.Second
	// The child inherits the service environment (non-secret by
	// construction — secrets live in the 0600 config file, never
	// in service env) plus its own drain credential under the
	// configured name. The WAKE bearer never enters the child.
	cmd.Env = append(os.Environ(), l.cfg.BootstrapEnv+"="+l.cfg.Bootstrap)
	cmd.Stdout, cmd.Stderr = l.log.Writer(), l.log.Writer()
	if err := cmd.Start(); err != nil {
		cancel()
		<-l.sem
		_ = l.tasks.Delete(task)
		l.log.Printf("wake %s: spawn: %v", task, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	l.mu.Lock()
	l.kids[cmd] = cancel
	l.mu.Unlock()
	l.wg.Add(1)
	go l.supervise(cmd, cancel, task)
	l.log.Printf("wake %s: agent started (run %q)", task, req.RunID)
	w.WriteHeader(http.StatusAccepted)
}

// supervise heartbeats the hold until the child exits (or the
// run cap kills it), then releases the hold and the slot. Runs
// to completion exactly once per spawn — no path leaks either.
func (l *Listener) supervise(cmd *exec.Cmd, cancel context.CancelFunc, task string) {
	defer l.wg.Done()
	defer func() {
		l.mu.Lock()
		delete(l.kids, cmd)
		l.mu.Unlock()
		<-l.sem
	}()
	deadline := time.Now().Add(l.cfg.MaxRun)
	tick := time.NewTicker(l.cfg.Heartbeat)
	defer tick.Stop()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case err := <-done:
			if err != nil {
				l.log.Printf("wake %s: agent exit: %v", task, err)
			} else {
				l.log.Printf("wake %s: agent exit 0", task)
			}
			if derr := l.tasks.Delete(task); derr != nil {
				l.log.Printf("wake %s: task delete: %v", task, derr)
			} else {
				l.log.Printf("wake %s: task hold released", task)
			}
			return
		case t := <-tick.C:
			if t.After(deadline) {
				l.log.Printf("wake %s: run cap reached; stopping agent", task)
				cancel() // SIGKILL via CommandContext (no grace: cap hit)
				continue
			}
			if herr := l.tasks.Refresh(task, l.cfg.TaskExpire); herr != nil {
				l.log.Printf("wake %s: heartbeat: %v", task, herr)
			}
		}
	}
}

// authToken extracts the bearer token (empty unless exactly
// "Bearer <token>").
func authToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	typ, tok, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(typ, "bearer") || tok == "" {
		return ""
	}
	return tok
}

// taskName builds a unique hold name (URL-safe, bounded — the
// run id is sanitized, never trusted verbatim).
func taskName(runID string) string {
	var b strings.Builder
	b.WriteString("wake-")
	rid := strings.ToLower(runID)
	if rid == "" {
		rid = "norun"
	}
	n := 0
	for _, c := range rid {
		if n >= 32 {
			break
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(byte(c))
			n++
		} else if n > 0 {
			b.WriteByte('-')
			n++
		}
	}
	var rand6 [3]byte
	_, _ = rand.Read(rand6[:])
	b.WriteByte('-')
	b.WriteString(hex.EncodeToString(rand6[:]))
	return strings.Trim(b.String(), "-")
}

// Shutdown terminates children (TERM, grace, KILL) and waits for
// supervision to release every hold (the caller drains the HTTP
// server first so no new wake lands mid-shutdown).
func (l *Listener) Shutdown(ctx context.Context) {
	l.mu.Lock()
	kids := make([]*exec.Cmd, 0, len(l.kids))
	cancels := make([]context.CancelFunc, 0, len(l.kids))
	for cmd, cancel := range l.kids {
		kids = append(kids, cmd)
		cancels = append(cancels, cancel)
	}
	l.mu.Unlock()
	for _, cmd := range kids {
		if cmd.Process != nil {
			// Group TERM (children share the agent's group
			// via Setpgid — graceful tree stop).
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
	}
	stopped := make(chan struct{})
	go func() { l.wg.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(l.cfg.ShutdownWait):
		for _, cancel := range cancels {
			cancel() // escalate: CommandContext KILLs
		}
		<-stopped
	case <-ctx.Done():
		for _, cancel := range cancels {
			cancel()
		}
	}
}
