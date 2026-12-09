// Package providerkit: implementation. Outbound HTTP boundary;
// see doc.go for the contract.
package providerkit

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// Error is a normalized provider failure: status + retryability +
// ambiguity + scrubbed detail. Provider response bodies never
// appear here.
//
// Ambiguous means the provider MAY HAVE accepted the request (no
// usable response arrived). Ambiguous outcomes must route through
// UNKNOWN + reconcile — never blind retry-as-failed. Invariant:
// Ambiguous always implies !Retryable (retryability guides
// backoff for definite failures; safety comes from idempotency
// keys, which every mutating call must carry).
type Error struct {
	Status    int
	Retryable bool
	Ambiguous bool
	Code      string
}

func (e *Error) Error() string {
	return fmt.Sprintf("provider: status %d retryable=%v ambiguous=%v code=%s",
		e.Status, e.Retryable, e.Ambiguous, e.Code)
}

// Ambiguous reports whether err may hide provider acceptance.
// Nil is never ambiguous; *Error answers from its flag; any other
// shape defaults ambiguous (fail-safe: an unrecognized error must
// never be recorded as definitely-failed).
func Ambiguous(err error) bool {
	if err == nil {
		return false
	}
	var perr *Error
	if errors.As(err, &perr) {
		return perr.Ambiguous
	}
	return true
}

// DeliveryState is a provider-reported past-delivery outcome.
type DeliveryState string

const (
	// DeliveryConfirmed: the provider accepted the delivery.
	DeliveryConfirmed DeliveryState = "confirmed"
	// DeliveryFailed: the provider positively rejected it.
	DeliveryFailed DeliveryState = "failed"
	// DeliveryUnknown: the provider cannot say (or has no
	// record): hold for operator retry, never blind-resend.
	DeliveryUnknown DeliveryState = "unknown"
)

// Sender is the effect-adapter contract for keyed, reconcilable
// provider deliveries. Every send carries the caller's stable
// idempotency key (one per logical effect): providers dedupe on
// it, and Query resolves ambiguity by it after UNKNOWN outcomes.
// Send errors classify via Ambiguous: definite failures journal
// FAILED; ambiguous ones journal UNKNOWN + reconcile.
type Sender interface {
	// Issue sends once under key, returning the provider ref.
	Issue(ctx context.Context, to, subject, body, key string) (string, error)
	// Query resolves a past delivery by its idempotency key.
	// Unknown keys report DeliveryUnknown — never an error —
	// so missing provider state reads as inconclusive.
	Query(ctx context.Context, key string) (DeliveryState, string, error)
}

// ClientConfig tunes a Client.
type ClientConfig struct {
	// Timeout bounds the whole call (required, > 0).
	Timeout time.Duration
	// MaxBodyBytes caps response reads (required, > 0).
	MaxBodyBytes int64
	// HTTP is the transport (nil = http.DefaultClient).
	HTTP *http.Client
}

// Client calls providers with normalization, bounds, and no leaks.
type Client struct {
	cfg  ClientConfig
	http *http.Client
}

// NewClient validates config (fail-fast: timeout and bound required).
func NewClient(cfg ClientConfig) *Client {
	if cfg.Timeout <= 0 {
		panic("providerkit: Timeout required")
	}
	if cfg.MaxBodyBytes <= 0 {
		panic("providerkit: MaxBodyBytes required")
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{cfg: cfg, http: hc}
}

// GetJSON GETs url with headers and decodes a JSON object into out
// (which must be a pointer). Non-2xx normalizes to *Error.
func (c *Client) GetJSON(ctx context.Context, url string, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		// Pre-dispatch: nothing was ever sent (definite).
		return &Error{Code: "request"}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.do(req, out)
}

// PostJSON POSTs body as JSON with the same semantics as GetJSON.
func (c *Client) PostJSON(ctx context.Context, url string, headers map[string]string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		// Pre-dispatch: nothing was ever sent (definite).
		return &Error{Code: "marshal"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		// Pre-dispatch: nothing was ever sent (definite).
		return &Error{Code: "request"}
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	ctx, cancel := context.WithTimeout(req.Context(), c.cfg.Timeout)
	defer cancel()
	req = req.WithContext(ctx)
	resp, err := c.http.Do(req)
	if err != nil {
		return classifyTransport(err)
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, c.cfg.MaxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		// Status arrived, body unreadable: classify by status.
		// 2xx accepted (ambiguous: confirmation detail lost,
		// reconcile proves it); errors are definite rejections.
		if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
			return &Error{Status: resp.StatusCode, Code: "read", Ambiguous: true}
		}
		return normalizeStatus(resp.StatusCode, raw)
	}
	if int64(len(raw)) > c.cfg.MaxBodyBytes {
		if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
			return &Error{Status: resp.StatusCode, Code: "oversize", Ambiguous: true}
		}
		return normalizeStatus(resp.StatusCode, raw)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return normalizeStatus(resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(out); err != nil {
		// 2xx accepted but detail undecodable: ambiguous (the
		// status proves acceptance; reconcile recovers detail).
		return &Error{Status: resp.StatusCode, Code: "decode", Ambiguous: true}
	}
	return nil
}

// classifyTransport maps Do errors to definite-vs-ambiguous.
// Definite ONLY on positive proof nothing was accepted: DNS
// resolution failure and connection refusal (both pre-dispatch).
// Everything else — timeouts, resets, EOFs, caller cancellation,
// TLS failures — is ambiguous (dispatch may have started), by
// conservative design: over-ambiguity costs a reconcile round;
// under-ambiguity double-charges.
func classifyTransport(err error) *Error {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return &Error{Code: "dns"}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return &Error{Code: "refused"}
	}
	return &Error{Retryable: false, Ambiguous: true, Code: "transport"}
}

// normalizeStatus maps status codes to retryability without
// echoing provider bodies. 429/5xx (except 501) are retryable;
// 4xx are caller faults.
func normalizeStatus(status int, body []byte) *Error {
	code := "error"
	// Best-effort machine code extraction from a JSON envelope;
	// bodies themselves never propagate.
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil && env.Error.Code != "" {
		code = env.Error.Code
	}
	switch {
	case status == http.StatusTooManyRequests:
		return &Error{Status: status, Retryable: true, Code: code}
	case status >= 500 && status != http.StatusNotImplemented:
		return &Error{Status: status, Retryable: true, Code: code}
	default:
		return &Error{Status: status, Retryable: false, Code: code}
	}
}

// Webhook signature scheme: "sha256=<hex(hmac-sha256(secret, body))>".
const webhookPrefix = "sha256="

// VerifyWebhook authenticates a webhook body (constant-time
// compare). Any malformed input fails closed.
func VerifyWebhook(secret, body []byte, signature string) error {
	if len(secret) == 0 || !strings.HasPrefix(signature, webhookPrefix) {
		return errors.New("providerkit: bad webhook signature")
	}
	wantMAC := hmac.New(sha256.New, secret)
	wantMAC.Write(body)
	want := hex.EncodeToString(wantMAC.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(signature, webhookPrefix)), []byte(want)) != 1 {
		return errors.New("providerkit: bad webhook signature")
	}
	return nil
}
