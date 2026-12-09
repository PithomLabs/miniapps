package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/observe"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/persist"
	pricing "github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

// Exit codes: 0 ok, 2 usage/input error, 1 operational error.
const (
	exitOK      = 0
	exitUsage   = 2
	exitFailure = 1
)

// openOpsFunc wires the canonical ops (overridden in tests with a
// memory-backed rig; production always opens openOps).
var openOpsFunc = openOps

// openAppFunc wires the serving deployment (serve path only).
var openAppFunc = openApp

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage()
		return exitOK
	}
	ctx := context.Background()
	switch args[0] {
	case "price":
		return runPrice(ctx, args[1:])
	case "show":
		return runShow(ctx, args[1:])
	case "serve":
		return runServe(ctx, args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
		usage()
		return exitUsage
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `estimator-pro: deterministic tiered service-job pricing.

Usage:
  estimator-pro price --request FILE --key KEY   price one property (JSON result)
  estimator-pro show --key KEY                   show a committed estimate
  estimator-pro serve                            run the UI + workers

Environment:
  ESTIMATOR_DATABASE_URL   Miniapp-owned Postgres DSN (required; never logged)
  ESTIMATOR_RATECARD       rate card JSON (default ./config/ratecard.json)
  ESTIMATOR_TENANT         tenant id (default "local")
  ESTIMATOR_ACTOR          audit actor (default "local-operator")
  ESTIMATOR_ADDR           serve address (default 127.0.0.1:8080)
  ESTIMATOR_OPERATOR_TOKEN UI login token (required for serve)
  ESTIMATOR_WEBHOOK_TOKEN  webhook bearer token (required for serve)
  ESTIMATOR_TENANTS        CSV tenant allowlist (default ESTIMATOR_TENANT)
  ESTIMATOR_SENDER         provider name (default "sim")
  ESTIMATOR_TLS_CERT/KEY   TLS files (both set = HTTPS serve)
`)
}

func flags(args []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		if len(args[i]) > 2 && args[i][:2] == "--" {
			k := args[i][2:]
			if i+1 < len(args) {
				out[k] = args[i+1]
				i++
			} else {
				out[k] = ""
			}
		}
	}
	return out
}

func runPrice(ctx context.Context, args []string) int {
	f := flags(args)
	if f["request"] == "" || f["key"] == "" {
		fmt.Fprintln(os.Stderr, "price requires --request FILE and --key KEY")
		return exitUsage
	}
	raw, err := os.ReadFile(f["request"])
	if err != nil {
		fmt.Fprintln(os.Stderr, "read request:", err)
		return exitUsage
	}
	req, err := persist.ParseRequest(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	cfg, err := loadBaseConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailure
	}
	ops, h, err := openOpsFunc(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailure
	}
	defer h.Close()
	// CLI is one adapter among many: the canonical operation does
	// the work, identically to UI/webhook/worker invocations.
	out, err := ops.SubmitEstimate(cliIdentity(ctx, cfg), f["key"], req, raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if _, ok := err.(*pricing.ValidationError); ok {
			return exitUsage
		}
		return exitFailure
	}
	enc, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(enc))
	return exitOK
}

func runShow(ctx context.Context, args []string) int {
	f := flags(args)
	if f["key"] == "" {
		fmt.Fprintln(os.Stderr, "show requires --key KEY")
		return exitUsage
	}
	cfg, err := loadBaseConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailure
	}
	ops, h, err := openOpsFunc(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailure
	}
	defer h.Close()
	out, err := ops.EstimateDetail(cliIdentity(ctx, cfg), f["key"])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	enc, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(enc))
	return exitOK
}

func runServe(ctx context.Context, args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "serve takes no arguments")
		return exitUsage
	}
	cfg, err := loadServeConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	a, err := openAppFunc(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailure
	}
	defer a.Close()
	shutdown, err := observe.Setup(ctx, observe.Config{Service: "estimator-pro", Stdout: os.Stderr})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailure
	}
	defer func() {
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(shut)
	}()
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// River Start is non-blocking (pinned v0.51.2: workers run
	// in a background goroutine); nil means started, never
	// terminated. Start synchronously so a startup failure
	// fails fast here instead of racing the server.
	if err := a.runner.Start(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "runner:", err)
		return exitFailure
	}
	// Bind before announcing: a failed bind must fail here,
	// never after a "serving on" claim.
	l, err := net.Listen("tcp", a.addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "server:", err)
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.runner.Stop(shut)
		return exitFailure
	}
	srvErr := make(chan error, 1)
	cert, key := cfg.TLSCert, cfg.TLSKey
	go func() {
		if cert != "" || key != "" {
			// Both or neither (httpbound refuses partial TLS).
			srvErr <- a.hb.ServeTLS(l, cert, key)
		} else {
			srvErr <- a.hb.Serve(l)
		}
	}()
	fmt.Fprintf(os.Stderr, "estimator-pro serving on %s (tls=%v)\n", l.Addr(), cert != "")
	select {
	case err := <-srvErr:
		// The server stopped on its own: drain workers, then
		// report honestly. http.ErrServerClosed here means an
		// internal Close, not a failure.
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.runner.Stop(shut)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "server:", err)
			return exitFailure
		}
		return exitOK
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Graceful order: stop accepting + drain HTTP first,
		// then drain workers; handles close via defer.
		_ = a.hb.Shutdown(shut)
		_ = a.runner.Stop(shut)
		return exitOK
	}
}
