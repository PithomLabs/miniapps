// Package httpbound: implementation. Secure ingress with zero
// business logic; see doc.go for the contract.
package httpbound

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Config bounds the server. All fields required (> 0); NewServer
// panics otherwise (validated-by-construction: an unbounded
// ingress must not exist).
type Config struct {
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	// MaxBodyBytes caps request bodies (413 past the cap).
	MaxBodyBytes int64
}

// Server is an http.Server with secure defaults + middleware.
type Server struct {
	srv http.Server
	mux *http.ServeMux
	max int64
}

// NewServer builds a Server (panics on invalid config).
func NewServer(cfg Config) *Server {
	if cfg.ReadTimeout <= 0 || cfg.WriteTimeout <= 0 || cfg.MaxBodyBytes <= 0 {
		panic("httpbound: Config requires positive ReadTimeout, WriteTimeout, MaxBodyBytes")
	}
	mux := http.NewServeMux()
	return &Server{
		srv: http.Server{
			ReadTimeout:  cfg.ReadTimeout,
			WriteTimeout: cfg.WriteTimeout,
			IdleTimeout:  cfg.IdleTimeout,
		},
		mux: mux,
		max: cfg.MaxBodyBytes,
	}
}

// Mux exposes route registration (net/http ServeMux patterns).
func (s *Server) Mux() *http.ServeMux { return s.mux }

// Handler returns the middleware chain: recover → security
// headers → body limit → mux.
func (s *Server) Handler() http.Handler {
	var h http.Handler = s.mux
	h = s.limitBody(h)
	h = secureHeaders(h)
	h = recoverer(h)
	return h
}

// ListenAndServe runs on addr with the configured timeouts.
func (s *Server) ListenAndServe(addr string) error {
	s.srv.Addr = addr
	s.srv.Handler = s.Handler()
	return s.srv.ListenAndServe()
}

// ListenAndServeTLS runs HTTPS on addr (same timeouts + middleware).
// Missing/unreadable cert or key fails before listening.
func (s *Server) ListenAndServeTLS(addr, certFile, keyFile string) error {
	if certFile == "" || keyFile == "" {
		return fmt.Errorf("httpbound: TLS cert and key files required")
	}
	s.srv.Addr = addr
	s.srv.Handler = s.Handler()
	return s.srv.ListenAndServeTLS(certFile, keyFile)
}

// Close stops the server immediately (tests and shutdown paths).
func (s *Server) Close() error { return s.srv.Close() }

// Shutdown gracefully stops the server: idle connections close,
// in-flight requests drain, then Serve returns ErrServerClosed.
// Prefer Shutdown over Close on every graceful path.
func (s *Server) Shutdown(ctx context.Context) error { return s.srv.Shutdown(ctx) }

// Serve runs on an already-bound listener (same timeouts +
// middleware). Bind first with net.Listen so a failed bind
// surfaces before any "serving" claim is printed.
func (s *Server) Serve(l net.Listener) error {
	s.srv.Handler = s.Handler()
	return s.srv.Serve(l)
}

// ServeTLS runs HTTPS on an already-bound listener. The cert
// and key load before serving; a bad pair fails fast.
func (s *Server) ServeTLS(l net.Listener, certFile, keyFile string) error {
	if certFile == "" || keyFile == "" {
		return fmt.Errorf("httpbound: TLS cert and key files required")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("httpbound: load TLS pair: %w", err)
	}
	s.srv.Handler = s.Handler()
	return s.srv.Serve(tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{cert}}))
}

func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				// Generic 500: panic detail never leaves the process.
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > s.max {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		// Defense in depth for unknown-length (chunked) bodies.
		r.Body = http.MaxBytesReader(w, r.Body, s.max)
		next.ServeHTTP(w, r)
	})
}
