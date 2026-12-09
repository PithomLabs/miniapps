package slack

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testVerifier() (Verifier, time.Time) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	return Verifier{Secret: "test-signing-secret", Now: func() time.Time { return now }}, now
}

func sign(secret, ts, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write([]byte(body))
	return "v0=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyAcceptsValid(t *testing.T) {
	v, now := testVerifier()
	ts := strconv.FormatInt(now.Unix(), 10)
	body := `{"type":"event_callback","event_id":"Ev1"}`
	if err := v.Verify(ts, sign(v.Secret, ts, body), []byte(body)); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
}

func TestVerifyRejects(t *testing.T) {
	v, now := testVerifier()
	n := now.Unix()
	ts, past, future, edge := strconv.FormatInt(n, 10),
		strconv.FormatInt(n-301, 10), strconv.FormatInt(n+301, 10),
		strconv.FormatInt(n+300, 10)
	body := `{"type":"event_callback"}`
	good := sign(v.Secret, ts, body)
	cases := []struct {
		name string
		ts   string
		sig  string
		body string
		want error
	}{
		{"stale-past", past, good, body, ErrStaleBody},
		{"stale-future", future, good, body, ErrStaleBody},
		{"boundary-ok", edge, sign(v.Secret, edge, body), body, nil},
		{"bad-sig", ts, "v0=" + strings.Repeat("0", 64), body, ErrBadSignature},
		{"sig-one-bit", ts, flipLast(good), body, ErrBadSignature},
		{"wrong-body", ts, sign(v.Secret, ts, body+"x"), body, ErrBadSignature},
		{"bad-ts", "not-a-number", good, body, ErrMalformed},
		{"missing-ts", "", good, body, ErrMissingHeaders},
		{"missing-sig", ts, "", body, ErrMissingHeaders},
		{"oversize", ts, good, strings.Repeat("x", MaxBodyBytes+1), ErrBodyTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := v.Verify(c.ts, c.sig, []byte(c.body))
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

func flipLast(s string) string {
	b := []byte(s)
	b[len(b)-1] ^= 1
	return string(b)
}

func TestFakeScriptAndJournal(t *testing.T) {
	f := &Fake{
		Events: []Event{
			{Type: "url_verification", Challenge: "abc"},
			{Type: "message.im", Channel: "D1", User: "U1", Text: "hi", EventID: "Ev1"},
			{Type: "message.im", Channel: "D1", User: "U1", Text: "hi", EventID: "Ev1"},
		},
		SendScript: []SendOutcome{SendOK, SendTimeout, SendDenied},
	}
	var got []string
	for {
		ev, ok := f.Recv()
		if !ok {
			break
		}
		got = append(got, ev.Type+":"+ev.EventID)
	}
	if len(got) != 3 || got[1] != got[2] {
		t.Fatalf("script replay wrong: %v", got)
	}
	ts, err := f.Send("D1", "", "hello")
	if err != nil || ts == "" {
		t.Fatalf("send ok: %v %q", err, ts)
	}
	if _, err := f.Send("D1", "", "x"); !errors.Is(err, ErrSendTimeout) {
		t.Fatalf("want timeout, got %v", err)
	}
	if _, err := f.Send("D1", "", "x"); !errors.Is(err, ErrSendDenied) {
		t.Fatalf("want denied, got %v", err)
	}
	j := f.Journal()
	if len(j) != 3 || j[0].TS == "" || j[1].TS != "" || j[2].Body != "x" {
		t.Fatalf("journal wrong: %+v", j)
	}
	// Default script: all OK with unique TS.
	f2 := &Fake{}
	a, _ := f2.Send("C", "", "1")
	b, _ := f2.Send("C", "", "2")
	if a == b {
		t.Fatalf("duplicate TS %q", a)
	}
}
