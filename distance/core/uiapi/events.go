package uiapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// SSE projection tuning: poll cadence bounds update latency;
// batch cap bounds one poll; heartbeat keeps intermediaries from
// idling the stream out.
const (
	ssePollEvery  = 500 * time.Millisecond
	sseBatchCap   = 50
	sseHeartbeat  = 15 * time.Second
	sseZeroCursor = "m=;r="
)

// eventCursor positions both halves of the projection: messages
// (created_at, id) and runs (updated_at, id). Wire form:
// m=<RFC3339Nano>|<id>;r=<RFC3339Nano>|<id> (empty halves = beginning).
type eventCursor struct {
	msgAt time.Time
	msgID string
	runAt time.Time
	runID string
}

func parseCursor(raw string) eventCursor {
	var c eventCursor
	if raw == "" {
		return c
	}
	for _, half := range strings.Split(raw, ";") {
		kv := strings.SplitN(half, "=", 2)
		if len(kv) != 2 {
			continue
		}
		ts, id, _ := strings.Cut(kv[1], "|")
		t, err := time.Parse(time.RFC3339Nano, ts)
		if ts != "" && err != nil {
			continue
		}
		switch kv[0] {
		case "m":
			c.msgAt, c.msgID = t, id
		case "r":
			c.runAt, c.runID = t, id
		}
	}
	return c
}

func (c eventCursor) String() string {
	return "m=" + c.msgAt.UTC().Format(time.RFC3339Nano) + "|" + c.msgID +
		";r=" + c.runAt.UTC().Format(time.RFC3339Nano) + "|" + c.runID
}

// handleEvents streams durable conversation events (messages +
// run summaries) as SSE. Resume: Last-Event-ID (EventSource sends
// it natively) or ?cursor=. A garbage cursor restarts from the
// beginning (same-conversation, already-authorized data —
// self-healing, never a retry loop). The stream is a pure read
// projection: no writes, no new persistence of any kind.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, ErrCodeValidation, "method")
		return
	}
	if !s.authorize(w, r) {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, ErrCodeValidation, "conversation required")
		return
	}
	if _, err := s.store.GetConversation(r.Context(), s.tenant, id); err != nil {
		writeError(w, http.StatusNotFound, ErrCodeNotFound, "no such conversation")
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, ErrCodeInternal, "streaming unsupported")
		return
	}
	cur := r.Header.Get("Last-Event-ID")
	if q := r.URL.Query().Get("cursor"); q != "" {
		cur = q
	}
	pos := parseCursor(cur)
	if cur != "" && pos == (eventCursor{}) && cur != sseZeroCursor {
		// Garbage cursor: restart from the beginning (documented,
		// tested). The zero value already means beginning.
		pos = eventCursor{}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, ": connected %s\n\n", pos.String())
	fl.Flush()

	ctx := r.Context()
	poll := time.NewTicker(ssePollEvery)
	defer poll.Stop()
	beat := time.NewTicker(sseHeartbeat)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			fl.Flush()
		case <-poll.C:
			msgs, err := s.store.ListMessagesAfter(ctx, s.tenant, id, pos.msgAt, pos.msgID, sseBatchCap)
			if err != nil {
				return // DB error mid-stream: close; client resumes.
			}
			runs, err := s.store.ListAgentRunsAfter(ctx, s.tenant, id, pos.runAt, pos.runID, sseBatchCap)
			if err != nil {
				return
			}
			for _, m := range msgs {
				pos.msgAt, pos.msgID = m.CreatedAt, m.ID
				_ = emit(fl, w, pos.String(), "message", messageDTO{
					ID: m.ID, Direction: m.Direction, Body: m.Body,
					SentAt:      m.SentAt.UTC().Format(time.RFC3339Nano),
					Status:      m.Status,
					ProposalRef: m.ProposalRef,
					CreatedAt:   m.CreatedAt.UTC().Format(time.RFC3339Nano),
				})
			}
			for _, rn := range runs {
				pos.runAt, pos.runID = rn.UpdatedAt, rn.ID
				_ = emit(fl, w, pos.String(), "run", runDTO{
					ID: rn.ID, Status: rn.Status, Reason: rn.StopReason,
					UpdatedAt: rn.UpdatedAt.UTC().Format(time.RFC3339Nano),
				})
			}
		}
	}
}

// emit writes one SSE event (id + type + JSON data); newlines in
// data are frame-split per the SSE spec (strings.ReplaceAll on the
// encoded JSON is safe: JSON has no raw newlines except inside
// strings, where \n is already escaped — but bodies arrive here
// pre-encoded, so split defensively anyway).
func emit(fl http.Flusher, w http.ResponseWriter, id, typ string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data := strings.ReplaceAll(string(raw), "\n", "\ndata: ")
	_, err = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", id, typ, data)
	fl.Flush()
	return err
}
