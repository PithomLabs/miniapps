package uiapi

import (
	"crypto/sha256"
	"errors"
	"net/http"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/intake"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	riverqueue "github.com/riverqueue/river"
)

// WebChannel is the intake channel for browser-submitted messages
// (dedup scope: same client_ref twice converges, per ClaimInbox).
const WebChannel = "web"

// Server is the Role 2b UI-facing service: durable message intake
// plus conversation/run reads and the SSE projection. Tenant,
// project, and contact are server constants (single demo identity
// for the POC — never parsed from requests).
type Server struct {
	store       *store.Store
	intake      *intake.Core
	serviceHash []byte
	tenant      string
	project     string
	contact     string
}

// Config wires one Server. ServiceToken is the UI process
// credential (only its hash is kept). Tenant/Project/Contact pin
// the demo identity; empty refuses (fail-closed, never default).
type Config struct {
	Pool         *pgxpool.Pool
	River        *riverqueue.Client[pgx.Tx]
	Auth         t1river.TenantAuth
	Machine      *machine.Machine
	ServiceToken []byte
	Tenant       string
	Project      string
	Contact      string
}

// New validates config and builds the server (no network I/O).
func New(cfg Config) (*Server, error) {
	if cfg.Pool == nil || cfg.River == nil {
		return nil, errors.New("uiapi: pool and river client required")
	}
	if cfg.Auth == nil || cfg.Machine == nil {
		return nil, errors.New("uiapi: tenant auth and machine required")
	}
	if len(cfg.ServiceToken) < serviceMinBytes {
		return nil, errors.New("uiapi: service token too short")
	}
	if cfg.Tenant == "" || cfg.Project == "" || cfg.Contact == "" {
		return nil, errors.New("uiapi: tenant, project, and contact required")
	}
	sum := sha256.Sum256(cfg.ServiceToken)
	return &Server{
		store:       store.New(cfg.Pool),
		intake:      &intake.Core{Pool: cfg.Pool, Client: cfg.River, Auth: cfg.Auth, Mach: cfg.Machine},
		serviceHash: sum[:],
		tenant:      cfg.Tenant,
		project:     cfg.Project,
		contact:     cfg.Contact,
	}, nil
}

// Routes wires the UI API (Go 1.22 patterns). Every route needs
// the service bearer; identity is never request-derived.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/ui/messages", s.handlePostMessage)
	mux.HandleFunc("GET /v1/ui/conversation", s.handleCurrent)
	mux.HandleFunc("GET /v1/ui/conversations/{id}", s.handleGetConversation)
	mux.HandleFunc("GET /v1/ui/conversations/{id}/events", s.handleEvents)
	return mux
}

// authorize enforces the service bearer (uniform 401, no oracle).
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) bool {
	presented, err := bearerToken(r)
	if err != nil || checkService(s.serviceHash, presented) != nil {
		writeError(w, http.StatusUnauthorized, ErrCodeAuth, "service credential required")
		return false
	}
	return true
}
