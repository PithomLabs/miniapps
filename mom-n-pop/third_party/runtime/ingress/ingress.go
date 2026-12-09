// Package ingress binds Class A operations to HTTP (plan AP1-A-02).
// Provided CONVENIENCE, not the only path: Miniapps may build custom
// ingress over execa.Invoke* (the executor is transport-free). POST
// with a JSON body for both Query and Command (uniform; GET query-
// param decoding is out of scope). Identity comes from a Miniapp-
// wired resolver (session cookie, token, test stub — the adapter
// never invents tenant/principal).
//
// Status contract (engine convention v1, documented not v3-mandated):
// resolver failure → 401; wrong method → 405; malformed body → 400;
// oversized body → 413; ErrDenied → 403; ErrConflict → 409;
// business/handler error → 422 (definite semantic failure — the
// engine worked, the business rejected); ErrTimeout → 504;
// ErrUnavailable → 503; ErrInternal → 500. Success → 200 with
// the bare JSON result (errors use {"error": msg,
// "request_id": id}). Request bodies cap at MaxBodyBytes
// (exactly one JSON value; trailing non-whitespace rejected —
// M-09). Error text is sanitized: infra failures get stable
// messages, business text passes redacted, diagnostics log
// server-side with the request ID (M-10 — never raw
// PG/business internals to clients).
package ingress

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/PithomLabs/miniapp-studio/runtime/execa"
	sdk "github.com/PithomLabs/miniapp-studio/sdk"
	"github.com/PithomLabs/miniapp-studio/secretspan"
)

// MaxBodyBytes caps request bodies (1MiB v1 — matches the result
// cap; revisited if inputs legitimately need more).
const MaxBodyBytes = 1 << 20

// IdentityResolver maps a request onto the trusted (tenant,
// principal) binding. Any error denies with 401.
type IdentityResolver func(r *http.Request) (tenant, principal string, err error)

// HandleQuery routes POST pattern → typed Query invocation.
func HandleQuery[I, O any](mux *http.ServeMux, pattern string, e *execa.Executor, op execa.QueryOp[I, O], resolve IdentityResolver) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		invoke(w, r, resolve, func(tenant, principal string, in I) (O, error) {
			// The request context IS the invocation context
			// (client disconnect cancels the tx — backpressure).
			return execa.InvokeQuery(r.Context(), e, op, tenant, principal, in)
		})
	})
}

// HandleCommand routes POST pattern → typed Command invocation.
func HandleCommand[I, O any](mux *http.ServeMux, pattern string, e *execa.Executor, op execa.CommandOp[I, O], resolve IdentityResolver) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		invoke(w, r, resolve, func(tenant, principal string, in I) (O, error) {
			return execa.InvokeCommand(r.Context(), e, op, tenant, principal, in)
		})
	})
}

func invoke[I, O any](w http.ResponseWriter, r *http.Request, resolve IdentityResolver,
	call func(tenant, principal string, in I) (O, error),
) {
	reqID := newRequestID()
	fail := func(code int, msg string, detail error) {
		// M-10: clients get stable sanitized messages (business
		// text redacted, never raw); diagnostic detail goes to
		// the ops log only, redacted, correlated by request ID.
		if detail != nil {
			slog.Error("ingress request failed",
				"request_id", reqID, "status", code,
				"detail", secretspan.RedactSpans(detail.Error()))
		}
		writeErr(w, code, msg, reqID)
	}
	if r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed, "POST only", nil)
		return
	}
	tenant, principal, err := resolve(r)
	if err != nil || tenant == "" || principal == "" {
		fail(http.StatusUnauthorized, "unknown identity", err)
		return
	}
	var in I
	if r.ContentLength != 0 {
		// M-09 strictness (no silent truncation, no multi-
		// value first-wins): bounded read (max+1 detects
		// overflow), then exactly one JSON value with no
		// trailing non-whitespace.
		body, rerr := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
		if rerr != nil {
			fail(http.StatusBadRequest, "malformed body", rerr)
			return
		}
		if len(body) > MaxBodyBytes {
			fail(http.StatusRequestEntityTooLarge, "body too large", nil)
			return
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		if derr := dec.Decode(&in); derr != nil {
			fail(http.StatusBadRequest, "malformed body", derr)
			return
		}
		var extra any
		if derr := dec.Decode(&extra); derr != io.EOF {
			fail(http.StatusBadRequest, "malformed body", derr)
			return
		}
	}
	out, err := call(tenant, principal, in)
	if err != nil {
		fail(statusFor(err), sanitizeMessage(err), err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}

// sanitizeMessage maps errors to client-safe text (M-10):
// infra failures get STABLE messages (no PG/business detail
// leaks — schema, keys, and row values stay server-side);
// definite business failures pass their authored message
// through credential-span redaction (user-facing by design,
// secret shapes stripped as defense in depth).
func sanitizeMessage(err error) string {
	var biz *sdk.BusinessError
	if errors.As(err, &biz) {
		return secretspan.RedactSpans(biz.Err.Error())
	}
	switch statusFor(err) {
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusConflict:
		return "conflict"
	case http.StatusGatewayTimeout:
		return "timeout"
	case http.StatusServiceUnavailable:
		return "unavailable"
	case http.StatusInternalServerError:
		return "internal error"
	default:
		// Unclassified (422 business-default): authored text
		// is user-facing, but never raw — redact defense.
		return secretspan.RedactSpans(err.Error())
	}
}

// newRequestID mints an opaque correlation ID (16 hex chars).
func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(b[:])
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, execa.ErrDenied):
		return http.StatusForbidden
	case errors.Is(err, execa.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, execa.ErrTimeout):
		return http.StatusGatewayTimeout
	case errors.Is(err, execa.ErrUnavailable):
		return http.StatusServiceUnavailable
	case errors.Is(err, execa.ErrInternal):
		return http.StatusInternalServerError
	default:
		return http.StatusUnprocessableEntity // definite business failure
	}
}

func writeErr(w http.ResponseWriter, code int, msg, reqID string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "request_id": reqID})
}
