package ui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// allowlist table: every P5 route shape passes; everything else 404s.
func TestAgentProxyAllowlist(t *testing.T) {
	ok := [][2]string{
		{"POST", "/_agent/v1/drain"},
		{"GET", "/_agent/v1/t/acme/runs/r1/context"},
		{"GET", "/_agent/v1/t/acme/runs/r1/availability"},
		{"POST", "/_agent/v1/t/acme/runs/r1/turns"},
		{"POST", "/_agent/v1/t/acme/runs/r1/tool-results"},
		{"POST", "/_agent/v1/t/acme/runs/r1/events"},
		{"POST", "/_agent/v1/t/acme/runs/r1/progress"},
		{"POST", "/_agent/v1/t/acme/runs/r1/heartbeat"},
		{"POST", "/_agent/v1/t/acme/runs/r1/proposals"},
		{"POST", "/_agent/v1/t/acme/runs/r1/finish"},
	}
	for _, m := range ok {
		if got := agentProxyTarget(m[0], m[1]); got == "" {
			t.Errorf("allowlisted route refused: %s %s", m[0], m[1])
		}
	}
	bad := [][2]string{
		{"GET", "/_agent/v1/drain"},               // wrong method
		{"POST", "/_agent/v1/t/a/runs/r/context"}, // wrong method
		{"PUT", "/_agent/v1/drain"},               // no PUT anywhere
		{"DELETE", "/_agent/v1/drain"},
		{"GET", "/_agent/"},                        // bare prefix
		{"GET", "/_agent"},                         // no trailing path
		{"POST", "/_agent/v1/drain/extra"},         // suffix smuggling
		{"POST", "/_agent/v1"},                     // truncation
		{"GET", "/_agent/v1/t//runs/r/context"},    // empty tenant
		{"GET", "/_agent/v1/t/./runs/r/context"},   // dot tenant
		{"GET", "/_agent/v1/t/../runs/r/context"},  // dotdot tenant
		{"GET", "/_agent/v1/t/a/runs//context"},    // empty run
		{"GET", "/_agent/v1/t/a/runs/../context"},  // dotdot run
		{"GET", "/_agent/v1/t/a/runs/r/../finish"}, // mid-path dotdot
		{"POST", "/_agent/v1/t/a/runs/r/admin"},    // unknown leaf
		{"GET", "/_agent/v1/ui/conversation"},      // UI API, not agent API
		{"POST", "/_agent/v1/demo/request.create"}, // demo API, not agent API
		{"GET", "/_agent/healthz"},                 // health is not proxied
		{"POST", "/v1/drain"},                      // missing prefix
	}
	for _, m := range bad {
		if got := agentProxyTarget(m[0], m[1]); got != "" {
			t.Errorf("non-allowlisted route passed: %s %s -> %s", m[0], m[1], got)
		}
	}
}

// Encoded traversal fails closed: a segment unescaping to . / ..
// or carrying a slash refuses; obfuscated literals match nothing.
func TestAgentProxyEncodedTraversal(t *testing.T) {
	for _, m := range [][2]string{
		{"GET", "/_agent/v1/t/%2e/runs/r/context"},
		{"GET", "/_agent/v1/t/%2e%2e/runs/r/context"},
		{"GET", "/_agent/v1/t/a%2fb/runs/r/context"},
		{"GET", "/_agent/%2e%2e/v1/drain"},
		{"POST", "/_agent/v1%2fdrain"},
		{"POST", "/_agent/%76%31/drain"},
		{"GET", "/_agent/v1/t/%zz/runs/r/context"},
	} {
		if got := agentProxyTarget(m[0], m[1]); got != "" {
			t.Errorf("encoded traversal passed: %s %s -> %s", m[0], m[1], got)
		}
	}
	// A tenant literally named "a.." is weird but not traversal
	// (Core refuses the unknown tenant — its auth boundary).
	if got := agentProxyTarget("GET", "/_agent/v1/t/a%2e%2e/runs/r/context"); got == "" {
		t.Error("non-dot escaped tenant refused (over-strict)")
	}
}

// Live relay: Authorization preserved, service token never
// injected, method/path/query/body/status round-trip.
func TestAgentProxyRelay(t *testing.T) {
	var gotAuth, gotCT, gotQuery, gotBody string
	var gotMethod, gotPath string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotCT = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"fenced"}}`))
	}))
	defer core.Close()
	srv, err := New(Config{
		CoreBase: core.URL, ServiceToken: "SERVICE-TOKEN-should-never-forward-000",
		SessionSecret: bytes32(t), ClientTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/_agent/v1/t/acme/runs/r1/proposals?dry=1",
		strings.NewReader(`{"proposal":"x"}`))
	req.Header.Set("Authorization", "Bearer synthetic-agent-test-value")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status: %d (want 409 passthrough)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "fenced") {
		t.Fatalf("body not relayed: %q", rec.Body.String())
	}
	if gotMethod != "POST" || gotPath != "/v1/t/acme/runs/r1/proposals" || gotQuery != "dry=1" {
		t.Fatalf("request line mangled: %s %s?%s", gotMethod, gotPath, gotQuery)
	}
	if gotAuth != "Bearer synthetic-agent-test-value" {
		t.Fatalf("Authorization mangled: %q", gotAuth)
	}
	if strings.Contains(gotAuth, "SERVICE-TOKEN") {
		t.Fatal("service token leaked into agent request")
	}
	if gotCT != "application/json" || gotBody != `{"proposal":"x"}` {
		t.Fatalf("body/content-type mangled: %q %q", gotCT, gotBody)
	}
}

// Core redirects never chase: exactly one Core hit, fail-closed
// 502 (relaying Location would leak the Core loopback origin).
func TestAgentProxyNoChase(t *testing.T) {
	hits := 0
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "http://evil.invalid/", http.StatusFound)
	}))
	defer core.Close()
	srv, err := New(Config{
		CoreBase: core.URL, ServiceToken: "SERVICE-TOKEN-00000000000000000000000",
		SessionSecret: bytes32(t), ClientTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/_agent/v1/drain", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer synthetic-agent-test-value")
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || hits != 1 {
		t.Fatalf("code=%d hits=%d (want 502/1)", rec.Code, hits)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("Location leaked: %q", loc)
	}
}

// Non-allowlisted paths 404 without touching Core.
func TestAgentProxyUnknownMissesCore(t *testing.T) {
	hits := 0
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
	}))
	defer core.Close()
	srv, err := New(Config{
		CoreBase: core.URL, ServiceToken: "SERVICE-TOKEN-00000000000000000000000",
		SessionSecret: bytes32(t), ClientTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/_agent/v1/ui/conversation", nil)
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || hits != 0 {
		t.Fatalf("code=%d coreHits=%d (want 404/0)", rec.Code, hits)
	}
}

func bytes32(t *testing.T) []byte {
	t.Helper()
	return []byte("0123456789abcdef0123456789abcdef")
}
