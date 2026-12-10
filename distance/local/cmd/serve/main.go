// Command serve runs Distance slices (D-P2-07, R3, WP1):
//
//	serve --role ui|core --port PORT   one server role (foreground)
//	serve --role agent [agent flags] [-- extra agent flags...]
//	                                     one agent invocation (foreground)
//	serve --all                           supervise the ui + core servers
//
// The Core server resolves its DSN as DISTANCE_DATABASE_URL
// (explicit wins) else ./.dev/dsn and binds loopback only; bind
// conflicts fail loudly (no silent port-picking). Core mounts the
// Role 2b agent API (drain credential from DISTANCE_AGENT_BOOTSTRAP)
// and the narrow UI API (service credential from
// DISTANCE_UI_SERVICE_TOKEN, both required on core). The UI role is
// NOT database-backed: it serves the POC page DB-free and relays to
// Core over HTTP (Core URL from DISTANCE_CORE_URL, default loopback
// core port; service credential + session secret from
// DISTANCE_UI_SERVICE_TOKEN / DISTANCE_UI_SESSION_SECRET). The agent role is
// NOT a server: it launches the DB-free agent binary once (drain
// one run, loop it, report, exit) and returns the agent's exit
// code. --all supervises the two long-lived servers only:
// one-shot agents run via explicit serve --role agent invocations
// (redrain policy is separate scope, not a supervisor loop).
//
// Logs carry ports and roles only, never DSN or credential bytes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/wake"
	"github.com/PithomLabs/miniapps/distance/core/worker"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/seed"
	"github.com/PithomLabs/miniapps/distance/local"
	"github.com/PithomLabs/miniapps/distance/ui"
	"github.com/jackc/pgx/v5/pgxpool"
)

func resolveDSN() (string, error) {
	if v := os.Getenv("DISTANCE_DATABASE_URL"); v != "" {
		return v, nil
	}
	raw, err := os.ReadFile(".dev/dsn")
	if err != nil {
		return "", fmt.Errorf("no DISTANCE_DATABASE_URL and no .dev/dsn (run dev:up first)")
	}
	return strings.TrimSpace(string(raw)), nil
}

func main() {
	role := flag.String("role", "", "ui|core|agent (single-role mode)")
	port := flag.Int("port", 0, "loopback port (server roles only)")
	all := flag.Bool("all", false, "supervise the ui + core servers")
	agentBin := flag.String("agent-bin", "", "agent binary path (agent role; default: sibling, else PATH)")
	coreURL := flag.String("core-url", "", "Core agent-service URL (agent role; default: loopback core port)")
	tenant := flag.String("tenant", "", "tenant to drain (agent role; or DISTANCE_AGENT_TENANT)")
	bootstrapEnv := flag.String("bootstrap-env", "", "NAME of the drain-credential env var (agent role; default DISTANCE_AGENT_BOOTSTRAP)")
	flag.Parse()
	if *all == (*role != "") {
		usage()
		os.Exit(2)
	}
	if *all {
		os.Exit(supervise())
	}
	if *role == local.RoleAgent {
		os.Exit(runAgent(*agentBin, *coreURL, *tenant, *bootstrapEnv, flag.Args()))
	}
	if *port <= 0 || *port > 65535 {
		fmt.Fprintln(os.Stderr, "serve: --port must be 1..65535")
		os.Exit(2)
	}
	os.Exit(runServer(*role, *port))
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  serve --role ui|core --port P      one server (foreground)")
	fmt.Fprintln(os.Stderr, "  serve --role agent [--agent-bin PATH] [--core-url URL] [--tenant T]")
	fmt.Fprintln(os.Stderr, "        [--bootstrap-env NAME] [-- extra agent flags...]")
	fmt.Fprintln(os.Stderr, "  serve --all                        supervise ui + core")
}

func runServer(role string, port int) int {
	if role == local.RoleUI {
		return runUI(port)
	}
	dsn, err := resolveDSN()
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	want, err := distancedb.LatestAvailable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	srv, err := local.New(role, dsn, want)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	defer srv.Pool.Close()
	if role == local.RoleCore {
		boot := os.Getenv("DISTANCE_AGENT_BOOTSTRAP")
		if boot == "" {
			fmt.Fprintln(os.Stderr, "serve: core role requires DISTANCE_AGENT_BOOTSTRAP")
			return 1
		}
		if err := srv.MountAgentAPI([]byte(boot)); err != nil {
			fmt.Fprintln(os.Stderr, "serve: mount agent API:", err)
			return 1
		}
		svc := os.Getenv("DISTANCE_UI_SERVICE_TOKEN")
		if svc == "" {
			fmt.Fprintln(os.Stderr, "serve: core role requires DISTANCE_UI_SERVICE_TOKEN")
			return 1
		}
		if err := srv.MountUIAPI([]byte(svc), seed.DemoTenantID, seed.DemoProjectID, seed.DemoContactID); err != nil {
			fmt.Fprintln(os.Stderr, "serve: mount UI API:", err)
			return 1
		}
		demoCtx, demoCancel := context.WithTimeout(context.Background(), local.DemoBootTimeout)
		defer demoCancel()
		if err := local.RequireDemoSchema(demoCtx, srv.Pool); err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			return 1
		}
		notifyURL := os.Getenv("DISTANCE_DEMO_NOTIFY_URL")
		if notifyURL == "" {
			notifyURL = "http://" + net.JoinHostPort("127.0.0.1", envOr("DISTANCE_NOTIFY_PORT", "18099"))
		}
		if err := srv.MountDemo(demoCtx, []byte(svc), dsn, notifyURL); err != nil {
			fmt.Fprintln(os.Stderr, "serve: mount demo API:", err)
			return 1
		}
		if err := startDispatch(role, port, dsn, srv.Pool); err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			return 1
		}
	}
	return listenServe(role, port, srv.Handler())
}

// startDispatch starts the dispatch-only worker on Core: pending
// runs mark running through the D-P4-06 budgets gate, then wake.
// The waker is the remote Sprite when DISTANCE_SPRITE_WAKE_URL is
// set (hosted; bearer from DISTANCE_SPRITE_WAKE_TOKEN, fail
// closed), else the sidecar when an agent binary resolves
// (explicit DISTANCE_AGENT_BIN, else sibling/PATH), else manual
// mode (runs wait for an explicit agent invocation — loud, never
// silent).
// Model script (DISTANCE_AGENT_MODEL_SCRIPT, optional) passes to
// sidecar agents; empty means the agent default (which refuses
// live use — fail-closed). The runner dies with the process (same
// contract as HTTP serving); River retries undecided dispatches.
func startDispatch(role string, port int, dsn string, pool *pgxpool.Pool) error {
	selfURL := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	waker, how, err := selectWaker(os.Getenv, selfURL, role)
	if err != nil {
		return err
	}
	fmt.Printf("serve: %s dispatch: %s\n", role, how)
	if _, err := local.ServeDispatch(context.Background(), pool, dsn, waker); err != nil {
		return fmt.Errorf("dispatch start: %w", err)
	}
	return nil
}

// selectWaker picks the dispatch waker (pure in env/selfURL —
// subprocess-free, DB-free, fully testable). Hosted Sprite wake
// wins when explicitly configured (fail closed on a half-present
// pair); else the local sidecar; else manual mode. The three
// never mix.
func selectWaker(env func(string) string, selfURL, role string) (worker.Waker, string, error) {
	_ = role
	if spriteURL := env("DISTANCE_SPRITE_WAKE_URL"); spriteURL != "" {
		token := env("DISTANCE_SPRITE_WAKE_TOKEN")
		remote, err := wake.NewRemote(wake.RemoteConfig{WakeURL: spriteURL, Bearer: token})
		if err != nil {
			return nil, "", fmt.Errorf("dispatch waker: %w", err)
		}
		return remote, "remote Sprite wake", nil
	}
	if bin, err := resolveAgentBin(env("DISTANCE_AGENT_BIN")); err == nil {
		script := env("DISTANCE_AGENT_MODEL_SCRIPT")
		sidecar, err := wake.New(wake.Config{
			Bin: bin, CoreURL: selfURL,
			BootstrapEnv: "DISTANCE_AGENT_BOOTSTRAP", ModelScript: script,
			Log: os.Stderr,
		})
		if err != nil {
			return nil, "", fmt.Errorf("dispatch waker: %w", err)
		}
		return sidecar, "sidecar wake via " + bin, nil
	} else {
		return wake.Manual{}, "manual wake mode (no agent binary: " + err.Error() + ")", nil
	}
}

// runUI serves the POC page DB-free (no DSN resolved, none read —
// the UI process relays everything to Core over HTTP).
func runUI(port int) int {
	coreURL := os.Getenv("DISTANCE_CORE_URL")
	if coreURL == "" {
		coreURL = "http://" + net.JoinHostPort("127.0.0.1", envOr("DISTANCE_CORE_PORT", "8082"))
	}
	svc := os.Getenv("DISTANCE_UI_SERVICE_TOKEN")
	if svc == "" {
		fmt.Fprintln(os.Stderr, "serve: ui role requires DISTANCE_UI_SERVICE_TOKEN")
		return 1
	}
	secret := os.Getenv("DISTANCE_UI_SESSION_SECRET")
	if secret == "" {
		fmt.Fprintln(os.Stderr, "serve: ui role requires DISTANCE_UI_SESSION_SECRET")
		return 1
	}
	srv, err := ui.New(ui.Config{
		CoreBase: coreURL, ServiceToken: svc, SessionSecret: []byte(secret),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve: ui:", err)
		return 1
	}
	return listenServe(local.RoleUI, port, srv.Routes())
}

func listenServe(role string, port int, h http.Handler) int {
	bind := "127.0.0.1"
	// The UI listener alone may bind publicly (hosted edge for
	// Fly Proxy); every other role stays loopback-only. The bind
	// must be an IP literal — anything else fails closed.
	if role == local.RoleUI {
		if v := os.Getenv("DISTANCE_UI_BIND"); v != "" {
			if net.ParseIP(v) == nil {
				fmt.Fprintln(os.Stderr, "serve: bad DISTANCE_UI_BIND (IP literal required)")
				return 1
			}
			bind = v
		}
	}
	addr := net.JoinHostPort(bind, strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve: listen:", err)
		return 1
	}
	fmt.Printf("serve: %s on %s\n", role, addr)
	httpSrv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	return 0
}

// runAgent launches one agent invocation and returns its exit code
// (0 done/stopped/no_work, 1 error, 2 fenced). extra passes through
// to the agent verbatim (flags after --: --model-script,
// --max-turns, ...). The drain credential travels by INHERITED env
// under its existing name — serve never reads the value.
func runAgent(binFlag, coreFlag, tenantFlag, bootFlag string, extra []string) int {
	portSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			portSet = true
		}
	})
	if portSet {
		fmt.Fprintln(os.Stderr, "serve: --port is server-only (the agent role takes no port)")
		return 2
	}
	bin, err := resolveAgentBin(binFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	coreURL := coreFlag
	if coreURL == "" {
		coreURL = os.Getenv("DISTANCE_CORE_URL")
	}
	if coreURL == "" {
		coreURL = "http://" + net.JoinHostPort("127.0.0.1", envOr("DISTANCE_CORE_PORT", "8082"))
	}
	tenant := tenantFlag
	if tenant == "" {
		tenant = os.Getenv("DISTANCE_AGENT_TENANT")
	}
	if tenant == "" {
		fmt.Fprintln(os.Stderr, "serve: agent role requires --tenant (or DISTANCE_AGENT_TENANT)")
		return 2
	}
	bootName := bootFlag
	if bootName == "" {
		bootName = "DISTANCE_AGENT_BOOTSTRAP"
	}
	args := []string{"--core-url", coreURL, "--tenant", tenant, "--bootstrap-env", bootName}
	args = append(args, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Forward shutdown to the child: it stops its loop cleanly
	// (reclaim resumes after restart) and serve exits with its code.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "serve: start agent:", err)
		return 1
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-sig:
				_ = cmd.Process.Signal(s)
			case <-done:
				return
			}
		}
	}()
	if err := cmd.Wait(); err == nil {
		return 0
	} else {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "serve: agent wait:", err)
		return 1
	}
}

// resolveAgentBin finds the agent binary: explicit flag wins, then
// the sibling next to the serve executable (co-located layout),
// then PATH.
func resolveAgentBin(flagVal string) (string, error) {
	if flagVal != "" {
		return flagVal, nil
	}
	if self, err := os.Executable(); err == nil {
		sib := filepath.Join(filepath.Dir(self), "agent")
		if fi, err := os.Stat(sib); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return sib, nil
		}
	}
	if p, err := exec.LookPath("agent"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("agent binary not found (pass --agent-bin)")
}

func supervise() int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	type child struct {
		role string
		port string
	}
	kids := []child{
		{local.RoleUI, envOr("DISTANCE_UI_PORT", "8081")},
		{local.RoleCore, envOr("DISTANCE_CORE_PORT", "8082")},
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	procs := make([]*os.Process, 0, len(kids))
	fail := make(chan error, len(kids))
	for _, k := range kids {
		cmd := exec.CommandContext(ctx, self, "--role", k.role, "--port", k.port)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		// Least privilege per child (the UI must never see
		// the DSN or agent bootstrap, even though the
		// supervisor holds the full environment).
		cmd.Env = childEnv(k.role)
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "serve: start", k.role, err)
			stopProcs(procs)
			return 1
		}
		procs = append(procs, cmd.Process)
		go func() { fail <- cmd.Wait() }()
	}
	select {
	case err := <-fail:
		// A child exited (crash or bind conflict): stop siblings, fail loud.
		fmt.Fprintln(os.Stderr, "serve: child exited:", err)
		stopProcs(procs)
		return 1
	case <-ctx.Done():
		stopProcs(procs)
		return 0
	}
}

// childEnv builds the allowlisted environment for one supervised
// role (audited against every os.Getenv in this binary — a new
// read without an allowlist entry fails closed in the child).
// PATH is the only generic entry (binary resolution); every
// secret is role-scoped. Unknown roles get PATH only.
func childEnv(role string) []string {
	allow := map[string]bool{"PATH": true}
	switch role {
	case local.RoleUI:
		for _, k := range []string{
			"DISTANCE_CORE_URL", "DISTANCE_CORE_PORT",
			"DISTANCE_UI_SERVICE_TOKEN", "DISTANCE_UI_SESSION_SECRET",
			"DISTANCE_UI_BIND",
		} {
			allow[k] = true
		}
	case local.RoleCore:
		for _, k := range []string{
			"DISTANCE_DATABASE_URL",
			"DISTANCE_AGENT_BOOTSTRAP",
			"DISTANCE_UI_SERVICE_TOKEN",
			"DISTANCE_DEMO_NOTIFY_URL", "DISTANCE_NOTIFY_PORT",
			"DISTANCE_SPRITE_WAKE_URL", "DISTANCE_SPRITE_WAKE_TOKEN",
			"DISTANCE_AGENT_BIN", "DISTANCE_AGENT_MODEL_SCRIPT",
		} {
			allow[k] = true
		}
	}
	out := make([]string, 0, len(allow))
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && allow[k] {
			out = append(out, kv)
		}
	}
	return out
}

func stopProcs(procs []*os.Process) {
	for _, p := range procs {
		_ = p.Signal(syscall.SIGTERM)
	}
	done := time.Now().Add(5 * time.Second)
	for _, p := range procs {
		for time.Now().Before(done) {
			if err := p.Signal(syscall.Signal(0)); err != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = p.Kill()
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
