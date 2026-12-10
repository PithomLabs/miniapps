package wake

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"github.com/PithomLabs/miniapps/distance/core/worker"
)

// Sidecar wakes by spawning one agent process per call (P5 launch
// contract: drain one run, loop it, report, exit). One wake = one
// process; concurrent wakes converge through Core claim epochs (a
// loser drains no_work and exits 0). Processes are reaped (Wait)
// and die with the caller's ctx (wake timeout).
type Sidecar struct {
	bin          string
	coreURL      string
	bootstrapEnv string
	modelScript  string
	log          io.Writer
}

// Compile-time seam conformance.
var _ worker.Waker = (*Sidecar)(nil)

// Manual is the no-binary waker: dispatch still marks runs running
// (a manually launched agent drains them — the P5 model), but no
// wake fires. Serve selects it only when no agent binary resolves,
// with a loud startup line; the demo sets the binary explicitly.
type Manual struct{}

// Compile-time seam conformance.
var _ worker.Waker = (*Manual)(nil)

// Wake implements worker.Waker (records nothing — there is no
// sidecar to wake; runs wait for an explicit agent invocation).
func (Manual) Wake(_ context.Context, _, _ string) error { return nil }

// Config wires one Sidecar. Bin is the agent binary (resolved by
// the launcher); CoreURL is this Core's loopback URL (validated
// eagerly — a misconfigured wake fails at boot, not per-wake);
// BootstrapEnv names the inherited drain-credential var; ModelScript
// is optional (empty = the agent's default connector stub, which
// refuses live use); Log sinks agent output (serve passes stderr).
type Config struct {
	Bin          string
	CoreURL      string
	BootstrapEnv string
	ModelScript  string
	Log          io.Writer
}

// New validates config and builds the waker (no processes yet).
func New(cfg Config) (*Sidecar, error) {
	if cfg.Bin == "" {
		return nil, fmt.Errorf("wake: agent binary required")
	}
	fi, err := os.Stat(cfg.Bin)
	if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("wake: agent binary not executable: %s", cfg.Bin)
	}
	if err := checkLoopbackURL(cfg.CoreURL); err != nil {
		return nil, err
	}
	if cfg.BootstrapEnv == "" {
		return nil, fmt.Errorf("wake: bootstrap env name required")
	}
	if cfg.ModelScript != "" {
		if fi, err := os.Stat(cfg.ModelScript); err != nil || fi.IsDir() {
			return nil, fmt.Errorf("wake: model script unreadable: %s", cfg.ModelScript)
		}
	}
	log := cfg.Log
	if log == nil {
		log = io.Discard
	}
	return &Sidecar{
		bin: cfg.Bin, coreURL: cfg.CoreURL,
		bootstrapEnv: cfg.BootstrapEnv, modelScript: cfg.ModelScript,
		log: log,
	}, nil
}

// checkLoopbackURL mirrors the agent's own Core-URL rule (http +
// loopback host) so a bad wake target fails at construction.
func checkLoopbackURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("wake: core URL: %v", err)
	}
	if u.Scheme != "http" {
		return fmt.Errorf("wake: core URL scheme must be http (loopback)")
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "::1", "localhost":
	default:
		return fmt.Errorf("wake: core URL %q is not loopback", u.Host)
	}
	return nil
}

// Wake spawns one agent invocation for tenant (runID selects
// nothing — drain picks the work; it rides along for errors).
// Exit mapping: 0 (done/stopped/no_work) and 2 (fenced — another
// agent won) are successful wakes; 1 is a wake failure (River
// retries); ctx death kills the child and returns the ctx error.
// Agent output streams to the configured log (never parsed here).
func (s *Sidecar) Wake(ctx context.Context, tenant, runID string) error {
	args := []string{"--core-url", s.coreURL, "--tenant", tenant,
		"--bootstrap-env", s.bootstrapEnv}
	if s.modelScript != "" {
		args = append(args, "--model-script", s.modelScript)
	}
	cmd := exec.CommandContext(ctx, s.bin, args...)
	cmd.Stdout, cmd.Stderr = s.log, s.log
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("wake: run %s: start: %w", runID, err)
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("wake: run %s: %w", runID, ctx.Err())
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 2 {
			return nil // fenced: wake delivered, fencing decided.
		}
		return fmt.Errorf("wake: run %s: %w", runID, err)
	}
	return nil
}
