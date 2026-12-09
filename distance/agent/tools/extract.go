package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// extractInput mirrors v1.ExtractFieldsInput (pinned by alignment).
type extractInput struct {
	TranscriptRef string `json:"transcript_ref"`
	SchemaV       string `json:"schema_v"`
}

// ExtractOutput is the pure-extraction result: the schema echo plus
// only the fields actually found (absent fields are absent keys,
// never empty-string guesses).
type ExtractOutput struct {
	SchemaV       string            `json:"schema_v"`
	TranscriptRef string            `json:"transcript_ref"`
	Fields        map[string]string `json:"fields"`
}

// Pinned extraction schemas (caller-defined schemas do not exist).
// booking-v1 finds a P5 slot (`resource@RFC3339`) and a contact
// line (`contact_ref: <id>`). Agent extraction is ADVISORY — Core
// revalidates everything at proposal time; a wrong guess here can
// at most waste one refused proposal, never corrupt Core state.
const schemaBookingV1 = "booking-v1"

var (
	slotRe    = regexp.MustCompile(`([A-Za-z0-9 _-]{1,64}@\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?)`)
	contactRe = regexp.MustCompile(`(?i)contact_ref\s*[:=]\s*(\S+)`)
)

// extractFields runs pure deterministic extraction over
// caller-supplied transcript text (refs resolve against the
// Runner's transcript map only — unknown refs refuse, nothing is
// fetched).
func (r *Runner) extractFields(raw json.RawMessage) (ExtractOutput, error) {
	var in extractInput
	if err := decodeStrict(raw, &in); err != nil {
		return ExtractOutput{}, fmt.Errorf("%w: extract_fields: %v", ErrBadInput, err)
	}
	if in.TranscriptRef == "" {
		return ExtractOutput{}, fmt.Errorf("%w: extract_fields.transcript_ref: required", ErrBadInput)
	}
	if in.SchemaV == "" {
		return ExtractOutput{}, fmt.Errorf("%w: extract_fields.schema_v: required", ErrBadInput)
	}
	if in.SchemaV != schemaBookingV1 {
		return ExtractOutput{}, fmt.Errorf("%w: %q", ErrUnknownSchema, in.SchemaV)
	}
	text, ok := r.scripts[in.TranscriptRef]
	if !ok {
		return ExtractOutput{}, fmt.Errorf("%w: %q", ErrUnknownTranscript, in.TranscriptRef)
	}
	out := ExtractOutput{SchemaV: in.SchemaV, TranscriptRef: in.TranscriptRef, Fields: map[string]string{}}
	if m := slotRe.FindString(text); m != "" {
		out.Fields["slot"] = m
	}
	if m := contactRe.FindStringSubmatch(text); len(m) == 2 {
		out.Fields["contact_ref"] = m[1]
	}
	return out, nil
}
