// Command agent is the Role 2a agent process entrypoint: drain one
// run from Core over loopback HTTP, loop it to done/stopped/
// fenced/error, print the report, exit.
//
// Launch contract (supervisor-owned; serve --role agent launches
// this instead of local.Server for the agent role — wired in P5
// remediation R3):
//
//		agent --core-url http://127.0.0.1:PORT --tenant tn --bootstrap-env AGENT_BOOTSTRAP
//		      [--claimed-by NAME] [--model-script PATH] [--transcript ref=text ...]
//		      [--max-turns N] [--max-tools N] [--max-tokens N] [--max-wall DUR]
//		      [--model-timeout DUR] [--max-retries N] [--retry-base DUR] [--heartbeat DUR]
//
//	  - Loopback Core only (anything else refuses); bootstrap token
//	    arrives via the NAMED env var (never a flag — flags leak via
//	    ps); claim tokens live in memory only.
//	  - Model: scripted fake from --model-script (dev/eval/drills) or
//	    the keyless Connector stub by default (refuses live use;
//	    live legs are OWNER ACTION after G3b).
//	  - One-shot per invocation: drain ONE run, loop it, report,
//	    exit. Redrain policy (backoff, caps, poison handling) is
//	    supervisor-owned.
//	  - Stdout carries the report JSON (all outcomes except config
//	    failures); stderr carries one human line. Exit codes:
//	    0 done/stopped/no_work, 1 error (incl. config), 2 fenced.
//	  - No DSN flag/pool/env anywhere; no database handles (pinned
//	    by the go-list deps test); no file writes (pinned by source
//	    scan); the script/transcript inputs are reads only.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/client"
	"github.com/PithomLabs/miniapps/distance/agent/model"
	"github.com/PithomLabs/miniapps/distance/agent/turn"
)

func main() {
	// Graceful shutdown (supervisor SIGTERM/SIGINT): cancel the run
	// ctx — the loop stops cleanly (ReasonCanceled, no finish) so
	// reclaim resumes after restart. Linux-first (syscall.SIGTERM);
	// kill -9 stays safe regardless via replay.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// run executes one agent invocation (ctx/args/env/streams injected:
// fully testable without subprocesses).
func run(ctx context.Context, args []string, env func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	coreURL := fs.String("core-url", "", "Core agent-service base URL (loopback http, or https edge proxy)")
	tenant := fs.String("tenant", "", "tenant to drain")
	bootstrapEnv := fs.String("bootstrap-env", "", "NAME of the env var holding the drain credential")
	claimedBy := fs.String("claimed-by", "agent", "claim attribution label")
	modelScript := fs.String("model-script", "", "model script JSON path (dev/eval/drills; default: connector stub)")
	modelRef := fs.String("model-ref", "agent-p5", "model provenance label")
	var transcripts transcriptsFlag
	fs.Var(&transcripts, "transcript", "supplied transcript ref=text (repeatable)")
	maxTurns := fs.Int("max-turns", 10, "max checkpointed turns")
	maxTools := fs.Int("max-tools", 40, "max tool executions")
	maxTokens := fs.Int64("max-tokens", 200000, "claimed-token circuit breaker")
	maxWall := fs.Duration("max-wall", 10*time.Minute, "max run wall time")
	modelTimeout := fs.Duration("model-timeout", 2*time.Minute, "per model call timeout")
	maxRetries := fs.Int("max-retries", 3, "transient retries per call")
	retryBase := fs.Duration("retry-base", 200*time.Millisecond, "retry backoff base")
	heartbeat := fs.Duration("heartbeat", 0, "claim renewal cadence (0 = TTL/4 clamped)")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "agent: flags: %v\n", err)
		return 1
	}
	if *coreURL == "" || *tenant == "" || *bootstrapEnv == "" {
		fmt.Fprintln(stderr, "agent: --core-url, --tenant, and --bootstrap-env are required")
		return 1
	}
	bootstrap := env(*bootstrapEnv)
	if bootstrap == "" {
		fmt.Fprintf(stderr, "agent: env %s is empty or unset\n", *bootstrapEnv)
		return 1
	}
	provider, err := buildProvider(*modelScript, *modelRef)
	if err != nil {
		fmt.Fprintf(stderr, "agent: model: %v\n", err)
		return 1
	}
	cli, err := coreClient(*coreURL, bootstrap)
	if err != nil {
		fmt.Fprintf(stderr, "agent: core: %v\n", err)
		return 1
	}
	loop, err := turn.New(turn.Config{
		Client: cli, Model: provider, Tenant: *tenant, ClaimedBy: *claimedBy,
		ModelRef: *modelRef, Transcripts: map[string]string(transcripts),
		Limits: turn.Limits{
			MaxTurns: *maxTurns, MaxToolCalls: *maxTools, MaxTokens: *maxTokens,
			MaxWallTime: *maxWall, ModelTimeout: *modelTimeout,
			MaxRetries: *maxRetries, RetryBaseDelay: *retryBase,
		},
		HeartbeatInterval: *heartbeat,
	})
	if err != nil {
		fmt.Fprintf(stderr, "agent: config: %v\n", err)
		return 1
	}
	rep, rerr := loop.Run(ctx)
	raw, _ := json.Marshal(rep)
	fmt.Fprintln(stdout, string(raw))
	fmt.Fprintf(stderr, "agent: run=%s outcome=%s reason=%s finished=%v turns=%d tools=%d models=%d\n",
		rep.RunID, rep.Outcome, rep.Reason, rep.Finished, rep.Turns, rep.ToolCalls, rep.ModelCalls)
	switch {
	case rerr == nil && rep.Outcome == turn.OutcomeFenced:
		return 2
	case rerr != nil:
		fmt.Fprintf(stderr, "agent: error: %v\n", rerr)
		return 1
	default:
		return 0
	}
}

// transcriptsFlag collects repeatable ref=text pairs.
type transcriptsFlag map[string]string

// coreClient selects the Core constructor by URL scheme: https
// takes the remote edge client (Sprite → UI proxy), anything
// else takes the loopback client (each fails closed on misuse).
func coreClient(raw, bootstrap string) (*client.Client, error) {
	if strings.HasPrefix(strings.ToLower(raw), "https://") {
		return client.NewRemote(raw, bootstrap, 30*time.Second)
	}
	return client.New(raw, bootstrap, 30*time.Second)
}

func (t *transcriptsFlag) String() string { return fmt.Sprint(map[string]string(*t)) }

func (t *transcriptsFlag) Set(s string) error {
	ref, text, ok := strings.Cut(s, "=")
	if !ok || ref == "" {
		return fmt.Errorf("want ref=text, got %q", s)
	}
	if *t == nil {
		*t = transcriptsFlag{}
	}
	(*t)[ref] = text
	return nil
}

// buildProvider wires the model: scripted fake from a JSON script
// file (shared model.ParseScriptJSON schema), or the keyless
// Connector stub by default (refuses live).
func buildProvider(scriptPath, modelRef string) (model.Provider, error) {
	if scriptPath == "" {
		return model.NewConnector("fly-connector", modelRef, model.Verification{}), nil
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, err
	}
	turns, err := model.ParseScriptJSON(raw)
	if err != nil {
		return nil, err
	}
	return model.NewFake(turns, modelRef), nil
}
