package adapters

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/PithomLabs/miniapps/distance/core/worker"
	"github.com/PithomLabs/miniapps/distance/db/store"
)

// Webhook hardening (D-P4-07, R3): allowlisted hosts, HTTPS only, no
// userinfo, no redirects (blocks allowlist bypass), mandatory TLS
// verification against pinned roots, HMAC-signed envelopes, bounded
// responses, strict timeouts, idempotency keys, classified retries.
// Ambiguous outcomes (timeout after connect) return UNKNOWN — never
// blind retry, never silent success.
//
// Receiver contract (R4, binding on live receivers): delivery
// correctness depends on the RECEIVER deduplicating by the
// X-Distance-Key header — same key redelivered MUST be acknowledged
// without re-applying. Transmitting the header is not the proof;
// genuine receiver-side dedup is (the fake endpoint implements it;
// live providers must be vetted against it before P6 integration).
// Post-fence-check adoption races are closed ONLY by this contract
// plus reconciliation (see the ADR-0001 remediation amendment).
const (
	WebhookTimeout     = 10 * time.Second
	WebhookMaxBody     = 1 << 20 // 1 MiB cap on request + response each
	WebhookSigHeader   = "X-Distance-Signature"
	WebhookTimeHeader  = "X-Distance-Timestamp"
	WebhookKeyHeader   = "X-Distance-Key"
	WebhookBodyVersion = "webhook/v1"
)

// WebhookEnvelope is the typed outbound shape (P6 wires real bodies;
// P4 proves delivery mechanics with bound digests).
type WebhookEnvelope struct {
	Version    string `json:"version"`
	Tenant     string `json:"tenant"`
	NotifyID   string `json:"notification_id"`
	Dest       string `json:"dest"`
	BodyDigest string `json:"body_digest"`
	SentAt     string `json:"sent_at"`
}

// WebhookSender implements worker.NotificationSender with the full
// hardening battery. SigningKey is Core-held configuration (never in
// job args, envelopes, or logs — proven by test).
type WebhookSender struct {
	Store *store.Store
	// AllowedHosts gates destinations (exact host match, no suffix
	// games). Tests pin 127.0.0.1; production pins real hosts.
	AllowedHosts []string
	// SigningKey HMACs (timestamp + "." + body). Required.
	SigningKey []byte
	// Roots pins TLS trust (nil = host roots; tests pin the fake CA).
	Roots *x509.CertPool
	// Timeout bounds one delivery (0 = default).
	Timeout time.Duration
	// Now supplies timestamps (nil = wall clock; tests pin it).
	Now func() time.Time
}

// Compile-time seam conformance.
var _ worker.NotificationSender = (*WebhookSender)(nil)

func (s *WebhookSender) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return WebhookTimeout
}

func (s *WebhookSender) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Send implements worker.NotificationSender.
func (s *WebhookSender) Send(ctx context.Context, tenant string, n *store.Notification) (worker.SendOutcome, error) {
	fail := func(ref string) (worker.SendOutcome, error) {
		return worker.SendOutcome{Status: "failed", ProviderRef: ref}, nil
	}
	if len(s.SigningKey) == 0 {
		return fail("unsigned-sender-misconfigured")
	}
	u, err := s.allowURL(n.Dest)
	if err != nil {
		return fail("dest-rejected:" + err.Error())
	}
	env := WebhookEnvelope{
		Version: WebhookBodyVersion, Tenant: tenant, NotifyID: n.ID,
		Dest: n.Dest, BodyDigest: n.BodyDigest, SentAt: s.now().Format(time.RFC3339),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return fail("envelope-encode-failed")
	}
	if len(raw) > WebhookMaxBody {
		return fail("envelope-too-large")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if err != nil {
		return fail("request-build-failed")
	}
	ts := s.now().Format(time.RFC3339)
	mac := hmac.New(sha256.New, s.SigningKey)
	mac.Write([]byte(ts + "." + string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(WebhookSigHeader, hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set(WebhookTimeHeader, ts)
	req.Header.Set(WebhookKeyHeader, n.ID)
	client := &http.Client{
		Timeout: s.timeout(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("adapters: redirects refused")
		},
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: s.Roots, MinVersion: tls.VersionTLS12},
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		// Ambiguous by construction: the bytes may or may not have
		// left. UNKNOWN + reconcile — never blind retry.
		if isTimeout(err) {
			return worker.SendOutcome{Status: "unknown", ProviderRef: "timeout"}, nil
		}
		return worker.SendOutcome{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, WebhookMaxBody+1))
	if err != nil {
		return worker.SendOutcome{}, err
	}
	if len(body) > WebhookMaxBody {
		return fail("response-too-large")
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return worker.SendOutcome{Status: "delivered", ProviderRef: fmt.Sprintf("http-%d", resp.StatusCode)}, nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return worker.SendOutcome{}, fmt.Errorf("adapters: retryable status %d", resp.StatusCode)
	default:
		return fail(fmt.Sprintf("http-%d", resp.StatusCode))
	}
}

// allowURL parses and gates one destination URL.
func (s *WebhookSender) allowURL(dest string) (*url.URL, error) {
	u, err := url.Parse(dest)
	if err != nil {
		return nil, fmt.Errorf("unparseable")
	}
	// R3: HTTPS only. TLS verification cannot protect a plaintext
	// request, so the scheme gate — not the transport — enforces
	// encryption. No test exception: the fake endpoint is TLS-only.
	if u.Scheme != "https" {
		return nil, fmt.Errorf("scheme %q not allowed (https only)", u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("userinfo not allowed")
	}
	host := u.Hostname()
	for _, allow := range s.AllowedHosts {
		if host == allow {
			return u, nil
		}
	}
	return nil, fmt.Errorf("host %q not allowlisted", host)
}

func isTimeout(err error) bool {
	for err != nil {
		if te, ok := err.(interface{ Timeout() bool }); ok && te.Timeout() {
			return true
		}
		u, ok := err.(interface{ Unwrap() []error })
		if ok {
			for _, inner := range u.Unwrap() {
				if isTimeout(inner) {
					return true
				}
			}
			return false
		}
		e, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = e.Unwrap()
	}
	return false
}
