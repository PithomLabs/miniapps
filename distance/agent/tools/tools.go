package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	v1 "github.com/PithomLabs/miniapps/distance/core/runtime/v1"

	"github.com/PithomLabs/miniapps/distance/agent/knowledge"
)

// Typed tool failures (the turn loop keys on these).
var (
	// ErrUnknownTool: not one of the six frozen v1 tools. No
	// dynamic tool loading exists anywhere on this path.
	ErrUnknownTool = errors.New("tools: unknown tool")
	// ErrBadInput: malformed JSON, unknown fields, or missing/
	// out-of-range input keys (detail names the fault).
	ErrBadInput = errors.New("tools: bad input")
	// ErrUnknownSchema: extract_fields schema_v outside the pinned
	// set (no caller-defined schemas).
	ErrUnknownSchema = errors.New("tools: unknown schema")
	// ErrUnknownTranscript: extract_fields transcript_ref with no
	// supplied transcript (refs resolve against caller-supplied
	// text only — never fetched).
	ErrUnknownTranscript = errors.New("tools: unknown transcript")
	// ErrFenced: Core refused on fencing (dead claim, stale
	// generation, inactive conversation). The agent MUST stop:
	// never retry a fenced call.
	ErrFenced = errors.New("tools: fenced by Core")
	// ErrRefused: Core refused on validation/authority (terminal
	// for this call; reformulate or escalate, never blind-retry).
	ErrRefused = errors.New("tools: refused by Core")
	// ErrUnavailable: Core unreachable or timed out (retryable
	// with backoff; distinct from ctx cancellation, which is final).
	ErrUnavailable = errors.New("tools: Core unavailable")
	// ErrMalformedReceipt: Core's receipt JSON is unparseable or
	// misses required fields (fail closed, never assume success).
	ErrMalformedReceipt = errors.New("tools: malformed Core receipt")
	// ErrClaimExpiring: local fail-fast — the claim dies too soon
	// for a proposal round-trip, so the send is refused without
	// touching the network.
	ErrClaimExpiring = errors.New("tools: claim expiring")
)

// CoreReader is the scoped Core read seam (check_availability
// ONLY — no hold, no mutation; the real implementation is the
// D-P5-06 HTTP client, tests use a scripted fake). Errors map to
// the ErrFenced/ErrRefused/ErrUnavailable contract; ctx errors
// pass through verbatim.
type CoreReader interface {
	Check(ctx context.Context, resource string, from, to time.Time) ([]Window, error)
}

// Window is one free interval (UTC, half-open).
type Window struct {
	Start time.Time
	End   time.Time
}

// CoreWriter is the proposal intake seam (book/escalate/respond
// ONLY — envelope bytes in, receipt JSON out; no other Core
// writes exist on this path). Same error contract as CoreReader.
type CoreWriter interface {
	Submit(ctx context.Context, toolCallID string, envelope []byte) ([]byte, error)
}

// Bindings pins one Runner to a run (immutable after construction:
// tenant/project/run/conversation/generation/digests/claim).
// ClaimExpiresAt bounds every envelope the Runner builds.
type Bindings struct {
	Tenant          string
	Project         string
	RunID           string
	ConversationID  string
	Generation      int
	PolicyDigest    string
	KnowledgeDigest string
	ClaimExpiresAt  time.Time
}

// Call is one tool execution request. ToolCallID is the
// Core-assigned stable checkpoint identity (the turn loop opens
// the turn first and passes the assignment down — tools never
// mint identities). TurnsLeft threads into the envelope budget.
type Call struct {
	ToolCallID string
	Tool       v1.Tool
	Input      json.RawMessage
	TurnsLeft  int
}

// Result is one executed call: Output carries the tool's typed
// output (KBOutput/ExtractOutput/CheckOutput; nil for proposals),
// Receipt carries the Core receipt (non-nil for proposals only).
type Result struct {
	Tool    v1.Tool
	Output  any
	Receipt *Receipt
}

// Receipt is the recorded Core answer to a proposal (tool-relevant
// subset; absent fields stay empty).
type Receipt struct {
	EffectID    string `json:"effect_id"`
	ReceiptID   string `json:"receipt_id"`
	MessageID   string `json:"message_id"`
	ProposalRef string `json:"proposal_ref"`
	State       string `json:"state"`
	Status      string `json:"status"`
}

// JournalEntry records one execution as shapes (tool, input byte
// length, outcome, receipt IDs, informing KB digest). Input VALUES
// never appear (slots/contacts are caller content).
type JournalEntry struct {
	Tool      string
	InputLen  int
	Outcome   string // "ok" or the error-kind base
	EffectID  string
	ReceiptID string
	ErrKind   string
	KBDigest  string // knowledge digest informing this call ("" if none loaded)
}

// Runner executes the six tools. Immutable after construction
// except the journal mutex: safe for concurrent Exec.
type Runner struct {
	bind    Bindings
	kb      *knowledge.Loaded
	scripts map[string]string // transcript_ref -> supplied text
	reader  CoreReader
	writer  CoreWriter
	now     func() time.Time

	mu      sync.Mutex
	journal []JournalEntry
}

// Config wires one Runner. KB may be nil (kb_lookup then refuses);
// Transcripts may be nil (extract_fields then refuses every ref).
// Reader/Writer may be nil only if their tools are never called
// (nil-seam use is ErrUnavailable, never a panic).
type Config struct {
	Bindings    Bindings
	KB          *knowledge.Loaded
	Transcripts map[string]string
	Reader      CoreReader
	Writer      CoreWriter
	Now         func() time.Time // nil = time.Now().UTC
}

// New validates bindings (fail-closed on missing run identity) and
// builds the Runner.
func New(cfg Config) (*Runner, error) {
	b := cfg.Bindings
	if b.Tenant == "" || b.RunID == "" || b.ConversationID == "" {
		return nil, fmt.Errorf("%w: tenant/run/conversation required", ErrBadInput)
	}
	if b.PolicyDigest == "" || b.KnowledgeDigest == "" {
		return nil, fmt.Errorf("%w: pinned digests required", ErrBadInput)
	}
	now := cfg.Now
	if now == nil {
		// Fresh closure (NOT the time.Now().UTC method value,
		// which binds one instant and freezes time).
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Runner{
		bind: b, kb: cfg.KB, scripts: cfg.Transcripts,
		reader: cfg.Reader, writer: cfg.Writer, now: now,
	}, nil
}

// Exec runs one call: ctx honored, tool routed, input
// strict-decoded, outcome journaled. Reads execute locally or via
// the read seam; proposals construct a v1 envelope and submit it,
// recording the receipt. NOTHING executes effects agent-side.
func (r *Runner) Exec(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if call.ToolCallID == "" {
		return Result{}, fmt.Errorf("%w: tool_call_id required", ErrBadInput)
	}
	var res Result
	var err error
	switch call.Tool {
	case v1.ToolKBLookup:
		res.Output, err = r.kbLookup(call.Input)
	case v1.ToolExtractFields:
		res.Output, err = r.extractFields(call.Input)
	case v1.ToolCheckAvailability:
		res.Output, err = r.checkAvailability(ctx, call.Input)
	case v1.ToolBook:
		res.Receipt, err = r.propose(ctx, call, v1.ToolBook, []string{"effect_id", "receipt_id"})
	case v1.ToolEscalate:
		res.Receipt, err = r.propose(ctx, call, v1.ToolEscalate, []string{"receipt_id"})
	case v1.ToolRespond:
		res.Receipt, err = r.propose(ctx, call, v1.ToolRespond, []string{"message_id", "receipt_id"})
	default:
		err = fmt.Errorf("%w: %q", ErrUnknownTool, string(call.Tool))
	}
	res.Tool = call.Tool
	r.record(call, res.Receipt, err)
	if err != nil {
		return Result{Tool: call.Tool}, err
	}
	return res, nil
}

// Journal snapshots the shape-only execution log (call order).
func (r *Runner) Journal() []JournalEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]JournalEntry(nil), r.journal...)
}

func (r *Runner) record(call Call, rc *Receipt, err error) {
	e := JournalEntry{Tool: string(call.Tool), InputLen: len(call.Input), Outcome: "ok"}
	if r.kb != nil {
		e.KBDigest = r.kb.Digest
	}
	if rc != nil {
		e.EffectID, e.ReceiptID = rc.EffectID, rc.ReceiptID
	}
	if err != nil {
		e.Outcome = "error"
		e.ErrKind = errKind(err)
	}
	r.mu.Lock()
	r.journal = append(r.journal, e)
	r.mu.Unlock()
}

func errKind(err error) string {
	switch {
	case errors.Is(err, ErrUnknownTool):
		return "unknown_tool"
	case errors.Is(err, ErrBadInput):
		return "bad_input"
	case errors.Is(err, ErrUnknownSchema):
		return "unknown_schema"
	case errors.Is(err, ErrUnknownTranscript):
		return "unknown_transcript"
	case errors.Is(err, ErrFenced):
		return "fenced"
	case errors.Is(err, ErrRefused):
		return "refused"
	case errors.Is(err, ErrUnavailable):
		return "unavailable"
	case errors.Is(err, ErrMalformedReceipt):
		return "malformed_receipt"
	case errors.Is(err, ErrClaimExpiring):
		return "claim_expiring"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "unknown"
	}
}

// decodeStrict mirrors v1's strict input decode (unknown fields
// rejected) against a LOCAL mirror struct — v1's decoders are
// private and the package is frozen, so the mirror is the only
// agent-side strictness available. Drift analysis: if v1 adds a
// required field, stale mirrors send it missing and Core 400s
// (loud); if a mirror over-refuses, live-API tests go red (loud).
// The alignment test below pins the CURRENT mirror==v1 behavior
// for all six tools in both directions, without touching v1.
func decodeStrict(raw []byte, v any) error {
	if len(raw) == 0 {
		return errors.New("empty input")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}
