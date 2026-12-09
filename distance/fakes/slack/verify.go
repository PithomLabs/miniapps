package slack

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strconv"
	"time"
)

// FreshnessWindow is the A-05 replay shield: |now - timestamp| > 5m rejects.
const FreshnessWindow = 5 * time.Minute

// MaxBodyBytes caps inbound bodies (A-14: 1 MiB, else 413).
const MaxBodyBytes = 1 << 20

var (
	ErrStaleBody      = errors.New("slack: timestamp outside freshness window")
	ErrBadSignature   = errors.New("slack: signature mismatch")
	ErrMalformed      = errors.New("slack: malformed timestamp or signature")
	ErrBodyTooLarge   = errors.New("slack: body exceeds 1 MiB")
	ErrMissingHeaders = errors.New("slack: missing signature headers")
)

// Verifier checks Slack request authenticity per A-05. Secret is the
// app signing secret (server-side custody only; never logged).
type Verifier struct {
	Secret string
	// Now overrides the clock in tests (nil = time.Now, UTC).
	Now func() time.Time
}

func (v Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now().UTC()
	}
	return time.Now().UTC()
}

// Verify authenticates one inbound request. ts and sig are the raw
// X-Slack-Request-Timestamp / X-Slack-Signature header values; body
// is the exact raw request bytes. Verification precedes ALL parsing
// (A-05 consequences): failures carry no Core side effects.
func (v Verifier) Verify(ts, sig string, body []byte) error {
	if ts == "" || sig == "" {
		return ErrMissingHeaders
	}
	if len(body) > MaxBodyBytes {
		return ErrBodyTooLarge
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ErrMalformed
	}
	// Freshness BEFORE crypto (cheap reject; clock-skew tolerance is 0 —
	// the window itself covers skew per A-05).
	dt := v.now().Unix() - sec
	if dt < 0 {
		dt = -dt
	}
	if dt > int64(FreshnessWindow/time.Second) {
		return ErrStaleBody
	}
	mac := hmac.New(sha256.New, []byte(v.Secret))
	mac.Write([]byte("v0:"))
	mac.Write([]byte(ts))
	mac.Write([]byte(":"))
	mac.Write(body)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(want)) != 1 {
		return ErrBadSignature
	}
	return nil
}
