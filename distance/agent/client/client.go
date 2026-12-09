package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Typed client failures (the turn loop keys on these; Core's own
// error code/message ride along as detail, never as control flow).
var (
	// ErrNoWork: drain found no eligible run (normal idle, not a
	// failure — the supervisor backs off and drains again).
	ErrNoWork = errors.New("client: no work")
	// ErrUnauthorized: credential missing/malformed/wrong
	// (bootstrap misconfiguration, or an agent bug — never retry
	// blindly; the loop surfaces this to the supervisor).
	ErrUnauthorized = errors.New("client: unauthorized")
	// ErrFenced: claim dead, generation stale, or conversation
	// inactive (the agent MUST stop this run immediately).
	ErrFenced = errors.New("client: fenced")
	// ErrNotFound: unknown run/tool-call/message (stale reference —
	// terminal for this call).
	ErrNotFound = errors.New("client: not found")
	// ErrConflict: envelope/content/state conflict (terminal for
	// this call; the recorded truth stands).
	ErrConflict = errors.New("client: conflict")
	// ErrBadRequest: malformed request or failed validation
	// (agent bug or model garbage — terminal for this call).
	ErrBadRequest = errors.New("client: bad request")
	// ErrUnavailable: Core 5xx, transport failure, or client
	// timeout (retryable with backoff; ctx errors are NOT mapped
	// here — they pass through verbatim and are final).
	ErrUnavailable = errors.New("client: Core unavailable")
	// ErrMalformedResponse: Core's response is unparseable or
	// misses required fields (fail closed, never assume success).
	ErrMalformedResponse = errors.New("client: malformed Core response")
)

// coreError is Core's wire error body (code + hint).
type coreError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Client talks to one Core agent-service over loopback HTTP.
type Client struct {
	base      *url.URL
	http      *http.Client
	bootstrap string
}

// New builds a client for a loopback Core URL (http + 127.0.0.1 /
// ::1 / localhost only — anything else refuses: the agent must
// never be pointed at a remote Core). Bootstrap is the drain
// credential (in memory only; the entrypoint loads it from a
// supervisor-provided env var, never a flag). Timeout bounds every
// call (0 = 30s default).
func New(baseURL, bootstrap string, timeout time.Duration) (*Client, error) {
	if bootstrap == "" {
		return nil, fmt.Errorf("%w: bootstrap credential required", ErrUnauthorized)
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if u.Scheme != "http" {
		return nil, fmt.Errorf("%w: scheme must be http (loopback)", ErrBadRequest)
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "::1", "localhost":
	default:
		return nil, fmt.Errorf("%w: %q is not loopback", ErrBadRequest, u.Host)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{base: u, http: &http.Client{Timeout: timeout}, bootstrap: bootstrap}, nil
}

// do sends one request (POST with a JSON body, or GET with a nil
// body) and maps the response: 2xx decodes into out (nil out skips
// decode), anything else becomes a typed error carrying Core's
// code/message detail.
func (c *Client) do(ctx context.Context, method, path, bearer string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%w: encode: %v", ErrBadRequest, err)
		}
		rdr = bytes.NewReader(raw)
	}
	u := *c.base
	p, q, _ := strings.Cut(path, "?")
	u.Path = strings.TrimSuffix(c.base.Path, "/") + p
	u.RawQuery = q
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rdr)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := c.http.Do(req)
	if err != nil {
		// The CALLER's ctx decides finality (errors.Is on the
		// returned error cannot: the client's own timeout also
		// matches DeadlineExceeded, and that one is retryable).
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("%w: read: %v", ErrUnavailable, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return statusErr(resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrMalformedResponse, path, err)
	}
	return nil
}

// statusErr maps a non-2xx status + Core error body to a typed error.
func statusErr(status int, raw []byte) error {
	var ce coreError
	_ = json.Unmarshal(raw, &ce)
	detail := ce.Error.Code
	if ce.Error.Message != "" {
		detail += ": " + ce.Error.Message
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", ErrUnauthorized, detail)
	case http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrFenced, detail)
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, detail)
	case http.StatusConflict:
		return fmt.Errorf("%w: %s", ErrConflict, detail)
	case http.StatusBadRequest:
		return fmt.Errorf("%w: %s", ErrBadRequest, detail)
	default:
		return fmt.Errorf("%w: status %d: %s", ErrUnavailable, status, detail)
	}
}

// runPath escapes tenant/run into a run-scoped endpoint path.
func runPath(tenant, run, suffix string) string {
	return "/v1/t/" + url.PathEscape(tenant) + "/runs/" + url.PathEscape(run) + suffix
}
