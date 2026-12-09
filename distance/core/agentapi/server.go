package agentapi

import (
	"crypto/sha256"
	"net/http"
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	"github.com/PithomLabs/miniapps/distance/core/auth"
	"github.com/PithomLabs/miniapps/distance/db/machine"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	riverqueue "github.com/riverqueue/river"
)

// Defaults: claim TTL comfortably above a bounded turn slice;
// context message cap keeps run contexts small; body cap bounds
// intent/proposal payloads.
const (
	DefaultClaimTTL   = 10 * time.Minute
	DefaultMsgCap     = 100
	DefaultMaxBody    = 1 << 20
	bootstrapMinBytes = 32
)

// Server is the Role 2b HTTP service for the Role 2a agent
// (loopback only — the supervisor binds it; no TLS/auth beyond the
// claim + bootstrap bearers inside). All durability lives here.
type Server struct {
	pool          *pgxpool.Pool
	store         *store.Store
	river         *riverqueue.Client[pgx.Tx]
	t1auth        t1river.TenantAuth
	mach          *machine.Machine
	bootstrapHash []byte
	avail         AvailabilitySource
	claimTTL      time.Duration
	msgCap        int
	maxBody       int64
}

// Config wires one Server. BootstrapToken is the per-boot supervisor
// credential authorizing drain+claim only (only its hash is kept).
// Avail serves scoped availability reads (deterministic fixture in
// local/dev; live provider seam later).
type Config struct {
	Pool           *pgxpool.Pool
	River          *riverqueue.Client[pgx.Tx]
	BootstrapToken []byte
	Avail          AvailabilitySource
	ClaimTTL       time.Duration
	MsgCap         int
	MaxBody        int64
}

// New validates config and builds the server (no network I/O).
func New(cfg Config) (*Server, error) {
	if cfg.Pool == nil || cfg.River == nil {
		return nil, errConfig("pool and river client required")
	}
	if len(cfg.BootstrapToken) < bootstrapMinBytes {
		return nil, errConfig("bootstrap token too short")
	}
	if cfg.Avail == nil {
		return nil, errConfig("availability source required")
	}
	ttl := cfg.ClaimTTL
	if ttl <= 0 {
		ttl = DefaultClaimTTL
	}
	msgCap := cfg.MsgCap
	if msgCap <= 0 {
		msgCap = DefaultMsgCap
	}
	maxBody := cfg.MaxBody
	if maxBody <= 0 {
		maxBody = DefaultMaxBody
	}
	s := store.New(cfg.Pool)
	sum := sha256.Sum256(cfg.BootstrapToken)
	return &Server{
		pool:          cfg.Pool,
		store:         s,
		river:         cfg.River,
		t1auth:        auth.CoreTenantAuth{Store: s},
		mach:          machine.New(cfg.Pool),
		bootstrapHash: sum[:],
		avail:         cfg.Avail,
		claimTTL:      ttl,
		msgCap:        msgCap,
		maxBody:       maxBody,
	}, nil
}

// Routes wires the versioned API (Go 1.22 patterns). Every run route
// carries {id}; auth is per-endpoint (bootstrap for drain, claim for
// the rest) so failures stay typed per operation.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/drain", s.handleDrain)
	mux.HandleFunc("GET /v1/t/{tenant}/runs/{id}/context", s.handleContext)
	mux.HandleFunc("GET /v1/t/{tenant}/runs/{id}/availability", s.handleAvailability)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/turns", s.handleOpenTurn)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/tool-results", s.handleToolResult)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/events", s.handleEvent)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/progress", s.handleProgress)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/proposals", s.handleProposal)
	mux.HandleFunc("POST /v1/t/{tenant}/runs/{id}/finish", s.handleFinish)
	return mux
}

func errConfig(msg string) error {
	return &configError{msg: msg}
}

type configError struct{ msg string }

func (e *configError) Error() string { return "agentapi: " + e.msg }
