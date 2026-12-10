package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// fileConfig is the 0600 JSON the Sprite carries (wake bearer +
// agent bootstrap — the ONLY secrets on the Sprite; nothing
// else on disk or in service env may hold credentials).
type fileConfig struct {
	WakeBearer     string `json:"wake_bearer"`
	AgentBootstrap string `json:"agent_bootstrap"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	logger := log.New(stdout, "sprite-wake: ", log.LstdFlags)
	fs := flag.NewFlagSet("sprite-wake", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bind := fs.String("bind", "0.0.0.0", "listen address (IP literal)")
	port := fs.Int("port", 8080, "listen port (the Service http-port)")
	configPath := fs.String("config", "", "0600 JSON config (wake_bearer + agent_bootstrap)")
	coreURL := fs.String("core-url", "", "Core agent-service base URL (https edge proxy, fixed)")
	tenant := fs.String("tenant", "", "fixed tenant to drain (caller cannot override)")
	agentBin := fs.String("agent-bin", "", "agent binary path (fixed)")
	modelScript := fs.String("model-script", "", "pinned model script JSON (fixed, digest-verified)")
	modelDigest := fs.String("model-script-sha256", "", "pinned model script hex digest (required)")
	bootstrapEnv := fs.String("bootstrap-env", "DISTANCE_AGENT_BOOTSTRAP", "child env name for the drain credential")
	claimedBy := fs.String("claimed-by", "sprite-wake", "claim attribution label")
	maxInflight := fs.Int("max-inflight", 2, "concurrent agent children cap")
	maxRun := fs.Duration("max-run", 15*time.Minute, "run cap (child killed past it)")
	taskExpire := fs.Duration("task-expire", 5*time.Minute, "Tasks hold TTL per heartbeat")
	heartbeat := fs.Duration("heartbeat", 60*time.Second, "hold refresh cadence (< expire)")
	tasksSocket := fs.String("tasks-socket", "/.sprite/api.sock", "Tasks API socket")
	shutdownWait := fs.Duration("shutdown-wait", 10*time.Second, "TERM grace before KILL")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	cfg, err := loadConfig(*configPath, *bind, *port, *coreURL, *tenant, *agentBin,
		*modelScript, *modelDigest, *bootstrapEnv, *claimedBy, *maxInflight,
		*maxRun, *taskExpire, *heartbeat, *tasksSocket, *shutdownWait)
	if err != nil {
		fmt.Fprintf(stderr, "sprite-wake: %v\n", err)
		return 1
	}
	tasks := NewTasksClient(cfg.TasksSocket)
	l := NewListener(cfg, tasks, logger)
	srv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port),
		Handler:           l.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		logger.Printf("listening (tenant fixed, agent %s)", cfg.AgentBin)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Printf("serve: %v", err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
	logger.Printf("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownWait+30*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	l.Shutdown(ctx)
	return 0
}

// loadConfig validates every startup input (fail closed — the
// listener never runs half-configured).
func loadConfig(configPath, bind string, port int, coreURL, tenant, agentBin,
	modelScript, modelDigest, bootstrapEnv, claimedBy string, maxInflight int,
	maxRun, taskExpire, heartbeat time.Duration, tasksSocket string,
	shutdownWait time.Duration) (Config, error) {
	var cfg Config
	if net.ParseIP(bind) == nil {
		return cfg, fmt.Errorf("bad --bind (IP literal required)")
	}
	if port < 1 || port > 65535 {
		return cfg, fmt.Errorf("bad --port %d", port)
	}
	u, err := url.Parse(coreURL)
	if err != nil {
		return cfg, fmt.Errorf("bad --core-url: %v", err)
	}
	if u.Scheme != "https" {
		return cfg, fmt.Errorf("--core-url must be https (the public edge proxy)")
	}
	if u.User != nil {
		return cfg, fmt.Errorf("--core-url userinfo refused")
	}
	switch strings.ToLower(u.Hostname()) {
	case "", "127.0.0.1", "::1", "localhost":
		return cfg, fmt.Errorf("--core-url must be the remote edge host (a Sprite cannot reach loopback Core)")
	}
	if tenant == "" {
		return cfg, fmt.Errorf("--tenant required")
	}
	fi, err := os.Stat(agentBin)
	if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
		return cfg, fmt.Errorf("agent binary not executable: %s", agentBin)
	}
	if modelScript == "" {
		return cfg, fmt.Errorf("--model-script required (no silent fallback)")
	}
	raw, err := os.ReadFile(modelScript)
	if err != nil {
		return cfg, fmt.Errorf("model script unreadable: %s", modelScript)
	}
	sum := sha256.Sum256(raw)
	if modelDigest == "" {
		return cfg, fmt.Errorf("--model-script-sha256 required (pinned digest, no silent fallback)")
	}
	if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(modelDigest)) {
		return cfg, fmt.Errorf("model script digest mismatch (want %s)", modelDigest)
	}
	if bootstrapEnv == "" || claimedBy == "" {
		return cfg, fmt.Errorf("--bootstrap-env and --claimed-by required")
	}
	// The bootstrap name becomes a literal `NAME=value` child
	// entry: it must be a safe identifier (a `=` or whitespace
	// would corrupt the join or smuggle extra entries).
	for i, c := range bootstrapEnv {
		if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (i == 0 || c < '0' || c > '9') {
			return cfg, fmt.Errorf("--bootstrap-env must be [A-Za-z_][A-Za-z0-9_]*")
		}
	}
	if maxInflight < 1 {
		return cfg, fmt.Errorf("--max-inflight must be >= 1")
	}
	if maxRun <= 0 || taskExpire <= 0 || heartbeat <= 0 {
		return cfg, fmt.Errorf("run/expire/heartbeat durations must be positive")
	}
	if heartbeat >= taskExpire {
		return cfg, fmt.Errorf("heartbeat (%v) must be < task-expire (%v)", heartbeat, taskExpire)
	}
	if taskExpire > time.Hour {
		return cfg, fmt.Errorf("task-expire exceeds the 1h task maximum")
	}
	fc, err := loadFileConfig(configPath)
	if err != nil {
		return cfg, err
	}
	cfg = Config{
		Bind: bind, Port: port, CoreURL: coreURL, Tenant: tenant,
		AgentBin: agentBin, ModelScript: modelScript,
		BootstrapEnv: bootstrapEnv, Bootstrap: fc.AgentBootstrap,
		WakeBearer: fc.WakeBearer, ClaimedBy: claimedBy,
		MaxInflight: maxInflight, MaxRun: maxRun,
		TaskExpire: taskExpire, Heartbeat: heartbeat,
		TasksSocket: tasksSocket, ShutdownWait: shutdownWait,
	}
	return cfg, nil
}

// loadFileConfig reads the 0600 secret file (group/other
// readability refuses — the bearer must not be world-visible).
func loadFileConfig(path string) (fileConfig, error) {
	var fc fileConfig
	if path == "" {
		return fc, fmt.Errorf("--config required")
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fc, fmt.Errorf("config unreadable: %s", path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fc, fmt.Errorf("config %s must not be group/other-readable (want 0600)", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fc, fmt.Errorf("config unreadable: %s", path)
	}
	if err := json.Unmarshal(raw, &fc); err != nil {
		return fc, fmt.Errorf("config malformed: %v", err)
	}
	if len(fc.WakeBearer) < 32 || len(fc.AgentBootstrap) < 32 {
		return fc, fmt.Errorf("config secrets too short (>= 32 chars each)")
	}
	return fc, nil
}
