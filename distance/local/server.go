package local

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/demo"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Roles served by the slice binary.
const (
	RoleUI    = "ui"
	RoleCore  = "core"
	RoleAgent = "agent"
)

// ValidRole reports whether name is servable by local.Server
// (Core only — the agent role is a one-shot process, the UI role
// is served DB-free by distance/ui; both via serve, R3/WP1).
func ValidRole(name string) bool {
	return name == RoleCore
}

// Server is one role slice: liveness plus DB-backed readiness
// (plus the mounted Core APIs).
type Server struct {
	Role string
	Pool *pgxpool.Pool
	want uint
	srv  *http.Server

	// agentAPI is the mounted Role 2b agent service (Core only,
	// via MountAgentAPI; nil leaves its routes unmounted).
	agentAPI http.Handler
	// uiAPI is the mounted Role 2b UI service (Core only, via
	// MountUIAPI; nil leaves its routes unmounted).
	uiAPI http.Handler
	// demoAPI is the mounted v3 demo ingress (Core only, via
	// MountDemo, service-bearer gated; nil leaves it unmounted).
	demoAPI http.Handler
	// demoHost owns the mounted demo runtime (workers + stores;
	// process-lifetime: serve never stops it before exit).
	demoHost *demo.Host
}

// New builds a role server. dsn is required (explicit); want is the
// expected applied schema version (from db.LatestAvailable).
func New(role, dsn string, want uint) (*Server, error) {
	if role == RoleAgent {
		return nil, fmt.Errorf("local: role %q is not servable (launch the agent binary via serve --role agent)", role)
	}
	if role == RoleUI {
		return nil, fmt.Errorf("local: role %q is not servable (serve the DB-free UI via serve --role ui)", role)
	}
	if !ValidRole(role) {
		return nil, fmt.Errorf("local: unknown role %q", role)
	}
	if dsn == "" {
		return nil, fmt.Errorf("local: DSN required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("local: db unreachable: %w", err)
	}
	return &Server{Role: role, Pool: pool, want: want}, nil
}

// Handler wires /healthz (alive) and /readyz (alive + DB current),
// plus the mounted Core API subtrees (Core only, when mounted).
// All mounts see full request paths; Go's longest-match routes
// /v1/ui/* and /v1/demo/* to their services and the rest of /v1/*
// to the agent service (each inner mux matches full-path patterns).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	if s.agentAPI != nil {
		mux.Handle("/v1/", s.agentAPI)
	}
	if s.uiAPI != nil {
		mux.Handle("/v1/ui/", s.uiAPI)
	}
	if s.demoAPI != nil {
		mux.Handle("/v1/demo/", s.demoAPI)
	}
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok " + s.Role))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := s.Pool.Ping(ctx); err != nil {
			http.Error(w, "db unreachable", http.StatusServiceUnavailable)
			return
		}
		var ver int
		var dirty bool
		err := s.Pool.QueryRow(ctx,
			`SELECT version, dirty FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&ver, &dirty)
		if err != nil || dirty || uint(ver) != s.want {
			http.Error(w, "schema not current", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready " + s.Role))
	})
	return mux
}
