package wake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/worker"
)

// RemoteSprite wakes a Sprite-hosted agent over HTTPS (hosted
// edge): POSTs one authenticated wake per call to the Sprite's
// narrow listener. The local Sidecar is unchanged and stays the
// development path; RemoteSprite is selected only when the
// hosted wake configuration is explicitly present (serve).
// Wake failures return errors — dispatch marks the attempt
// wake-failed and River retries (same as Sidecar).
type RemoteSprite struct {
	wakeURL string
	bearer  string
	http    *http.Client
}

// Compile-time seam conformance.
var _ worker.Waker = (*RemoteSprite)(nil)

// RemoteConfig wires one RemoteSprite. WakeURL is the Sprite
// listener origin (https, public URL — Sprite URLs are Internet
// endpoints, never loopback/private); Bearer is the per-demo
// wake token (compared server-side in constant time).
type RemoteConfig struct {
	WakeURL string
	Bearer  string
	Timeout time.Duration
}

// NewRemote validates config and builds the waker (no I/O yet).
func NewRemote(cfg RemoteConfig) (*RemoteSprite, error) {
	if cfg.Bearer == "" {
		return nil, fmt.Errorf("wake: sprite bearer required")
	}
	u, err := url.Parse(cfg.WakeURL)
	if err != nil {
		return nil, fmt.Errorf("wake: bad sprite URL: %v", err)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("wake: sprite URL must be https")
	}
	if u.User != nil {
		return nil, fmt.Errorf("wake: sprite URL userinfo refused")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil, fmt.Errorf("wake: sprite URL host required")
	}
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return nil, fmt.Errorf("wake: sprite URL must be remote (loopback takes Sidecar)")
	}
	to := cfg.Timeout
	if to <= 0 {
		to = 60 * time.Second // cold wake + service start backstop
	}
	httpCli := &http.Client{
		Timeout: to,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return fmt.Errorf("wake: redirects refused")
		},
	}
	return &RemoteSprite{
		wakeURL: strings.TrimSuffix(cfg.WakeURL, "/") + "/wake",
		bearer:  cfg.Bearer,
		http:    httpCli,
	}, nil
}

// wakeBody is the listener's wake request (fixed shape — the
// listener accepts no tenant/binary/script from the caller; the
// tenant here is informational routing only).
type wakeBody struct {
	Tenant string `json:"tenant"`
	RunID  string `json:"run_id"`
}

// Wake implements worker.Waker (one authenticated POST; the
// listener owns execution — this call only requests it).
func (r *RemoteSprite) Wake(ctx context.Context, tenant, runID string) error {
	raw, err := json.Marshal(wakeBody{Tenant: tenant, RunID: runID})
	if err != nil {
		return fmt.Errorf("wake: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", r.wakeURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("wake: request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.bearer)
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := r.http.Do(req)
	if err != nil {
		// Attempt outcome logging (no secrets — ids + outcome +
		// latency): a silent first-attempt transient plus the
		// middleware's own-lease snooze once parked a dispatch
		// for the full 10m lease with zero visibility (WP6).
		fmt.Fprintf(os.Stderr, "wake: tenant=%s run=%s unreachable=%v latency=%s\n",
			tenant, runID, err, time.Since(start).Round(time.Millisecond))
		return fmt.Errorf("wake: sprite unreachable: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	fmt.Fprintf(os.Stderr, "wake: tenant=%s run=%s status=%s latency=%s\n",
		tenant, runID, resp.Status, time.Since(start).Round(time.Millisecond))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("wake: sprite refused: %s", resp.Status)
	}
	return nil
}
