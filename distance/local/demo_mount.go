package local

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/demo"
	distancedb "github.com/PithomLabs/miniapps/distance/db"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MountDemo mounts the v3 demo ingress on a Core-role server behind
// the service bearer (loopback + service auth, same posture as the
// other Core APIs — the browser never calls it directly; the UI
// process relays with session + CSRF). dsn opens the demo host's
// durable kernel stores; notifyURL binds the ack capability (it
// MUST be alive: a refused provider classifies OutcomeUnknown,
// execb parks the job on a 30s Held snooze that never burns an
// attempt — silent non-progress until the provider answers).
// Workers start
// with the mount and run for the PROCESS lifetime: ctx bounds
// construction only — starting workers on it would silently halt
// all execution at expiry (found red: a bounded boot ctx froze
// every demo worker with zero errors). The v3 schema must be
// release-migrated first (RequireDemoSchema at boot refuses
// otherwise).
func (s *Server) MountDemo(ctx context.Context, token []byte, dsn, notifyURL string) error {
	if s.Role != RoleCore {
		return fmt.Errorf("local: demo API mounts on core only (role %q)", s.Role)
	}
	if s.demoAPI != nil {
		return fmt.Errorf("local: demo API already mounted")
	}
	if len(token) < 32 {
		return fmt.Errorf("local: demo service token too short")
	}
	h, err := demo.NewHost(ctx, s.Pool, dsn, notifyURL)
	if err != nil {
		return err
	}
	if err := h.StartWorkers(context.Background()); err != nil {
		h.Close()
		return err
	}
	sum := sha256.Sum256(token)
	s.demoAPI = serviceGate(sum[:], h.Mux)
	s.demoHost = h
	return nil
}

// RequireDemoSchema refuses unless the v3 runtime schema is fully
// applied (serve boot gate; run `dbctl up` to prepare).
func RequireDemoSchema(ctx context.Context, pool *pgxpool.Pool) error {
	return distancedb.V3Verify(ctx, pool)
}

// serviceGate wraps a Core demo mux with bearer auth (uniform 401,
// constant-time compare, no oracle).
func serviceGate(hash []byte, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(raw) == "" {
			writeDemoError(w, http.StatusUnauthorized)
			return
		}
		sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
		if subtle.ConstantTimeCompare(hash, sum[:]) != 1 {
			writeDemoError(w, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeDemoError(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":{"code":"auth","message":"service credential required"}}`))
}

// DemoBootTimeout bounds demo host construction at serve boot.
const DemoBootTimeout = 30 * time.Second
