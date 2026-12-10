package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Browser responses must never carry server credentials: the
// page and bundled JS render with a canary service token
// configured, and neither may contain it (nor any bootstrap
// shape — the UI process never even receives the bootstrap).
func TestBrowserGetsNoCredentials(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"conversation_id":"","state":"none","generation":0}`))
	}))
	defer core.Close()
	const canary = "SERVICE-CANARY-0000000000000000000000"
	srv, err := New(Config{
		CoreBase: core.URL, ServiceToken: canary,
		SessionSecret: bytes32(t), ClientTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/static/app.js"} {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		srv.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, canary) {
			t.Fatalf("%s embeds the service token", path)
		}
		for _, shape := range []string{"DISTANCE_AGENT_BOOTSTRAP", "BOOTSTRAP", "bootstrap"} {
			if strings.Contains(body, shape) {
				t.Fatalf("%s mentions %q", path, shape)
			}
		}
	}
}
