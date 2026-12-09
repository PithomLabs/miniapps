// Command serve runs Distance slice servers (D-P2-07):
//
//	serve --role ui|core|agent --port PORT   one role (foreground)
//	serve --all                              all three as child processes
//
// DSN resolves as DISTANCE_DATABASE_URL (explicit wins) else ./.dev/dsn.
// Ports come from --port (single) or DISTANCE_{UI,CORE,AGENT}_PORT with
// 8081/8082/8083 defaults (--all). Bind conflicts fail loudly (no silent
// port-picking). Logs carry ports and roles only, never DSN bytes.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/fakes/model"
	"github.com/PithomLabs/miniapps/distance/local"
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
	port := flag.Int("port", 0, "loopback port (single-role mode)")
	all := flag.Bool("all", false, "supervise all three roles")
	flag.Parse()
	if *all == (*role != "") {
		fmt.Fprintln(os.Stderr, "usage: serve --all | serve --role R --port P")
		os.Exit(2)
	}
	if *all {
		os.Exit(supervise())
	}
	if *port <= 0 || *port > 65535 {
		fmt.Fprintln(os.Stderr, "serve: --port must be 1..65535")
		os.Exit(2)
	}
	os.Exit(runRole(*role, *port))
}

func runRole(role string, port int) int {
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
	if role == local.RoleAgent {
		selfCheck()
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve: listen:", err)
		return 1
	}
	fmt.Printf("serve: %s on %s\n", role, addr)
	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second}
	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	return 0
}

// selfCheck runs one fake model turn at agent startup (proves the fake
// wires into a running process; usage logged, shapes only).
func selfCheck() {
	f := &model.Fake{ModelID: "startup-selfcheck", Script: []model.Turn{
		{Text: "ready", Usage: model.Usage{TokensIn: 1, TokensOut: 1}},
	}}
	t, err := f.Complete("startup")
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve: agent self-check failed:", err)
		os.Exit(1)
	}
	fmt.Printf("serve: agent self-check ok (usage %+v)\n", t.Usage)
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
		{local.RoleAgent, envOr("DISTANCE_AGENT_PORT", "8083")},
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	procs := make([]*os.Process, 0, len(kids))
	fail := make(chan error, len(kids))
	for _, k := range kids {
		cmd := exec.CommandContext(ctx, self, "--role", k.role, "--port", k.port)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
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
