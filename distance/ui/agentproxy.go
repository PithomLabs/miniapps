package ui

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Agent proxy (hosted edge): relays the P5 Agent API through the
// public UI listener so the Sprite-side agent can call Core
// without a public Core port. The proxy is structural only — it
// allowlists exact path shapes + methods, forwards the Agent's
// Authorization verbatim, and lets Core enforce all auth. It
// never injects the UI service token, never interprets payloads,
// and never touches the database (role-guard: UI is HTTP-only).

// agentProxyPrefix is the public mount point (Sprite agents call
// https://<app>.fly.dev/_agent/...; the prefix strips before the
// Core loopback forward).
const agentProxyPrefix = "/_agent"

// agentProxyBodyLimit bounds proxied bodies both ways (matches
// the agent client's own 8MB read limit).
const agentProxyBodyLimit = 8 << 20

// agentRoute is one allowlisted (method, path-shape) pair. Path
// shapes use {t} and {r} for the tenant/run segments (single,
// non-empty, dot-free after unescaping).
type agentRoute struct {
	method string
	segs   []string
}

// agentAllowlist is the complete P5 Agent API surface (agentapi
// Routes, frozen wire — any drift fails closed below).
var agentAllowlist = []agentRoute{
	{"POST", []string{"v1", "drain"}},
	{"GET", []string{"v1", "t", "{t}", "runs", "{r}", "context"}},
	{"GET", []string{"v1", "t", "{t}", "runs", "{r}", "availability"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "turns"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "tool-results"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "events"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "progress"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "heartbeat"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "proposals"}},
	{"POST", []string{"v1", "t", "{t}", "runs", "{r}", "finish"}},
}

// agentProxyTarget validates method+path against the allowlist
// and returns the Core-bound path (prefix stripped) or "".
// Segments arrive via r.URL.EscapedPath split on "/" — a %2F
// inside a segment never splits (no traversal smuggling). Every
// segment must ALSO unescape cleanly to a dot-free, slash-free,
// non-empty value (encoded /./.. climbing fails closed even
// though Core's own mux would reject it too — belt and belt).
func agentProxyTarget(method, escPath string) string {
	rest, ok := strings.CutPrefix(escPath, agentProxyPrefix+"/")
	if !ok || rest == "" {
		return ""
	}
	segs := strings.Split(rest, "/")
	for _, s := range segs {
		dec, err := url.PathUnescape(s)
		if err != nil || dec == "" || dec == "." || dec == ".." || strings.Contains(dec, "/") {
			return ""
		}
	}
route:
	for _, rt := range agentAllowlist {
		if rt.method != method || len(rt.segs) != len(segs) {
			continue
		}
		for i, want := range rt.segs {
			if strings.HasPrefix(want, "{") {
				continue // tenant/run slot (validated above)
			}
			if segs[i] != want {
				continue route
			}
		}
		return "/" + rest
	}
	return ""
}

// handleAgentProxy relays one allowlisted Agent call to Core.
func (s *Server) handleAgentProxy(w http.ResponseWriter, r *http.Request) {
	target := agentProxyTarget(r.Method, r.URL.EscapedPath())
	if target == "" {
		http.NotFound(w, r)
		return
	}
	url := s.core.base + target
	if r.URL.RawQuery != "" {
		url += "?" + r.URL.RawQuery
	}
	var body io.Reader = http.NoBody
	if r.Body != nil {
		body = io.LimitReader(r.Body, agentProxyBodyLimit)
	}
	fwd, err := http.NewRequestWithContext(r.Context(), r.Method, url, body)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	// The Agent's credential passes through verbatim; the UI
	// service token is NEVER attached here (Core authenticates
	// the agent bootstrap itself).
	if auth := r.Header.Get("Authorization"); auth != "" {
		fwd.Header.Set("Authorization", auth)
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		fwd.Header.Set("Content-Type", ct)
	}
	// No redirect following (Core never redirects; a redirect
	// fails closed as 502 — relaying Location would leak the
	// Core loopback origin).
	cli := *s.core.http
	cli.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return fmt.Errorf("ui: agent proxy refuses redirects")
	}
	// cli keeps the configured ClientTimeout (agent calls are
	// quick RPCs — no streaming on this surface).
	resp, err := cli.Do(fwd)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, agentProxyBodyLimit))
}
