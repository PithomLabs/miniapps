package fx

// Sealed provider transport (v3 §11.2, B1 scope): relative paths,
// no caller credential headers, no redirects, bounded bodies,
// caller-supplied HTTP client (TLS policy rides the client).
// Credential INJECTION from tenant bindings is AP1-B scope
// (B1 NON-claim: the demo provider is unauthenticated) — the
// header blocklist below already refuses caller-supplied secrets,
// so no adapter can smuggle credentials through this transport.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	sdk "github.com/PithomLabs/miniapp-studio/sdk"
)

// Conn is the engine-constructed, tenant-bound provider transport.
type Conn struct {
	client  *http.Client
	origin  *url.URL
	maxBody int64
}

var _ sdk.Connection = (*Conn)(nil)

// NewConn builds a transport pinned to origin (absolute https URL,
// or http ONLY for loopback test/demo origins). client must carry
// a positive Timeout (fail-closed: unbounded provider calls do
// not exist). maxBody bounds request+response bodies.
func NewConn(client *http.Client, origin string, maxBody int64) (*Conn, error) {
	if client == nil {
		return nil, fmt.Errorf("fx: connection needs an HTTP client")
	}
	if client.Timeout <= 0 {
		return nil, fmt.Errorf("fx: connection client needs a positive Timeout")
	}
	if maxBody <= 0 {
		return nil, fmt.Errorf("fx: connection needs a positive body bound")
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("fx: origin must be absolute URL: %q", origin)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		return nil, fmt.Errorf("fx: non-TLS origin only for loopback (test/demo): %q", origin)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("fx: origin scheme must be http(s): %q", origin)
	}
	// No redirects, ever (a redirect could escape the pinned origin).
	redir := *client
	redir.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return fmt.Errorf("fx: redirects rejected (origin pinned)")
	}
	return &Conn{client: &redir, origin: u, maxBody: maxBody}, nil
}

func isLoopback(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (c *Conn) privateConnection() {}

// Blocked caller headers (case-insensitive): any credential or
// session material. Engine-injected auth (AP1-B) bypasses this
// check by construction (it never flows through ProviderRequest).
var blockedHeaders = []string{
	"authorization", "proxy-authorization", "proxy-authenticate",
	"cookie", "set-cookie", "x-api-key",
}

var allowedMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true,
	http.MethodPatch: true, http.MethodDelete: true, http.MethodHead: true,
}

// Do issues one constrained provider call.
func (c *Conn) Do(ctxAny any, req sdk.ProviderRequest) (sdk.ProviderResponse, error) {
	var zero sdk.ProviderResponse
	ctx, ok := ctxAny.(context.Context)
	if !ok || ctx == nil {
		return zero, fmt.Errorf("fx: connection requires a context.Context")
	}
	if !allowedMethods[req.Method] {
		return zero, fmt.Errorf("fx: method %q rejected", req.Method)
	}
	if req.Path == "" || strings.ContainsRune(req.Path, 0) {
		return zero, fmt.Errorf("fx: path %q rejected", req.Path)
	}
	if strings.Contains(req.Path, "://") || strings.HasPrefix(req.Path, "//") {
		return zero, fmt.Errorf("fx: absolute path %q rejected (relative only)", req.Path)
	}
	// Same-origin + stay-within-base-path: join onto the origin
	// path and require the result to remain under it (a base path
	// may carry tenant scope — escaping it would be a tenant
	// escape; with a host-only origin the check is vacuous but
	// still enforced for uniformity).
	joined := path.Join("/", c.origin.Path, req.Path)
	base := strings.TrimSuffix(path.Join("/", c.origin.Path), "/")
	if joined != base && !strings.HasPrefix(joined, base+"/") {
		return zero, fmt.Errorf("fx: path %q escapes the pinned base", req.Path)
	}
	for h := range req.Header {
		lh := strings.ToLower(h)
		for _, b := range blockedHeaders {
			if lh == b {
				return zero, fmt.Errorf("fx: caller header %q rejected (credential material)", h)
			}
		}
	}
	if int64(len(req.Body)) > c.maxBody {
		return zero, fmt.Errorf("fx: request body %d bytes exceeds bound %d", len(req.Body), c.maxBody)
	}
	u := *c.origin
	u.Path = joined
	q := u.Query()
	for k, v := range req.Query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	hreq, err := http.NewRequestWithContext(ctx, req.Method, u.String(), bytes.NewReader(req.Body))
	if err != nil {
		return zero, err
	}
	for k, v := range req.Header {
		hreq.Header.Set(k, v)
	}
	resp, err := c.client.Do(hreq)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return zero, err
	}
	if int64(len(body)) > c.maxBody {
		return zero, fmt.Errorf("fx: response body exceeds bound %d", c.maxBody)
	}
	out := sdk.ProviderResponse{StatusCode: resp.StatusCode, Header: map[string]string{}, Body: body}
	for k, vs := range resp.Header {
		if len(vs) > 0 {
			out.Header[k] = vs[0]
		}
	}
	return out, nil
}
