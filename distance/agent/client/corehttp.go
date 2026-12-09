package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/PithomLabs/miniapps/distance/agent/tools"
)

// CoreSeams binds one claimed run to the tools package's Core
// seams: scoped reads (check_availability) and proposal intake
// (book/escalate/respond). It carries the run bindings + current
// claim token and maps client errors into the tools vocabulary:
// fencing/unauthorized stop the loop, refusals end the call,
// unavailability retries. Nothing else on the tools path touches
// the network.
type CoreSeams struct {
	Client *Client
	Tenant string
	RunID  string
	Token  string
}

var (
	_ tools.CoreReader = (*CoreSeams)(nil)
	_ tools.CoreWriter = (*CoreSeams)(nil)
)

// Check implements tools.CoreReader (one scoped availability read).
func (s *CoreSeams) Check(ctx context.Context, resource string, from, to time.Time) ([]tools.Window, error) {
	windows, err := s.Client.Availability(ctx, s.Token, s.Tenant, s.RunID, resource, from, to)
	if err != nil {
		return nil, mapSeamErr(err)
	}
	out := make([]tools.Window, 0, len(windows))
	for _, w := range windows {
		start, err := time.Parse(time.RFC3339, w.Start)
		if err != nil {
			return nil, mapSeamErr(ErrMalformedResponse)
		}
		end, err := time.Parse(time.RFC3339, w.End)
		if err != nil {
			return nil, mapSeamErr(ErrMalformedResponse)
		}
		out = append(out, tools.Window{Start: start, End: end})
	}
	return out, nil
}

// Submit implements tools.CoreWriter (one proposal intake).
func (s *CoreSeams) Submit(ctx context.Context, toolCallID string, envelope []byte) ([]byte, error) {
	raw, err := s.Client.Propose(ctx, s.Token, s.Tenant, s.RunID, toolCallID, json.RawMessage(envelope))
	if err != nil {
		return nil, mapSeamErr(err)
	}
	return []byte(raw), nil
}

// mapSeamErr translates client failures into the tools contract.
// Fencing + dead credentials stop the loop; Core refusals
// (validation/conflict/not-found/malformed) end the call;
// transport/timeout failures are retryable. ctx errors pass
// through verbatim (final).
func mapSeamErr(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, ErrFenced), errors.Is(err, ErrUnauthorized):
		return fmt.Errorf("%w: %v", tools.ErrFenced, err)
	case errors.Is(err, ErrBadRequest), errors.Is(err, ErrConflict),
		errors.Is(err, ErrNotFound), errors.Is(err, ErrMalformedResponse):
		return fmt.Errorf("%w: %v", tools.ErrRefused, err)
	default:
		return fmt.Errorf("%w: %v", tools.ErrUnavailable, err)
	}
}
