package adapters

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// FakeEndpoint is a deterministic HTTPS webhook receiver for tests:
// verifies HMAC signatures, journals deliveries, deduplicates by the
// idempotency key (the receiver side of the webhook contract —
// duplicates are acknowledged, never re-applied), and serves scripted
// behaviors (status codes, hangs, oversize bodies). Self-signed TLS
// with an exposed CA pool so sender verification is genuinely tested.
type FakeEndpoint struct {
	t      *testing.T
	Key    []byte
	Server *httptest.Server
	Roots  *x509.CertPool

	mu       sync.Mutex
	Received []ReceivedDelivery
	applied  map[string]bool
	// Behavior scripts the next responses (pop FIFO; default 200).
	Behavior []EndpointBehavior
	// Hang makes the handler sleep (for timeout tests).
	Hang time.Duration
	// Oversize makes the handler answer with a >1MiB body.
	Oversize bool
}

// ReceivedDelivery journals one delivery. Duplicate marks a verified
// redelivery the receiver acknowledged without re-applying (key
// already applied): applied-once proofs count !Duplicate entries.
type ReceivedDelivery struct {
	Envelope  WebhookEnvelope
	Key       string
	Verified  bool
	Duplicate bool
}

// EndpointBehavior scripts one response.
type EndpointBehavior struct {
	Status int
	Body   string
}

// NewFakeEndpoint starts the TLS test server (caller defers Close).
func NewFakeEndpoint(t *testing.T, key []byte) *FakeEndpoint {
	t.Helper()
	fe := &FakeEndpoint{t: t, Key: key, applied: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", fe.handle)
	fe.Server = httptest.NewTLSServer(mux)
	t.Cleanup(fe.Server.Close)
	pool := x509.NewCertPool()
	for _, c := range fe.Server.TLS.Certificates {
		if len(c.Certificate) == 0 {
			continue
		}
		parsed, err := x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		pool.AddCert(parsed)
	}
	fe.Roots = pool
	return fe
}

func (fe *FakeEndpoint) handle(w http.ResponseWriter, r *http.Request) {
	if fe.Hang > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(fe.Hang):
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, WebhookMaxBody+16))
	var env WebhookEnvelope
	_ = json.Unmarshal(raw, &env)
	mac := hmac.New(sha256.New, fe.Key)
	mac.Write([]byte(r.Header.Get(WebhookTimeHeader) + "." + string(raw)))
	verified := hmac.Equal([]byte(mustHex(r.Header.Get(WebhookSigHeader))), mac.Sum(nil))
	fe.mu.Lock()
	dkey := r.Header.Get(WebhookKeyHeader)
	dup := verified && dkey != "" && fe.applied[dkey]
	if verified && dkey != "" && !dup {
		fe.applied[dkey] = true
	}
	fe.Received = append(fe.Received, ReceivedDelivery{Envelope: env, Key: dkey, Verified: verified, Duplicate: dup})
	if dup {
		fe.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"duplicate":true}`))
		return
	}
	behavior := EndpointBehavior{Status: http.StatusOK}
	if len(fe.Behavior) > 0 {
		behavior = fe.Behavior[0]
		fe.Behavior = fe.Behavior[1:]
	}
	fe.mu.Unlock()
	if fe.Oversize {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, WebhookMaxBody+8))
		return
	}
	w.WriteHeader(behavior.Status)
	_, _ = w.Write([]byte(behavior.Body))
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		return []byte{0}
	}
	return b
}

// Deliveries snapshots the journal under lock.
func (fe *FakeEndpoint) Deliveries() []ReceivedDelivery {
	fe.mu.Lock()
	defer fe.mu.Unlock()
	return append([]ReceivedDelivery(nil), fe.Received...)
}

// TLSServer exposes the *httptest.Server for URL + client checks.
func (fe *FakeEndpoint) TLSServer() *httptest.Server { return fe.Server }
