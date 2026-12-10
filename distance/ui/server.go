package ui

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"
)

//go:embed templates/page.html static/app.js
var assets embed.FS

// Server is the UI/Edge process root: page rendering, the send
// relay, and the SSE relay. It holds the Core service credential
// and session secret server-side; neither reaches the browser.
type Server struct {
	core   *Client
	secret []byte
	tmpl   *template.Template
	appJS  []byte
}

// Config wires one Server (all fields required; secrets >= 32B).
type Config struct {
	CoreBase      string
	ServiceToken  string
	SessionSecret []byte
	ClientTimeout time.Duration
}

// New validates config and builds the server (parses the embedded
// template eagerly — a broken template fails startup, not render).
func New(cfg Config) (*Server, error) {
	if cfg.CoreBase == "" || cfg.ServiceToken == "" {
		return nil, errors.New("ui: core base and service token required")
	}
	if len(cfg.SessionSecret) < secretMinLen {
		return nil, errors.New("ui: session secret too short")
	}
	tmpl, err := template.ParseFS(assets, "templates/page.html")
	if err != nil {
		return nil, err
	}
	js, err := assets.ReadFile("static/app.js")
	if err != nil {
		return nil, err
	}
	return &Server{
		core:   NewClient(cfg.CoreBase, cfg.ServiceToken, cfg.ClientTimeout),
		secret: cfg.SessionSecret,
		tmpl:   tmpl,
		appJS:  js,
	}, nil
}

// Routes wires the browser surface.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok ui"))
	})
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /static/app.js", s.handleJS)
	mux.HandleFunc("GET /events", s.handleEventsRelay)
	mux.HandleFunc("POST /send", s.handleSend)
	mux.HandleFunc("POST /demo/a", s.handleDemoA)
	mux.HandleFunc("POST /demo/c", s.handleDemoC)
	mux.HandleFunc("POST /demo/d-start", s.handleDemoDStart)
	mux.HandleFunc("POST /demo/d-decide", s.handleDemoDDecide)
	mux.HandleFunc("GET /{$}", s.handlePage)
	// Hosted agent edge (structural relay; Core enforces auth).
	mux.HandleFunc("/_agent/", s.handleAgentProxy)
	return mux
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.core.Ping(ctx); err != nil {
		http.Error(w, "core unreachable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ready ui"))
}

func (s *Server) handleJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.appJS)
}

// pageData is the template model (html/template escapes all
// strings — bodies render escaped by construction, tested).
type pageData struct {
	ConvID     string
	State      string
	Generation int
	Messages   []CoreMessage
	Runs       []CoreRun
	LastCursor string
}

// handlePage renders the POC page: current conversation (or empty
// state) with messages + runs. A visit mints the session.
func (s *Server) handlePage(w http.ResponseWriter, r *http.Request) {
	s.sessionOrMint(w, r)
	ctx := r.Context()
	cur, err := s.core.Current(ctx)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	data := pageData{}
	if cur.ConversationID != "" {
		conv, err := s.core.Conversation(ctx, cur.ConversationID)
		if err != nil {
			http.Error(w, "core unavailable", http.StatusBadGateway)
			return
		}
		data.ConvID = conv.Conversation.ID
		data.State = conv.Conversation.State
		data.Generation = conv.Conversation.Generation
		data.Messages = conv.Messages
		data.Runs = conv.Runs
		data.LastCursor = renderCursor(conv.Messages, conv.Runs)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.Execute(w, data); err != nil {
		http.Error(w, "render", http.StatusInternalServerError)
	}
}

// renderCursor replays the SSE cursor rule over rendered rows so
// the page's EventSource resumes exactly after the last rendered
// row (same (created_at,id)/(updated_at,id) maxima the stream uses).
func renderCursor(msgs []CoreMessage, runs []CoreRun) string {
	var mAt, mID, rAt, rID string
	for _, m := range msgs {
		if m.CreatedAt > mAt || (m.CreatedAt == mAt && m.ID > mID) {
			mAt, mID = m.CreatedAt, m.ID
		}
	}
	for _, rn := range runs {
		if rn.UpdatedAt > rAt || (rn.UpdatedAt == rAt && rn.ID > rID) {
			rAt, rID = rn.UpdatedAt, rn.ID
		}
	}
	return "m=" + mAt + "|" + mID + ";r=" + rAt + "|" + rID
}

type sendRequest struct {
	ConversationID string `json:"conversation_id"`
	Body           string `json:"body"`
}

// handleSend relays one browser message to Core (session +
// double-submit CSRF enforced; client_ref minted server-side).
func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(r) {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	if err := checkCSRF(r); err != nil {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	var req sendRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Body) == "" {
		http.Error(w, "body required", http.StatusBadRequest)
		return
	}
	ref, err := mintClientRef()
	if err != nil {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	acc, err := s.core.SendMessage(r.Context(), req.ConversationID, req.Body, ref)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(acc)
}

type demoARequest struct {
	Title string `json:"title"`
}

// handleDemoA runs the Class A demo action: create one request,
// then read it back (two separate Core calls — the Query proves
// the write landed). Session + double-submit CSRF enforced; the
// request ID is minted server-side (crypto-random, unique).
func (s *Server) handleDemoA(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(r) {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	if err := checkCSRF(r); err != nil {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	var req demoARequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "body", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Demo service request"
	}
	id, err := mintRequestID()
	if err != nil {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	created, err := s.core.DemoCreate(ctx, id, title)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	read, err := s.core.DemoGet(ctx, created.ID)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"request": read})
}

// demoCFixtureIDs are the three stable import record IDs (the UI
// polls readback per id — the count comes from Core truth, never
// from the batch's own claim).
var demoCFixtureIDs = []string{"rec-001", "rec-002", "rec-003"}

// handleDemoC runs the Class C demo action: start one import run
// (server-minted tag — fresh run per click, convergent rows),
// then poll readback of the three fixture ids until all land
// (bounded; a stuck import 502s instead of returning partial
// counts as success).
func (s *Server) handleDemoC(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(r) {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	if err := checkCSRF(r); err != nil {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	tag, err := mintID("tag_")
	if err != nil {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	key, err := s.core.DemoImportStart(ctx, tag)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	deadline := time.Now().Add(45 * time.Second)
	ids := map[string]bool{}
	for len(ids) < len(demoCFixtureIDs) {
		for _, id := range demoCFixtureIDs {
			if ids[id] {
				continue
			}
			if got, gerr := s.core.DemoGet(ctx, id); gerr == nil && got.ID == id {
				ids[id] = true
			}
		}
		if len(ids) == len(demoCFixtureIDs) {
			break
		}
		if time.Now().After(deadline) {
			http.Error(w, "import stuck", http.StatusBadGateway)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"key": key, "imported": len(ids), "ids": demoCFixtureIDs,
	})
}

type demoDStartRequest struct {
	Title string `json:"title"`
}

// handleDemoDStart runs the Class D demo setup: create one request,
// then start its approval flow (server-minted ids; the exec ref
// rides back to the browser for the decide step — opaque,
// tenant-scoped server-side, authorizes nothing by itself).
func (s *Server) handleDemoDStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(r) {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	if err := checkCSRF(r); err != nil {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	var req demoDStartRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "body", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Needs approval"
	}
	id, err := mintRequestID()
	if err != nil {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	created, err := s.core.DemoCreate(ctx, id, title)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	key, ref, err := s.core.DemoApprovalStart(ctx, created.ID)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"request_id": created.ID, "key": key, "exec_ref": ref,
	})
}

type demoDDecideRequest struct {
	ExecRef   string `json:"exec_ref"`
	RequestID string `json:"request_id"`
	Decision  string `json:"decision"`
}

// handleDemoDDecide delivers one approval decision, then polls
// readback until the flow applies it (bounded; a stuck flow 502s
// instead of reporting a decision that never landed). Delivery
// retries briefly: a decide that lands before the async flow-start
// row exists refuses (unknown workflow), and redelivery is safe
// (one-shot signal converges — never double-applies).
func (s *Server) handleDemoDDecide(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(r) {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	if err := checkCSRF(r); err != nil {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	var req demoDDecideRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "body", http.StatusBadRequest)
		return
	}
	if req.ExecRef == "" || req.RequestID == "" ||
		(req.Decision != "approve" && req.Decision != "reject") {
		http.Error(w, "exec_ref + request_id + approve/reject required", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	delivered := false
	for i := 0; i < 10 && !delivered; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
		if err := s.core.DemoApprovalDecide(ctx, req.ExecRef, req.Decision); err == nil {
			delivered = true
		}
	}
	if !delivered {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		got, err := s.core.DemoGet(ctx, req.RequestID)
		if err == nil && (got.Status == "approved" || got.Status == "rejected") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"decision": req.Decision, "status": got.Status,
			})
			return
		}
		if time.Now().After(deadline) {
			http.Error(w, "approval stuck", http.StatusBadGateway)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// handleEventsRelay statelessly forwards Core's SSE stream to the
// browser (session enforced; Last-Event-ID forwarded for resume).
// Bytes pass through untouched — the UI adds no events of its own.
func (s *Server) handleEventsRelay(w http.ResponseWriter, r *http.Request) {
	if !s.requireSession(r) {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	conv := r.URL.Query().Get("conv")
	if conv == "" {
		http.Error(w, "conv required", http.StatusBadRequest)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	lastID := r.Header.Get("Last-Event-ID")
	if lastID == "" {
		// EventSource sends no Last-Event-ID on first connect;
		// the page passes its render cursor as ?cursor= instead.
		lastID = r.URL.Query().Get("cursor")
	}
	upstream, err := s.core.OpenEvents(r.Context(), conv, lastID)
	if err != nil {
		http.Error(w, "core unavailable", http.StatusBadGateway)
		return
	}
	defer upstream.Body.Close()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := upstream.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			fl.Flush()
		}
		if rerr != nil {
			return
		}
	}
}
