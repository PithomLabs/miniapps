package client

// DTOs mirror Core's agent-service responses (lenient decode +
// required-field checks per call — Core owns its vocabulary).

// DrainResult is one claimed run: identity + claim + full context
// (single round trip, consistent read).
type DrainResult struct {
	RunID          string
	Tenant         string
	ConversationID string
	Epoch          int64
	Token          string
	ExpiresAt      string
	Context        Context
	ClaimedBy      string
}

type drainWire struct {
	RunID          string      `json:"run_id"`
	Tenant         string      `json:"tenant"`
	ConversationID string      `json:"conversation_id"`
	Epoch          int64       `json:"epoch"`
	Token          string      `json:"token"`
	ExpiresAt      string      `json:"expires_at"`
	Context        contextWire `json:"context"`
	ClaimedBy      string      `json:"claimed_by"`
}

// Context is the run's full agent-visible state.
type Context struct {
	Run          RunState
	Conversation ConvoState
	Knowledge    Blob
	Policy       Blob
	Budgets      []Budget
	Checkpoint   []CheckpointRow
	ToolResults  []ToolResult
	Messages     Messages
}

type contextWire struct {
	Run          RunState        `json:"run"`
	Conversation ConvoState      `json:"conversation"`
	Knowledge    Blob            `json:"knowledge"`
	Policy       Blob            `json:"policy"`
	Budgets      []Budget        `json:"budgets"`
	Checkpoint   []CheckpointRow `json:"checkpoint"`
	ToolResults  []ToolResult    `json:"tool_results"`
	Messages     Messages        `json:"messages"`
}

// RunState is the run row slice (usage is raw JSON text).
type RunState struct {
	ID                string `json:"id"`
	Status            string `json:"status"`
	GenerationAtStart int    `json:"generation_at_start"`
	Usage             string `json:"usage"`
	StopReason        string `json:"stop_reason"`
}

// ConvoState is the conversation slice.
type ConvoState struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	State      string `json:"state"`
	Generation int    `json:"generation"`
}

// Blob is one served content bundle (verified by the knowledge
// loader against run pins before ANY use).
type Blob struct {
	Digest  string `json:"digest"`
	Content string `json:"content"`
}

// Budget is one scope's cap/spend snapshot.
type Budget struct {
	Scope      string `json:"scope"`
	CapMinor   int64  `json:"cap_minor"`
	SpentMinor int64  `json:"spent_minor"`
	Found      bool   `json:"found"`
}

// CheckpointRow is one recorded tool call (reclaim replay reads
// these: attempt key + intent + inputs rebuild the turn).
type CheckpointRow struct {
	TurnSeq    int64  `json:"turn_seq"`
	ToolIdx    int    `json:"tool_idx"`
	ToolCallID string `json:"tool_call_id"`
	Tool       string `json:"tool"`
	Input      string `json:"input"`
	Intent     string `json:"intent"`
	AttemptKey string `json:"attempt_key"`
}

// ToolResult is one recorded outcome (first-wins converged).
type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Tool       string `json:"tool"`
	Outcome    string `json:"outcome"`
	ReceiptID  string `json:"receipt_id"`
}

// Messages is the recent conversation history slice.
type Messages struct {
	Recent    []Message `json:"recent"`
	Total     int       `json:"total"`
	Truncated bool      `json:"truncated"`
}

// Message is one conversation message.
type Message struct {
	ID        string `json:"id"`
	Direction string `json:"direction"`
	Channel   string `json:"channel"`
	ThreadRef string `json:"thread_ref"`
	Body      string `json:"body"`
}

// TurnCall is one proposed call in an open-turn request.
type TurnCall struct {
	Tool  string `json:"tool"`
	Input any    `json:"input"`
}

// Assignment is Core's stable identity for one call.
type Assignment struct {
	ToolCallID string `json:"tool_call_id"`
	ToolIdx    int    `json:"tool_idx"`
}

// Turn is an opened (or resubmitted) turn.
type Turn struct {
	Seq         int64
	Assignments []Assignment
}

type turnWire struct {
	Seq         int64        `json:"turn_seq"`
	Assignments []Assignment `json:"assignments"`
}

// UsageReport is cumulative agent usage (progress posts).
type UsageReport struct {
	ModelCalls   int64 `json:"model_calls"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	ToolCalls    int64 `json:"tool_calls"`
	USDMicro     int64 `json:"usd_micro"`
}

// Renewal is a renewed claim expiry.
type Renewal struct {
	ExpiresAt string
}

type renewalWire struct {
	ExpiresAt string `json:"expires_at"`
}

// AppliedAck is a history-append acknowledgement.
type AppliedAck struct {
	Applied bool
	Outcome string
	Receipt string
}

type appliedWire struct {
	Applied   bool   `json:"applied"`
	Outcome   string `json:"outcome"`
	ReceiptID string `json:"receipt_id"`
}
