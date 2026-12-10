// Command sprite-wake is the narrow Sprite-side wake listener for
// the hosted Distance proof (Role 2a launcher infrastructure —
// it supervises the agent runtime on its deployment host and
// owns no business state, authority, or credentials beyond its
// own wake bearer and the agent bootstrap it passes to its
// child). Exactly two routes: GET /healthz and bearer-gated
// POST /wake. One wake spawns one agent child under a Tasks-API
// hold; the hold heartbeats while the child runs and releases
// on every exit path (crashes expire naturally on the bounded
// task TTL — the platform reaps, never the listener).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// TasksClient holds a Sprite awake via the Tasks API (documented
// wire: HTTP/JSON over /.sprite/api.sock, virtual host sprite).
// Expiry is sent as integer seconds (unambiguous — duration
// strings risk dialect mismatch).
type TasksClient struct {
	http *http.Client
}

// NewTasksClient dials the management socket (socketPath is a
// flag for tests; production is always /.sprite/api.sock).
func NewTasksClient(socketPath string) *TasksClient {
	return &TasksClient{http: &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socketPath)
			},
		},
	}}
}

func (c *TasksClient) call(method, path string, body any, want ...int) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("tasks: encode: %w", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest("POST", "http://sprite"+path, rdr)
	if err != nil {
		return fmt.Errorf("tasks: request: %w", err)
	}
	req.Method = method
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("tasks: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	for _, w := range want {
		if resp.StatusCode == w {
			return nil
		}
	}
	return fmt.Errorf("tasks: %s %s: %s", method, path, resp.Status)
}

// Create registers a hold (409 name-taken surfaces — names must
// be unique per wake).
func (c *TasksClient) Create(name string, expire time.Duration) error {
	return c.call("POST", "/v1/tasks", map[string]any{
		"name": name, "expire": int(expire / time.Second),
	}, http.StatusCreated)
}

// Refresh extends a hold (upsert: creates or refreshes).
func (c *TasksClient) Refresh(name string, expire time.Duration) error {
	return c.call("PUT", "/v1/tasks/"+url.PathEscape(name), map[string]any{
		"expire": int(expire / time.Second),
	}, http.StatusOK)
}

// Delete releases a hold (missing is success — idempotent).
func (c *TasksClient) Delete(name string) error {
	return c.call("DELETE", "/v1/tasks/"+url.PathEscape(name), nil,
		http.StatusNoContent, http.StatusNotFound)
}
