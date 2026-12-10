package client

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Remote Core mode (hosted edge): the Sprite-side agent calls
// Core through the UI's authenticated /_agent proxy over public
// HTTPS. Local loopback mode (New) is unchanged and stays the
// default for development.

// NewRemote builds a client for a REMOTE Core base URL (the UI
// edge proxy root, e.g. https://<app>.fly.dev/_agent). Rules:
// https only, no loopback (use New for that), no URL userinfo,
// no redirect following (a redirect can never carry the bearer
// elsewhere). TLS uses normal platform verification — there is
// no skip-verify knob anywhere in this package.
func NewRemote(baseURL, bootstrap string, timeout time.Duration) (*Client, error) {
	if bootstrap == "" {
		return nil, fmt.Errorf("%w: bootstrap credential required", ErrUnauthorized)
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("%w: remote Core must be https", ErrBadRequest)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo refused", ErrBadRequest)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil, fmt.Errorf("%w: empty host", ErrBadRequest)
	}
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return nil, fmt.Errorf("%w: loopback takes New, not NewRemote", ErrBadRequest)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	httpCli := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return fmt.Errorf("%w: redirects refused", ErrBadRequest)
		},
	}
	return &Client{base: u, http: httpCli, bootstrap: bootstrap}, nil
}
