package wake

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// NewRemote validation: https remote only, bearer required.
func TestNewRemoteValidation(t *testing.T) {
	ok, err := NewRemote(RemoteConfig{WakeURL: "https://sprite-1.org-1.sprites.app", Bearer: "tok-1"})
	if err != nil || ok == nil {
		t.Fatalf("valid remote refused: %v", err)
	}
	if ok.wakeURL != "https://sprite-1.org-1.sprites.app/wake" {
		t.Fatalf("wake path: %q", ok.wakeURL)
	}
	bad := map[RemoteConfig]string{
		{WakeURL: "http://sprite-1.org-1.sprites.app", Bearer: "t"}: "http",
		{WakeURL: "https://u:" + "p@sprite-1/x", Bearer: "t"}:       "userinfo",
		{WakeURL: "https://127.0.0.1:9", Bearer: "t"}:               "loopback",
		{WakeURL: "https://localhost:9", Bearer: "t"}:               "localhost",
		{WakeURL: "https://", Bearer: "t"}:                          "empty host",
		{WakeURL: "://bad", Bearer: "t"}:                            "malformed",
		{WakeURL: "", Bearer: "t"}:                                  "empty",
		{WakeURL: "https://sprite-1.org-1.sprites.app", Bearer: ""}: "empty bearer",
	}
	for cfg, why := range bad {
		if _, err := NewRemote(cfg); err == nil {
			t.Errorf("accepted %s (%s)", cfg.WakeURL, why)
		}
	}
}

// Wake posts the fixed shape with the bearer over real TLS;
// non-2xx and transport failures return errors (dispatch
// retries); redirects refuse without a second request.
func TestRemoteWakeLive(t *testing.T) {
	var gotAuth, gotCT, gotTenant, gotRun string
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wake" || r.Method != "POST" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotAuth, gotCT = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		var b wakeBody
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotTenant, gotRun = b.Tenant, b.RunID
		w.WriteHeader(http.StatusAccepted)
	}))
	defer ts.Close()
	mk := func() *RemoteSprite {
		w, err := NewRemote(RemoteConfig{WakeURL: "https://sprite.invalid", Bearer: "WAKE-TOKEN-1"})
		if err != nil {
			t.Fatal(err)
		}
		// Swap in the test TLS server (validation pinned
		// above; platform verification is the default
		// transport here — the test client carries the CA).
		w.wakeURL = ts.URL + "/wake"
		w.http = ts.Client()
		w.http.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return errRedirectRefused
		}
		return w
	}
	if err := mk().Wake(t.Context(), "tenant-a", "run-1"); err != nil {
		t.Fatalf("wake: %v", err)
	}
	if gotAuth != "Bearer WAKE-TOKEN-1" || gotCT != "application/json" {
		t.Fatalf("headers: %q %q", gotAuth, gotCT)
	}
	if gotTenant != "tenant-a" || gotRun != "run-1" {
		t.Fatalf("body: %q %q", gotTenant, gotRun)
	}
}

// Refusals and unreachable hosts surface as errors.
func TestRemoteWakeFailures(t *testing.T) {
	deny := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer deny.Close()
	w, err := NewRemote(RemoteConfig{WakeURL: "https://sprite.invalid", Bearer: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	w.wakeURL = deny.URL + "/wake"
	w.http = deny.Client()
	if err := w.Wake(t.Context(), "t", "r"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("401 not surfaced: %v", err)
	}
	hits := 0
	redir := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "https://elsewhere.invalid/wake", http.StatusFound)
	}))
	defer redir.Close()
	rw, err := NewRemote(RemoteConfig{WakeURL: "https://sprite.invalid", Bearer: "t"})
	if err != nil {
		t.Fatal(err)
	}
	rw.wakeURL = redir.URL + "/wake"
	rw.http = redir.Client()
	rw.http.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return errRedirectRefused
	}
	if err := rw.Wake(t.Context(), "t", "r"); err == nil || !strings.Contains(err.Error(), "redirects refused") {
		t.Fatalf("redirect not refused: %v", err)
	}
	if hits != 1 {
		t.Fatalf("redirect chased: hits=%d", hits)
	}
	dead, err := NewRemote(RemoteConfig{
		WakeURL: "https://dead.invalid", Bearer: "t", Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	dead.http = &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
	}
	if err := dead.Wake(t.Context(), "t", "r"); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("unreachable not surfaced: %v", err)
	}
}

var errRedirectRefused = errors.New("wake: redirects refused")
