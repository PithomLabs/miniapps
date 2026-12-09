package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// checkInput mirrors v1.CheckAvailabilityInput (pinned by alignment).
type checkInput struct {
	Resource string `json:"resource"`
	Window   string `json:"window"`
}

// CheckOutput is the bounded-read result: the queried scope echo
// plus free windows (possibly empty — empty is valid, not an error).
type CheckOutput struct {
	Resource string       `json:"resource"`
	From     string       `json:"from"`
	To       string       `json:"to"`
	Windows  []WindowJSON `json:"windows"`
}

// WindowJSON is one free interval on the wire (RFC3339 UTC).
type WindowJSON struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// checkAvailability parses the P5-local window rule and performs
// one scoped Core read through the read seam. The window rule:
// `RFC3339/RFC3339` (from/to, to strictly after from). A-11 leaves
// the window shape open; this is P5's documented reading of it —
// anything else refuses (never guessed, never defaulted).
func (r *Runner) checkAvailability(ctx context.Context, raw json.RawMessage) (CheckOutput, error) {
	var in checkInput
	if err := decodeStrict(raw, &in); err != nil {
		return CheckOutput{}, fmt.Errorf("%w: check_availability: %v", ErrBadInput, err)
	}
	if in.Resource == "" {
		return CheckOutput{}, fmt.Errorf("%w: check_availability.resource: required", ErrBadInput)
	}
	if in.Window == "" {
		return CheckOutput{}, fmt.Errorf("%w: check_availability.window: required", ErrBadInput)
	}
	from, to, err := parseWindow(in.Window)
	if err != nil {
		return CheckOutput{}, fmt.Errorf("%w: check_availability.window: %v", ErrBadInput, err)
	}
	if r.reader == nil {
		return CheckOutput{}, fmt.Errorf("%w: no Core reader configured", ErrUnavailable)
	}
	windows, err := r.reader.Check(ctx, in.Resource, from, to)
	if err != nil {
		return CheckOutput{}, err
	}
	out := CheckOutput{
		Resource: in.Resource,
		From:     from.UTC().Format(time.RFC3339),
		To:       to.UTC().Format(time.RFC3339),
		Windows:  []WindowJSON{},
	}
	for _, w := range windows {
		out.Windows = append(out.Windows, WindowJSON{
			Start: w.Start.UTC().Format(time.RFC3339),
			End:   w.End.UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}

func parseWindow(w string) (time.Time, time.Time, error) {
	parts := strings.SplitN(w, "/", 2)
	if len(parts) != 2 {
		return time.Time{}, time.Time{}, fmt.Errorf("want RFC3339/RFC3339")
	}
	from, err := time.Parse(time.RFC3339, parts[0])
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("bad from: %v", err)
	}
	to, err := time.Parse(time.RFC3339, parts[1])
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("bad to: %v", err)
	}
	if !to.After(from) {
		return time.Time{}, time.Time{}, fmt.Errorf("to must be after from")
	}
	return from, to, nil
}
