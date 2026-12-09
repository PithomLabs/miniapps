package local

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Roles served by the slice binary.
const (
	RoleUI    = "ui"
	RoleCore  = "core"
	RoleAgent = "agent"
)

// ValidRole reports whether name is a servable role. The agent
// role is NOT servable: it is a one-shot process launched via
// serve --role agent (R3) — no port, no DSN, no local.Server.
func ValidRole(name string) bool {
	return name == RoleUI || name == RoleCore
}

// Server is one role slice: liveness plus DB-backed readiness
// (plus the mounted agent API on Core).
type Server struct {
	Role string
	Pool *pgxpool.Pool
	want uint
	srv  *http.Server

	// agentAPI is the mounted Role 2b agent service (Core only,
	// via MountAgentAPI; nil leaves the /v1/ subtree unmounted).
	agentAPI http.Handler
}

// New builds a role server. dsn is required (explicit); want is the
// expected applied schema version (from db.LatestAvailable).
func New(role, dsn string, want uint) (*Server, error) {
	if role == RoleAgent {
		return nil, fmt.Errorf("local: role %q is not servable (launch the agent binary via serve --role agent)", role)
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
// plus the mounted agent API subtree (Core only, when mounted).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	if s.agentAPI != nil {
		mux.Handle("/v1/", s.agentAPI)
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
