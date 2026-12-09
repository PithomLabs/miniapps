package execb

// Schedule + webhook triggers (plan AP1-B-02, v3 §3.4/§13): River
// periodic fires and authenticated webhook deliveries converge
// onto StartDetached. Authority model (uniform, no special trigger
// authority): triggers are PRINCIPALS ("trigger:"+id) holding
// ordinary start-grants; revoking the grant disables the trigger.
// Occurrence identity is structural (fire timestamp / delivery
// ID) and DOMINATES execution identity (StartDetached ignores
// the callee key for triggers): distinct fires are distinct
// executions unconditionally; same-occurrence replays converge
// (same payload) or conflict with 409 (divergent payload).

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
)

// targetDecoder resolves the input decoder for a Job, Batch, or
// Flow target (webhook bodies decode identically for all
// classes; flows decode with the LATEST version — new starts
// always run latest, never an old pin).
func targetDecoder(h *Host, target string) (func(json.RawMessage) (any, error), bool) {
	if b, ok := h.ops[target]; ok {
		return b.decode, true
	}
	if b, ok := h.batches[target]; ok {
		return b.decode, true
	}
	if b, ok := h.latestFlow(target); ok {
		return b.decode, true
	}
	return nil, false
}

// TriggerFireArgs is the River payload for one trigger fire (kind
// miniapp.trigger.fire). The trigger worker resolves the binding
// and calls StartDetached — the intake row (not this job) is the
// convergence record.
type TriggerFireArgs struct {
	TriggerID  string `json:"trigger_id"`
	Source     string `json:"source"` // "schedule" | "webhook"
	Tenant     string `json:"tenant"`
	Target     string `json:"target"`
	Occurrence string `json:"occurrence"`
}

// Kind is the single trigger-fire kind (routing by TriggerID).
func (TriggerFireArgs) Kind() string { return "miniapp.trigger.fire" }

type triggerBinding struct {
	id     string
	kind   string
	tenant string
	target string
}

// BindSchedule declares a schedule trigger (tenant-bound, static
// config). The River periodic loop enqueues fire jobs; the trigger
// worker starts the target per fire.
func BindSchedule(h *Host, client *river.Client[pgx.Tx], id, tenant, target string, sched river.PeriodicSchedule, inputFn func(occurrence string) (any, error)) error {
	if h == nil || client == nil {
		return fmt.Errorf("execb: host and river client required")
	}
	if id == "" || tenant == "" || target == "" || sched == nil || inputFn == nil {
		return fmt.Errorf("execb: schedule binding needs id, tenant, target, schedule, input fn")
	}
	if h.triggers == nil {
		h.triggers = map[string]triggerBinding{}
	}
	if _, dup := h.triggers[id]; dup {
		return fmt.Errorf("execb: trigger %q already bound", id)
	}
	h.triggers[id] = triggerBinding{id: id, kind: "schedule", tenant: tenant, target: target}
	h.triggerInputs[id] = inputFn
	client.PeriodicJobs().Add(river.NewPeriodicJob(sched, func() (river.JobArgs, *river.InsertOpts) {
		// Nanosecond mint (OQ-4 defect fix): wall-second mint
		// converged same-second fires (lost fire — 57 fires →
		// 29 executions measured). Occurrence is opaque
		// downstream (hashed key + caller input string), so
		// finer resolution strictly strengthens distinctness;
		// same-nanosecond pathological convergence stays
		// graceful (converge-or-409, never corruption).
		occ := fmt.Sprintf("%d", time.Now().UnixNano())
		return TriggerFireArgs{TriggerID: id, Source: "schedule", Tenant: tenant, Target: target, Occurrence: occ}, nil
	}, &river.PeriodicJobOpts{ID: "sched:" + id}))
	return nil
}

// TriggerWorker executes trigger fires: resolve binding → build
// input → StartDetached. Unknown trigger (binding removed) fails
// terminally — a fire for a deleted trigger is a wiring bug, and
// retrying it cannot help.
type TriggerWorker struct {
	river.WorkerDefaults[TriggerFireArgs]
	host *Host
	exec *execa.Executor
}

// NewTriggerWorker builds the trigger worker.
func NewTriggerWorker(host *Host, exec *execa.Executor) (*TriggerWorker, error) {
	if host == nil || exec == nil {
		return nil, fmt.Errorf("execb: host and executor required")
	}
	return &TriggerWorker{host: host, exec: exec}, nil
}

// Work fires one trigger occurrence.
func (w *TriggerWorker) Work(ctx context.Context, job *river.Job[TriggerFireArgs]) error {
	args := job.Args
	b, ok := w.host.triggers[args.TriggerID]
	if !ok {
		return river.JobCancel(fmt.Errorf("execb: unknown trigger %q (binding removed?)", args.TriggerID))
	}
	if b.tenant != args.Tenant || b.target != args.Target {
		return river.JobCancel(fmt.Errorf("execb: trigger %q args mismatch (forgery or bug)", args.TriggerID))
	}
	// F-01: trusted identity AFTER binding verification (tenant
	// from the static binding, principal is the trigger actor).
	ctx = installWorkerIdentity(ctx, b.tenant, "trigger:"+args.TriggerID)
	inputFn := w.host.triggerInputs[args.TriggerID]
	if inputFn == nil {
		return river.JobCancel(fmt.Errorf("execb: trigger %q has no input builder", args.TriggerID))
	}
	in, err := inputFn(args.Occurrence)
	if err != nil {
		return river.JobCancel(fmt.Errorf("execb: trigger %q input: %w", args.TriggerID, err))
	}
	_, err = w.exec.StartDetached(ctx, args.Tenant, args.Target, in, execa.TriggerSource{
		Kind: args.Source, TriggerID: args.TriggerID, Occurrence: args.Occurrence,
	})
	// Denied (revoked trigger) cancels THIS fire (next fire
	// re-checks — restore resumes automatically). Conflict (same
	// occurrence, divergent input) and internal (unkeyable input,
	// unbound target — deterministic operator bugs) cancel: they
	// can never succeed on retry, so redriving them would be a
	// poison loop. Only timeout/unavailable redeliver.
	if err != nil {
		if errors.Is(err, execa.ErrDenied) || errors.Is(err, execa.ErrConflict) ||
			errors.Is(err, execa.ErrInternal) {
			return river.JobCancel(err)
		}
		return err
	}
	return nil
}

// WebhookConfig binds one webhook route (static token map for B
// scope — production loads tokens from secrets; the constant-time
// compare + 401 shape are identical either way). D-04 adds the
// HMAC arm (provider callbacks — Stripe/GitHub schemes) +
// Flow targets: exactly one of Tokens/HMAC (ambiguous auth
// fails closed at bind).
type WebhookConfig struct {
	HookID   string
	Tenant   string
	Target   string
	Tokens   map[string]bool // valid bearer tokens (static in B scope)
	HMAC     *HMACConfig     // provider-signature arm (nil ⟺ bearer)
	Header   string          // occurrence header (exactly one of Header/BodyPath)
	BodyPath string          // dot-separated JSON path to occurrence string
}

// HMACConfig verifies provider webhook signatures (D-04 callback
// registry — schemes are config, not code: domain-agnostic).
// Secret is static here (tests) / secrets-loaded in production
// (same precedent as Tokens — never logged, never echoed).
type HMACConfig struct {
	Secret []byte
	// Header carries the signature ("X-Sig" style). Scheme selects
	// the construction: "plain" signs the raw body (hex, optional
	// "sha256=" prefix tolerated — GitHub shape); "timestamped"
	// signs "<unix-seconds>.<body>" with value "t=<ts>,v1=<hex>"
	// (Stripe shape) and enforces Tolerance on |now-ts|.
	Header string
	Scheme string // "plain" | "timestamped"
	// Now overrides wall-clock (tests pin time; nil ⟹ time.Now).
	Now       func() time.Time
	Tolerance time.Duration // timestamped replay window (required then)
}

// MaxWebhookBody caps webhook request bodies (1MiB, mirrors the
// ingress input cap — same rationale).
const MaxWebhookBody = 1 << 20

// HandleWebhook routes POST pattern → authenticated StartDetached.
// 202 + exec ref on success (replays converge: same ref); 401 bad/
// missing token; 400 missing occurrence or undecodable body; 409
// same-occurrence conflicting body; 405 otherwise.
func HandleWebhook(mux *http.ServeMux, pattern string, h *Host, exec *execa.Executor, cfg WebhookConfig) error {
	if mux == nil || h == nil || exec == nil {
		return fmt.Errorf("execb: mux, host, and executor required")
	}
	if cfg.HookID == "" || cfg.Tenant == "" || cfg.Target == "" {
		return fmt.Errorf("execb: webhook needs hook id, tenant, target")
	}
	if (cfg.Header == "") == (cfg.BodyPath == "") {
		return fmt.Errorf("execb: webhook needs exactly one of Header/BodyPath")
	}
	// Exactly one auth arm (ambiguous auth fails closed).
	hasTokens := len(cfg.Tokens) > 0
	hasHMAC := cfg.HMAC != nil
	if hasTokens == hasHMAC {
		return fmt.Errorf("execb: webhook needs exactly one of Tokens/HMAC")
	}
	if hasHMAC {
		if len(cfg.HMAC.Secret) == 0 || cfg.HMAC.Header == "" {
			return fmt.Errorf("execb: webhook HMAC needs secret + header")
		}
		if cfg.HMAC.Scheme != "plain" && cfg.HMAC.Scheme != "timestamped" {
			return fmt.Errorf("execb: webhook HMAC scheme %q (want plain|timestamped)", cfg.HMAC.Scheme)
		}
		if cfg.HMAC.Scheme == "timestamped" && cfg.HMAC.Tolerance <= 0 {
			return fmt.Errorf("execb: webhook timestamped HMAC needs a positive tolerance")
		}
	}
	// Job, Batch, or Flow target (decode shape identical;
	// StartDetached routes the River kind by callee class).
	decode, ok := targetDecoder(h, cfg.Target)
	if !ok {
		return fmt.Errorf("execb: webhook target %q not bound (bind the Job/Batch/Flow first)", cfg.Target)
	}
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeHookErr(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if !hasHMAC {
			if !validateBearer(cfg.Tokens, r.Header.Get("Authorization")) {
				writeHookErr(w, http.StatusUnauthorized, "unknown token")
				return
			}
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxWebhookBody+1))
		if err != nil {
			writeHookErr(w, http.StatusBadRequest, "unreadable body")
			return
		}
		if int64(len(body)) > MaxWebhookBody {
			writeHookErr(w, http.StatusBadRequest, "body too large")
			return
		}
		if hasHMAC {
			if err := verifyHMAC(cfg.HMAC, r.Header.Get(cfg.HMAC.Header), body); err != nil {
				writeHookErr(w, http.StatusUnauthorized, "bad signature")
				return
			}
		}
		var occ string
		if cfg.Header != "" {
			occ = r.Header.Get(cfg.Header)
		} else {
			occ, _ = jsonPathString(body, cfg.BodyPath)
		}
		if occ == "" {
			writeHookErr(w, http.StatusBadRequest, "missing occurrence")
			return
		}
		// Target input = body decoded through the op's bound
		// decoder (typed input for key derivation; failures are
		// terminal sender bugs → 400, never silent).
		in, err := decode(body)
		if err != nil {
			writeHookErr(w, http.StatusBadRequest, "body does not match target input")
			return
		}
		ref, err := exec.StartDetached(r.Context(), cfg.Tenant, cfg.Target, in, execa.TriggerSource{
			Kind: "webhook", TriggerID: cfg.HookID, Occurrence: occ,
		})
		if err != nil {
			if errors.Is(err, execa.ErrConflict) {
				writeHookErr(w, http.StatusConflict, err.Error())
				return
			}
			if errors.Is(err, execa.ErrDenied) {
				writeHookErr(w, http.StatusForbidden, "trigger revoked")
				return
			}
			// Internal here = operator wiring bug (target
			// bound on the host but not on the executor):
			// webhook input is typed-decode validated, so
			// key derivation cannot fail on sender input.
			// 500, not 503: retrying won't fix wiring.
			if errors.Is(err, execa.ErrInternal) {
				writeHookErr(w, http.StatusInternalServerError, "trigger misconfigured")
				return
			}
			writeHookErr(w, http.StatusServiceUnavailable, "retry later")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"ref": ref})
	})
	// Record the binding (existence = declared; revocation via grants).
	if h.triggers == nil {
		h.triggers = map[string]triggerBinding{}
	}
	h.triggers[cfg.HookID] = triggerBinding{id: cfg.HookID, kind: "webhook", tenant: cfg.Tenant, target: cfg.Target}
	return nil
}

// jsonPathString extracts a dotted-path string from JSON (objects
// only; arrays unsupported in B scope — documented).
func jsonPathString(body []byte, dotted string) (string, error) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return "", err
	}
	cur := v
	for _, part := range strings.Split(dotted, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", fmt.Errorf("not an object at %q", part)
		}
		cur, ok = m[part]
		if !ok {
			return "", fmt.Errorf("missing %q", part)
		}
	}
	s, ok := cur.(string)
	if !ok {
		return "", fmt.Errorf("not a string")
	}
	return s, nil
}

func writeHookErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// validateBearer checks a Bearer token against the valid set
// (multi-token: rotation keeps old+new valid simultaneously;
// constant-time per candidate — no early-length oracle). The
// "Bearer " scheme is REQUIRED (bare values refuse —
// fail-closed on malformed headers; B callers always send it).
func validateBearer(tokens map[string]bool, authHeader string) bool {
	token, ok := strings.CutPrefix(authHeader, "Bearer ")
	if !ok || token == "" {
		return false
	}
	for t := range tokens {
		if subtle.ConstantTimeCompare([]byte(token), []byte(t)) == 1 {
			return true
		}
	}
	return false
}

// verifyHMAC checks a provider signature (pure — unit-tested
// without a DB; failures are terminal sender bugs → 401).
func verifyHMAC(cfg *HMACConfig, sigValue string, body []byte) error {
	now := time.Now
	if cfg.Now != nil {
		now = cfg.Now
	}
	var signed []byte
	switch cfg.Scheme {
	case "plain":
		signed = body
		sigValue = strings.TrimPrefix(sigValue, "sha256=")
	case "timestamped":
		// "t=<unix>,v1=<hex>" (unknown segments ignored —
		// providers version their schemes; we pin v1).
		var ts, v1 string
		for _, seg := range strings.Split(sigValue, ",") {
			if v, ok := strings.CutPrefix(seg, "t="); ok {
				ts = v
			}
			if v, ok := strings.CutPrefix(seg, "v1="); ok {
				v1 = v
			}
		}
		if ts == "" || v1 == "" {
			return fmt.Errorf("execb: malformed timestamped signature")
		}
		sec, err := strconv.ParseInt(ts, 10, 64)
		if err != nil {
			return fmt.Errorf("execb: bad signature timestamp")
		}
		if d := now().Unix() - sec; d < 0 {
			if -d > int64(cfg.Tolerance.Seconds()) {
				return fmt.Errorf("execb: signature from the future")
			}
		} else if d > int64(cfg.Tolerance.Seconds()) {
			return fmt.Errorf("execb: stale signature (replay window passed)")
		}
		signed = []byte(ts + "." + string(body))
		sigValue = v1
	default:
		return fmt.Errorf("execb: unknown HMAC scheme %q", cfg.Scheme)
	}
	mac := hmac.New(sha256.New, cfg.Secret)
	mac.Write(signed)
	sum := mac.Sum(nil)
	sig, err := hex.DecodeString(sigValue)
	if err != nil {
		return fmt.Errorf("execb: signature not hex")
	}
	if subtle.ConstantTimeCompare(sig, sum) != 1 {
		return fmt.Errorf("execb: signature mismatch")
	}
	return nil
}
