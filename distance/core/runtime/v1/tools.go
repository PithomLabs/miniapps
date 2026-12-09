package v1

import (
	"errors"
	"fmt"
)

// Tool is one of the six A-11 tools. Authority classes are fixed.
type Tool string

const (
	ToolKBLookup          Tool = "kb_lookup"
	ToolExtractFields     Tool = "extract_fields"
	ToolCheckAvailability Tool = "check_availability"
	ToolBook              Tool = "book"
	ToolEscalate          Tool = "escalate"
	ToolRespond           Tool = "respond"
)

// AuthorityClass is the fixed A-11 authority of a tool.
type AuthorityClass string

const (
	// ClassRead serves data from digest-pinned packs (kb_lookup).
	ClassRead AuthorityClass = "read"
	// ClassPureCompute is side-effect-free transformation
	// (extract_fields).
	ClassPureCompute AuthorityClass = "pure-compute"
	// ClassBoundedRead is tenant/resource-scoped reads
	// (check_availability).
	ClassBoundedRead AuthorityClass = "bounded-read"
	// ClassEffectProposal returns pending + effect_id and NEVER
	// executes inline (book, escalate, respond).
	ClassEffectProposal AuthorityClass = "effect-proposal"
)

var toolClass = map[Tool]AuthorityClass{
	ToolKBLookup:          ClassRead,
	ToolExtractFields:     ClassPureCompute,
	ToolCheckAvailability: ClassBoundedRead,
	ToolBook:              ClassEffectProposal,
	ToolEscalate:          ClassEffectProposal,
	ToolRespond:           ClassEffectProposal,
}

func (t Tool) known() bool {
	_, ok := toolClass[t]
	return ok
}

// Class returns the tool's fixed authority class.
func (t Tool) Class() (AuthorityClass, error) {
	c, ok := toolClass[t]
	if !ok {
		return "", fmt.Errorf("tool: unknown %q", string(t))
	}
	return c, nil
}

// DecodeInput strict-decodes + validates the envelope's tool input
// into the tool's schema type. Returns the typed input.
func (e *Envelope) DecodeInput() (any, error) {
	if !e.Tool.known() {
		return nil, fmt.Errorf("tool: unknown %q", string(e.Tool))
	}
	switch e.Tool {
	case ToolKBLookup:
		var in KBLookupInput
		if err := decodeStrict(e.Input, &in); err != nil {
			return nil, err
		}
		return in, in.validate()
	case ToolExtractFields:
		var in ExtractFieldsInput
		if err := decodeStrict(e.Input, &in); err != nil {
			return nil, err
		}
		return in, in.validate()
	case ToolCheckAvailability:
		var in CheckAvailabilityInput
		if err := decodeStrict(e.Input, &in); err != nil {
			return nil, err
		}
		return in, in.validate()
	case ToolBook:
		var in BookInput
		if err := decodeStrict(e.Input, &in); err != nil {
			return nil, err
		}
		return in, in.validate()
	case ToolEscalate:
		var in EscalateInput
		if err := decodeStrict(e.Input, &in); err != nil {
			return nil, err
		}
		return in, in.validate()
	case ToolRespond:
		var in RespondInput
		if err := decodeStrict(e.Input, &in); err != nil {
			return nil, err
		}
		return in, in.validate()
	default:
		return nil, fmt.Errorf("tool: unknown %q", string(e.Tool))
	}
}

// MaxTopK is the A-11 kb_lookup passage cap.
const MaxTopK = 5

// KBLookupInput is the read-tool schema: {query, top_k≤5}.
type KBLookupInput struct {
	Query string `json:"query"`
	TopK  int    `json:"top_k"`
}

func (in KBLookupInput) validate() error {
	if in.Query == "" {
		return errors.New("kb_lookup.query: required")
	}
	// A-11 pins the max; the floor is fail-closed (a zero-passage
	// query requests nothing and is refused, never defaulted).
	if in.TopK < 1 || in.TopK > MaxTopK {
		return fmt.Errorf("kb_lookup.top_k: want 1..%d", MaxTopK)
	}
	return nil
}

// ExtractFieldsInput is the pure-compute schema.
type ExtractFieldsInput struct {
	TranscriptRef string `json:"transcript_ref"`
	SchemaV       string `json:"schema_v"`
}

func (in ExtractFieldsInput) validate() error {
	if in.TranscriptRef == "" {
		return errors.New("extract_fields.transcript_ref: required")
	}
	if in.SchemaV == "" {
		return errors.New("extract_fields.schema_v: required")
	}
	return nil
}

// CheckAvailabilityInput is the bounded-read schema. Window is an
// opaque caller string (A-11 leaves its shape open; P3 refuses to
// invent one).
type CheckAvailabilityInput struct {
	Resource string `json:"resource"`
	Window   string `json:"window"`
}

func (in CheckAvailabilityInput) validate() error {
	if in.Resource == "" {
		return errors.New("check_availability.resource: required")
	}
	if in.Window == "" {
		return errors.New("check_availability.window: required")
	}
	return nil
}

// BookInput is the booking effect-proposal schema.
type BookInput struct {
	Slot           string `json:"slot"`
	ContactRef     string `json:"contact_ref"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (in BookInput) validate() error {
	if in.Slot == "" {
		return errors.New("book.slot: required")
	}
	if in.ContactRef == "" {
		return errors.New("book.contact_ref: required")
	}
	if in.IdempotencyKey == "" {
		return errors.New("book.idempotency_key: required")
	}
	return nil
}

// EscalateInput is the escalation effect-proposal schema.
// DestinationHint is advisory (may be empty); Reason is required.
type EscalateInput struct {
	Reason          string `json:"reason"`
	DestinationHint string `json:"destination_hint"`
}

func (in EscalateInput) validate() error {
	if in.Reason == "" {
		return errors.New("escalate.reason: required")
	}
	return nil
}

// RespondInput is the reply effect-proposal schema. ThreadRef is
// optional (top-level messages omit it); Channel + Body + key required.
type RespondInput struct {
	Channel        string `json:"channel"`
	ThreadRef      string `json:"thread_ref"`
	Body           string `json:"body"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (in RespondInput) validate() error {
	if in.Channel == "" {
		return errors.New("respond.channel: required")
	}
	if in.Body == "" {
		return errors.New("respond.body: required")
	}
	if in.IdempotencyKey == "" {
		return errors.New("respond.idempotency_key: required")
	}
	return nil
}
