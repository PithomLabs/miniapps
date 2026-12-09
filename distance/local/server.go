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

// ValidRole reports whether name is a servable role.
func ValidRole(name string) bool {
	return name == RoleUI || name == RoleCore || name == RoleAgent
}

// Server is one role slice: liveness plus DB-backed readiness.
type Server struct {
	Role string
	Pool *pgxpool.Pool
	want uint
	srv  *http.Server
}

// New builds a role server. dsn is required (explicit); want is the
// expected applied schema version (from db.LatestAvailable).
func New(role, dsn string, want uint) (*Server, error) {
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

// Handler wires /healthz (alive) and /readyz (alive + DB current).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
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
