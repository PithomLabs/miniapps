package ui

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Session + CSRF cookies (demo identity; values never carry
// authority beyond "this browser visited before").
const (
	sessionCookie = "did"
	csrfCookie    = "csrf"
	csrfHeader    = "X-CSRF-Token"
	sessionTTL    = 24 * time.Hour
	secretMinLen  = 32
)

type sessionPayload struct {
	V   int   `json:"v"`
	Exp int64 `json:"exp"`
}

// mintSession signs a fresh demo session (HMAC-SHA256 over the
// base64 payload; 24h expiry). The payload carries no identity —
// the POC has exactly one demo identity server-side.
func mintSession(secret []byte, now time.Time) (string, error) {
	raw, err := json.Marshal(sessionPayload{V: 1, Exp: now.Add(sessionTTL).Unix()})
	if err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// validSession verifies signature + expiry (constant-time MAC,
// fail-closed on any parse error).
func validSession(secret []byte, val string, now time.Time) bool {
	p, sig, ok := cutLast(val, ".")
	if !ok {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(p))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || subtle.ConstantTimeCompare(got, want) != 1 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return false
	}
	var pl sessionPayload
	if err := json.Unmarshal(raw, &pl); err != nil {
		return false
	}
	return pl.V == 1 && now.Unix() < pl.Exp
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+len(sep):], true
}

// mintCSRF returns one random double-submit token (32 bytes hex).
func mintCSRF() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// checkCSRF enforces double-submit: the header must equal the
// cookie (both present, constant-time compare).
func checkCSRF(r *http.Request) error {
	c, err := r.Cookie(csrfCookie)
	if err != nil || c.Value == "" {
		return errors.New("ui: csrf cookie required")
	}
	h := r.Header.Get(csrfHeader)
	if h == "" {
		return errors.New("ui: csrf header required")
	}
	if subtle.ConstantTimeCompare([]byte(h), []byte(c.Value)) != 1 {
		return errors.New("ui: csrf mismatch")
	}
	return nil
}

// mintClientRef returns one crypto-random intake idempotency ref
// (globally unique — inbox dedup is (channel, event_id) scoped).
func mintClientRef() (string, error) {
	return mintID("web_")
}

// mintRequestID returns one crypto-random demo request ID.
func mintRequestID() (string, error) {
	return mintID("req_")
}

func mintID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// sessionOrMint returns true when the request carries a valid
// session; otherwise it mints + sets one (page visits only — API
// routes use requireSession and 401 instead).
func (s *Server) sessionOrMint(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && validSession(s.secret, c.Value, time.Now()) {
		return
	}
	val, err := mintSession(s.secret, time.Now())
	if err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: val,
		Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
	csrf, err := mintCSRF()
	if err != nil {
		return
	}
	// CSRF cookie is JS-readable by design (double-submit).
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: csrf,
		Path: "/", SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
}

// requireSession enforces a valid session on API routes (the page
// mints; APIs never mint — a missing session is a 401).
func (s *Server) requireSession(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && validSession(s.secret, c.Value, time.Now())
}
