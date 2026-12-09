// Package webauth: implementation. Stateful sessions (random
// tokens, hashed storage) + secure cookies; see doc.go.
package webauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Session is one authenticated human session. Tokens are random
// 256-bit values; only their hashes persist (a store dump yields
// no usable sessions).
type Session struct {
	ID        string
	Principal string
	Tenant    string
	Values    map[string]string
	ExpiresAt time.Time
}

// SessionIn carries creation parameters (TTL required).
type SessionIn struct {
	Principal string
	Tenant    string
	Values    map[string]string
	TTL       time.Duration
}

// Store persists sessions. Apps implement this over their own
// database and prove parity via the Memory conformance behavior.
type Store interface {
	Create(ctx context.Context, in SessionIn) (Session, string, error)
	Validate(ctx context.Context, token string) (Session, error)
	Revoke(ctx context.Context, token string) error
	Rotate(ctx context.Context, token string) (Session, string, error)
}

// Memory is the reference in-process Store.
type Memory struct {
	mu   sync.Mutex
	byID map[string]Session
}

// NewMemory returns an empty reference store.
func NewMemory() *Memory {
	return &Memory{byID: map[string]Session{}}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (m *Memory) Create(ctx context.Context, in SessionIn) (Session, string, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, "", err
	}
	if in.Principal == "" || in.Tenant == "" {
		return Session{}, "", errors.New("webauth: principal and tenant required")
	}
	if in.TTL <= 0 {
		return Session{}, "", errors.New("webauth: positive TTL required")
	}
	token, err := newToken()
	if err != nil {
		return Session{}, "", err
	}
	id, err := newToken()
	if err != nil {
		return Session{}, "", err
	}
	s := Session{ID: id, Principal: in.Principal, Tenant: in.Tenant,
		Values: in.Values, ExpiresAt: time.Now().UTC().Add(in.TTL)}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byID[hashToken(token)] = s
	return s, token, nil
}

// ErrInvalidSession reports unknown, revoked, or expired tokens
// (all three are indistinguishable by design).
var ErrInvalidSession = errors.New("webauth: invalid session")

func (m *Memory) lookup(token string) (Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := hashToken(token)
	for h, s := range m.byID {
		if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			if time.Now().UTC().After(s.ExpiresAt) {
				delete(m.byID, h)
				return Session{}, false
			}
			return s, true
		}
	}
	return Session{}, false
}

// Validate resolves a live session (unknown/revoked/expired all
// fail identically — no oracle).
func (m *Memory) Validate(ctx context.Context, token string) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if s, ok := m.lookup(token); ok {
		return s, nil
	}
	return Session{}, ErrInvalidSession
}

// Revoke kills a token (unknown tokens fail — callers learn
// nothing beyond their own bookkeeping).
func (m *Memory) Revoke(ctx context.Context, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h := hashToken(token)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byID[h]; !ok {
		return ErrInvalidSession
	}
	delete(m.byID, h)
	return nil
}

// Rotate issues a fresh token for a live session and revokes the
// old one atomically (fixation defense on privilege change).
func (m *Memory) Rotate(ctx context.Context, token string) (Session, string, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, "", err
	}
	s, ok := m.lookup(token)
	if !ok {
		return Session{}, "", ErrInvalidSession
	}
	fresh, err := newToken()
	if err != nil {
		return Session{}, "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byID, hashToken(token))
	m.byID[hashToken(fresh)] = s
	return s, fresh, nil
}

// CookieName is the session cookie.
const CookieName = "t1sess"

// SetCookie writes the session cookie (Secure + HttpOnly +
// Strict SameSite + root path — no knobs, no weak mode).
func SetCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// FromRequest extracts the session token (missing/empty fails).
func FromRequest(r *http.Request) (string, error) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return "", ErrInvalidSession
	}
	return c.Value, nil
}
