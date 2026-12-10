package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Core DTOs (UI-side shapes of the uiapi wire; defined here, not
// imported from Core — the P5 client/server DTO precedent. The
// contract test pins every field the page renders).

// CoreMessage is one conversation message.
type CoreMessage struct {
	ID          string  `json:"id"`
	Direction   string  `json:"direction"`
	Body        string  `json:"body"`
	SentAt      string  `json:"sent_at"`
	Status      *string `json:"status,omitempty"`
	ProposalRef *string `json:"proposal_ref,omitempty"`
	CreatedAt   string  `json:"created_at"`
}

// CoreRun is one agent-run summary.
type CoreRun struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	UpdatedAt string `json:"updated_at"`
}

// CoreConversation is the full conversation read.
type CoreConversation struct {
	Conversation struct {
		ID         string `json:"id"`
		State      string `json:"state"`
		Generation int    `json:"generation"`
	} `json:"conversation"`
	Messages []CoreMessage `json:"messages"`
	Runs     []CoreRun     `json:"runs"`
}

// CoreCurrent is the current-conversation read.
type CoreCurrent struct {
	ConversationID string `json:"conversation_id"`
	State          string `json:"state"`
	Generation     int    `json:"generation"`
}

// CoreAcceptance is the message-submit result.
type CoreAcceptance struct {
	ConversationID string `json:"conversation_id"`
	MessageID      string `json:"message_id"`
	RunID          string `json:"run_id"`
	IsNew          bool   `json:"is_new"`
	Dispatched     bool   `json:"dispatched"`
}

// DemoRequest is one service request (Class A read shape).
type DemoRequest struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// Client calls Core's uiapi with the service credential (never
// exposed to the browser; this client only runs server-side).
type Client struct {
	base   string
	bearer string
	http   *http.Client
}

// NewClient builds a Core client (base is the Core server root,
// e.g. http://127.0.0.1:8082 — uiapi paths are appended).
func NewClient(base, bearer string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Client{base: base, bearer: bearer, http: &http.Client{Timeout: timeout}}
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ui: core GET %s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ui: core POST %s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Current returns the demo contact's current open conversation
// (empty id when none exists yet).
func (c *Client) Current(ctx context.Context) (CoreCurrent, error) {
	var out CoreCurrent
	err := c.get(ctx, "/v1/ui/conversation", &out)
	return out, err
}

// Conversation reads one conversation with messages + runs.
func (c *Client) Conversation(ctx context.Context, id string) (CoreConversation, error) {
	var out CoreConversation
	err := c.get(ctx, "/v1/ui/conversations/"+id, &out)
	return out, err
}

// SendMessage submits one browser message (clientRef is minted
// server-side, crypto-random — globally unique for intake dedup).
func (c *Client) SendMessage(ctx context.Context, convID, body, clientRef string) (CoreAcceptance, error) {
	var out CoreAcceptance
	err := c.post(ctx, "/v1/ui/messages", map[string]any{
		"conversation_id": convID, "body": body, "client_ref": clientRef,
	}, &out)
	return out, err
}

// DemoCreate creates one service request (Class A Command).
func (c *Client) DemoCreate(ctx context.Context, id, title string) (DemoRequest, error) {
	var out DemoRequest
	err := c.post(ctx, "/v1/demo/request.create", map[string]any{
		"request_id": id, "title": title,
	}, &out)
	return out, err
}

// DemoGet reads one service request (Class A Query).
func (c *Client) DemoGet(ctx context.Context, id string) (DemoRequest, error) {
	var out DemoRequest
	err := c.post(ctx, "/v1/demo/request.get", map[string]any{
		"request_id": id,
	}, &out)
	return out, err
}

// DemoImportStart starts one import batch run (Class C starter).
func (c *Client) DemoImportStart(ctx context.Context, tag string) (string, error) {
	var out struct {
		Key string `json:"key"`
	}
	err := c.post(ctx, "/v1/demo/request.import-start", map[string]any{
		"run_tag": tag,
	}, &out)
	return out.Key, err
}

// DemoApprovalStart starts one approval flow run (Class D starter).
func (c *Client) DemoApprovalStart(ctx context.Context, requestID string) (key, execRef string, err error) {
	var out struct {
		Key     string `json:"key"`
		ExecRef string `json:"exec_ref"`
	}
	err = c.post(ctx, "/v1/demo/request.approval-start", map[string]any{
		"request_id": requestID,
	}, &out)
	return out.Key, out.ExecRef, err
}

// DemoApprovalDecide delivers one decision (approve|reject).
func (c *Client) DemoApprovalDecide(ctx context.Context, execRef, decision string) error {
	var out struct {
		Applied bool `json:"applied"`
	}
	if err := c.post(ctx, "/v1/demo/request.approval-decide", map[string]any{
		"exec_ref": execRef, "decision": decision,
	}, &out); err != nil {
		return err
	}
	if !out.Applied {
		return fmt.Errorf("ui: decide not applied")
	}
	return nil
}

// OpenEvents opens the Core SSE stream for one conversation,
// forwarding the browser's resume cursor (may be empty).
func (c *Client) OpenEvents(ctx context.Context, convID, lastID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/v1/ui/conversations/"+convID+"/events", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	// Streaming needs no body timeout (Client.Timeout covers the
	// whole response — use a dedicated client without timeout).
	cli := *c.http
	cli.Timeout = 0
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("ui: core events: %s", resp.Status)
	}
	return resp, nil
}

// Ping checks Core reachability (UI readiness probe).
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ui: core ping: %s", resp.Status)
	}
	return nil
}
