package slack

import (
	"errors"
	"fmt"
	"sync"
)

// Event is one scripted inbound Slack event (A-14 inbound vocabulary).
type Event struct {
	Type      string // "url_verification" | "message.im" | "app_mention"
	TeamID    string
	Channel   string
	User      string
	Text      string
	Timestamp string // Slack ts, e.g. "1700000000.000100"
	ThreadTS  string // empty for top-level
	EventID   string // event_id for dedup drills
	Challenge string // url_verification only
	BotID     string // set for self/bot events (loop-shield drills)
}

// SentMessage is one outbound send (A-14 outbound vocabulary).
type SentMessage struct {
	Channel  string
	ThreadTS string
	Body     string
	// TS is the fake provider timestamp assigned on success.
	TS string
}

// SendOutcome scripts one send result.
type SendOutcome int

const (
	// SendOK records the send and assigns a TS.
	SendOK SendOutcome = iota
	// SendTimeout simulates provider ambiguity (UNKNOWN drill input).
	SendTimeout
	// SendDenied simulates a connector refusal.
	SendDenied
)

var (
	ErrSendTimeout = errors.New("slack fake: send timeout (ambiguous)")
	ErrSendDenied  = errors.New("slack fake: send denied")
)

// Fake is a deterministic in-process Slack double: scripted inbound
// events plus a journaling outbound sender. Zero network. Safe for
// concurrent use; journals preserve call order.
type Fake struct {
	mu sync.Mutex
	// Events feeds Recv in order; empty + DrainedErr unset means block-free EOF.
	Events []Event
	// Sends journals every Send call (including failed ones, TS empty).
	Sends []SentMessage
	// SendScript programs per-call outcomes (default all SendOK).
	SendScript []SendOutcome
	nextTS     int
}

// Recv returns the next scripted event. ok=false when the script is
// exhausted (callers treat as clean EOF, never an error).
func (f *Fake) Recv() (ev Event, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Events) == 0 {
		return Event{}, false
	}
	ev = f.Events[0]
	f.Events = f.Events[1:]
	return ev, true
}

// Send journals a message and applies the next scripted outcome.
func (f *Fake) Send(channel, threadTS, body string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	outcome := SendOK
	if len(f.SendScript) > 0 {
		outcome = f.SendScript[0]
		f.SendScript = f.SendScript[1:]
	}
	m := SentMessage{Channel: channel, ThreadTS: threadTS, Body: body}
	switch outcome {
	case SendTimeout:
		f.Sends = append(f.Sends, m)
		return "", ErrSendTimeout
	case SendDenied:
		f.Sends = append(f.Sends, m)
		return "", ErrSendDenied
	default:
		f.nextTS++
		m.TS = fmt.Sprintf("1700000000.%06d", f.nextTS)
		f.Sends = append(f.Sends, m)
		return m.TS, nil
	}
}

// Journal returns a copy of all sends in call order.
func (f *Fake) Journal() []SentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]SentMessage, len(f.Sends))
	copy(out, f.Sends)
	return out
}
