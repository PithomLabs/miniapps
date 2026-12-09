// Package server is the Golden Path UI adapter: six screens over
// the canonical usecase operations, served through T1 httpbound.
// Every action calls the same Ops methods the CLI, webhook, and
// workers call — the handlers add only HTTP framing.
//
// Auth: operator token (environment) mints a webauth session at
// /login; all screens and actions require a live session. Tenant
// and principal flow from the session into the identity context.
package server

import (
	"crypto/subtle"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PithomLabs/miniapp-studio/t1/httpbound"
	"github.com/PithomLabs/miniapp-studio/t1/identity"
	"github.com/PithomLabs/miniapp-studio/t1/observe"
	"github.com/PithomLabs/miniapp-studio/t1/webauth"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/approval"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/contacts"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/followup"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/lead"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
	"github.com/PithomLabs/miniapps/mom_n_pop/estimator/usecase"
)

// Config wires the server. Ops and Sessions required; tokens must
// be non-empty (an unauthenticated UI must not exist).
type Config struct {
	Ops           *usecase.Ops
	Sessions      webauth.Store
	OperatorToken string
	WebhookToken  string
	SessionTTL    time.Duration
	HTTP          httpbound.Config
}

// App serves the UI.
type App struct {
	ops      *usecase.Ops
	sessions webauth.Store
	opToken  string
	whToken  string
	ttl      time.Duration
	tmpl     *template.Template
}

// New validates config, registers routes on an httpbound server,
// and returns it (caller runs ListenAndServe).
func New(cfg Config) (*httpbound.Server, error) {
	if cfg.Ops == nil || cfg.Sessions == nil {
		return nil, errBad("ops and sessions required")
	}
	if cfg.OperatorToken == "" || cfg.WebhookToken == "" {
		return nil, errBad("operator and webhook tokens required")
	}
	ttl := cfg.SessionTTL
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	a := &App{ops: cfg.Ops, sessions: cfg.Sessions,
		opToken: cfg.OperatorToken, whToken: cfg.WebhookToken,
		ttl: ttl, tmpl: buildTemplates()}
	hb := httpbound.NewServer(cfg.HTTP) // panics on bad HTTP config
	mux := hb.Mux()
	mux.HandleFunc("GET /{$}", a.withSpan(a.handleRoot))
	mux.HandleFunc("GET /login", a.withSpan(a.handleLoginShow))
	mux.HandleFunc("POST /login", a.withSpan(a.handleLogin))
	mux.HandleFunc("POST /logout", a.withSpan(a.withAuth(a.handleLogout)))
	mux.HandleFunc("GET /leads", a.withSpan(a.withAuth(a.handleLeads)))
	mux.HandleFunc("POST /leads", a.withSpan(a.withAuth(a.handleLeadCreate)))
	mux.HandleFunc("GET /leads/{id}", a.withSpan(a.withAuth(a.handleLeadDetail)))
	mux.HandleFunc("POST /leads/{id}/followup", a.withSpan(a.withAuth(a.handleFollowup)))
	mux.HandleFunc("GET /estimates", a.withSpan(a.withAuth(a.handleEstimates)))
	mux.HandleFunc("POST /estimates", a.withSpan(a.withAuth(a.handleEstimateSubmit)))
	mux.HandleFunc("GET /estimates/{key}", a.withSpan(a.withAuth(a.handleEstimateDetail)))
	mux.HandleFunc("POST /estimates/{key}/approval", a.withSpan(a.withAuth(a.handleApprovalRequest)))
	mux.HandleFunc("GET /approvals", a.withSpan(a.withAuth(a.handleApprovals)))
	mux.HandleFunc("POST /approvals/{id}/decide", a.withSpan(a.withAuth(a.handleDecide)))
	mux.HandleFunc("GET /imports", a.withSpan(a.withAuth(a.handleImports)))
	mux.HandleFunc("POST /imports", a.withSpan(a.withAuth(a.handleImport)))
	mux.HandleFunc("GET /receipts", a.withSpan(a.withAuth(a.handleReceipts)))
	mux.HandleFunc("POST /webhook/lead", a.withSpan(a.handleWebhookLead))
	return hb, nil
}

type badError struct{ msg string }

func (e *badError) Error() string { return "server: " + e.msg }

func errBad(msg string) error { return &badError{msg: msg} }

// withAuth validates the session cookie and injects the identity
// (tenant + principal from the session) into the request context.
// statusWriter captures the response status for telemetry.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// withSpan wraps every route in an OTel span plus one request log
// record. Names use the matched route PATTERN (never raw paths:
// IDs stay out of telemetry); attributes are method + status only
// (no bodies, no tokens). No-op safe without observe.Setup.
func (a *App) withSpan(next func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.Method
		if r.Pattern != "" {
			name += " " + r.Pattern
		}
		ctx, span := observe.Start(r.Context(), name, observe.S("method", r.Method))
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next(sw, r.WithContext(ctx))
		span.End()
		observe.Emit(ctx, "http.request",
			observe.S("method", r.Method), observe.I("status", int64(sw.status)))
	}
}

func (a *App) withAuth(next func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		token, err := webauth.FromRequest(r)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		sess, err := a.sessions.Validate(r.Context(), token)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		ctx := identity.WithIdentity(r.Context(), identity.Identity{
			Tenant: sess.Tenant, Principal: sess.Principal,
		})
		next(w, r.WithContext(ctx))
	}
}

func (a *App) handleRoot(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/leads", http.StatusSeeOther)
}

func (a *App) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.tmpl.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

func fail(w http.ResponseWriter, err error, code int) {
	// Adapter errors only (ops errors never carry secrets — the DSN
	// lives in the store constructor, never in operation results).
	http.Error(w, "request failed: "+err.Error(), code)
}

// --- login ---

func (a *App) handleLoginShow(w http.ResponseWriter, r *http.Request) {
	a.render(w, "login", nil)
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	tenant, principal, token := r.FormValue("tenant"), r.FormValue("principal"), r.FormValue("token")
	if tenant == "" || principal == "" || token == "" {
		fail(w, errBad("tenant, principal, and token required"), http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(a.opToken)) != 1 {
		fail(w, errBad("invalid credentials"), http.StatusUnauthorized)
		return
	}
	_, raw, err := a.sessions.Create(r.Context(), webauth.SessionIn{
		Principal: principal, Tenant: tenant, TTL: a.ttl,
	})
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	webauth.SetCookie(w, raw)
	http.Redirect(w, r, "/leads", http.StatusSeeOther)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if token, err := webauth.FromRequest(r); err == nil {
		_ = a.sessions.Revoke(r.Context(), token)
	}
	webauth.SetCookie(w, "")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// --- leads ---

func (a *App) handleLeads(w http.ResponseWriter, r *http.Request) {
	list, err := a.ops.ListLeads(r.Context(), 100)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	a.render(w, "leads", list)
}

func (a *App) handleLeadCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	created, err := a.ops.CreateLead(r.Context(), lead.Lead{
		Name: r.FormValue("name"), Address: r.FormValue("address"),
		Phone: r.FormValue("phone"), Email: r.FormValue("email"),
	})
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/leads/"+url.PathEscape(created.ID), http.StatusSeeOther)
}

func (a *App) handleLeadDetail(w http.ResponseWriter, r *http.Request) {
	got, err := a.ops.LeadDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	a.render(w, "lead-detail", got)
}

func (a *App) handleFollowup(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	got, err := a.ops.LeadDetail(r.Context(), id)
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	err = a.ops.SendFollowup(r.Context(), followup.Args{
		LeadID: id, LeadName: got.Name,
		Channel: r.FormValue("channel"), To: r.FormValue("to"),
	})
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/leads/"+id, http.StatusSeeOther)
}

// --- estimates ---

func (a *App) handleEstimates(w http.ResponseWriter, r *http.Request) {
	rows, err := a.ops.ListEstimates(r.Context(), 100)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	a.render(w, "estimates", rows)
}

func parseEstimateForm(r *http.Request) (key string, req pricing.PriceRequest, err error) {
	if err := r.ParseForm(); err != nil {
		return "", req, err
	}
	key = r.FormValue("key")
	req.Address = r.FormValue("address")
	req.Type = r.FormValue("type")
	if v := r.FormValue("sqft"); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			return "", req, errBad("sqft must be an integer")
		}
		req.Sqft = n
	}
	if v := r.FormValue("bedrooms"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil {
			return "", req, perr
		}
		req.Bedrooms = n
	}
	req.Premium = r.FormValue("premium") == "on"
	if v := r.FormValue("addons"); v != "" {
		req.AddOns = strings.Split(v, ",")
		for i := range req.AddOns {
			req.AddOns[i] = strings.TrimSpace(req.AddOns[i])
		}
	}
	return key, req, nil
}

func (a *App) handleEstimateSubmit(w http.ResponseWriter, r *http.Request) {
	key, req, err := parseEstimateForm(r)
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	if key == "" {
		fail(w, errBad("idempotency key required"), http.StatusBadRequest)
		return
	}
	raw := []byte("{}")
	if b, merr := jsonMarshal(req); merr == nil {
		raw = b
	}
	out, err := a.ops.SubmitEstimate(r.Context(), key, req, raw)
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/estimates/"+key+"?number="+out.Number, http.StatusSeeOther)
}

func (a *App) handleEstimateDetail(w http.ResponseWriter, r *http.Request) {
	out, err := a.ops.EstimateDetail(r.Context(), r.PathValue("key"))
	if err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	a.render(w, "estimate-detail", map[string]any{"Key": r.PathValue("key"), "Outcome": out})
}

func (a *App) handleApprovalRequest(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	key := r.PathValue("key")
	// The estimate must exist before approval can be requested.
	if _, err := a.ops.EstimateDetail(r.Context(), key); err != nil {
		fail(w, err, http.StatusNotFound)
		return
	}
	// The approval workflow re-prices deterministically from the
	// submitted request; contact + summary come from the form.
	addr := r.FormValue("address")
	if addr == "" {
		fail(w, errBad("address required"), http.StatusBadRequest)
		return
	}
	sqft, _ := strconv.ParseInt(r.FormValue("sqft"), 10, 64)
	bedrooms, _ := strconv.Atoi(r.FormValue("bedrooms"))
	_, apprID, err := a.ops.RequestApproval(r.Context(), approval.Estimate{
		Key: key, To: r.FormValue("to"), Summary: r.FormValue("summary"),
		Request: pricing.PriceRequest{
			Address: addr, Type: r.FormValue("type"),
			Sqft: sqft, Bedrooms: bedrooms,
			Premium: r.FormValue("premium") == "on",
		},
	})
	if err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/approvals?started="+apprID, http.StatusSeeOther)
}

// --- approvals ---

func (a *App) handleApprovals(w http.ResponseWriter, r *http.Request) {
	items, err := a.ops.ListInbox(r.Context(), 100)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	a.render(w, "approvals", items)
}

func (a *App) handleDecide(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	approved := r.FormValue("verdict") == "approve"
	if err := a.ops.DecideEstimate(r.Context(), r.PathValue("id"), approved, r.FormValue("note")); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/approvals", http.StatusSeeOther)
}

// --- imports ---

func (a *App) handleImports(w http.ResponseWriter, r *http.Request) {
	list, err := a.ops.ListContacts(r.Context(), 100)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	a.render(w, "imports", list)
}

func (a *App) handleImport(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	batchID := r.FormValue("batch")
	var list []contacts.Contact
	if err := jsonUnmarshal([]byte(r.FormValue("payload")), &list); err != nil {
		fail(w, errBad("payload must be a JSON contact array"), http.StatusBadRequest)
		return
	}
	if _, err := a.ops.ImportContacts(r.Context(), batchID, list, defaultBatchPolicy()); err != nil {
		fail(w, err, http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/imports", http.StatusSeeOther)
}

// --- receipts ---

func (a *App) handleReceipts(w http.ResponseWriter, r *http.Request) {
	recs, err := a.ops.ListReceipts(r.Context(), r.URL.Query().Get("key"), 100)
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	a.render(w, "receipts", recs)
}

// --- webhook (machine ingress; bearer token, no session) ---

func (a *App) handleWebhookLead(w http.ResponseWriter, r *http.Request) {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || h[:len(prefix)] != prefix {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if subtle.ConstantTimeCompare([]byte(h[len(prefix):]), []byte(a.whToken)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	tenant := r.Header.Get("X-Tenant")
	if tenant == "" {
		http.Error(w, "X-Tenant required", http.StatusBadRequest)
		return
	}
	var l lead.Lead
	if err := jsonDecode(r, &l); err != nil {
		http.Error(w, "invalid JSON lead", http.StatusBadRequest)
		return
	}
	ctx := identity.WithIdentity(r.Context(), identity.Identity{
		Tenant: tenant, Principal: "webhook",
	})
	created, err := a.ops.CreateLead(ctx, l)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":` + strconv.Quote(created.ID) + `}`))
}
