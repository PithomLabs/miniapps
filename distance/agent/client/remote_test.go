package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// NewRemote validation: https remote only, no userinfo, no
// loopback (that takes New), credential required.
func TestNewRemoteValidation(t *testing.T) {
	ok, err := NewRemote("https://demo-123.fly.dev/_agent", "boot-1", 0)
	if err != nil || ok == nil {
		t.Fatalf("valid remote refused: %v", err)
	}
	bad := map[string]string{
		"http://demo-123.fly.dev/_agent":           "remote http",
		"https://u:" + "p@demo-123.fly.dev/_agent": "userinfo",
		"https://user@demo-123.fly.dev/":           "bare userinfo",
		"https://127.0.0.1:8082/":                  "loopback v4",
		"http://127.0.0.1:8082/":                   "loopback v4 http",
		"https://localhost:8082/":                  "loopback name",
		"https://[::1]:8082/":                      "loopback v6",
		"https://":                                 "empty host",
		"://bad":                                   "malformed",
		"":                                         "empty",
	}
	for raw, why := range bad {
		if _, err := NewRemote(raw, "boot-1", 0); err == nil {
			t.Errorf("accepted %s (%s)", raw, why)
		}
	}
	if _, err := NewRemote("https://demo-123.fly.dev/_agent", "", 0); err == nil {
		t.Error("accepted empty bootstrap")
	}
	// Loopback constructor still refuses remote (each fails
	// closed on the other's input).
	if _, err := New("https://demo-123.fly.dev/_agent", "boot-1", 0); err == nil {
		t.Error("New accepted a remote URL")
	}
	if _, err := New("http://demo-123.fly.dev/", "boot-1", 0); err == nil {
		t.Error("New accepted a remote host")
	}
}

// Redirects refuse AND the bearer never reaches the target:
// the client errors without a second request.
func TestNewRemoteRedirectRefused(t *testing.T) {
	var secondHits int
	var secondAuth string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHits++
		secondAuth = r.Header.Get("Authorization")
	}))
	defer target.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/drain", http.StatusFound)
	}))
	defer first.Close()
	// Swap the validated base for loopback servers (validation
	// is pinned above; here only redirect behavior is under test).
	c, err := NewRemote("https://edge.invalid/_agent", "boot-value-1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.base.Scheme = "http"
	c.base.Host = strings.TrimPrefix(first.URL, "http://")
	c.base.Path = ""
	err = c.do(t.Context(), "POST", "/v1/drain", "boot-value-1", map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "redirects refused") {
		t.Fatalf("redirect not refused: %v", err)
	}
	if secondHits != 0 || secondAuth != "" {
		t.Fatalf("bearer forwarded on redirect: hits=%d auth=%q", secondHits, secondAuth)
	}
}

// Remote base path joins (/_agent prefix + API path).
func TestNewRemoteBasePathJoin(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c, err := NewRemote("https://edge.invalid/_agent", "boot-1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.base.Scheme = "http"
	c.base.Host = strings.TrimPrefix(srv.URL, "http://")
	if err := c.do(t.Context(), "POST", "/v1/drain", "boot-1", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/_agent/v1/drain" {
		t.Fatalf("joined path: %q", gotPath)
	}
}
