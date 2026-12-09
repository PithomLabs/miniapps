package jobs

import (
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
)

// ExecuteArgs authorizes and executes one effect (A-09 effect.execute).
// The effect IS the idempotency key: re-insertion after completion
// converges forever by design (re-fire of a decided effect is never
// legitimate — replay returns the recorded outcome instead).
// RunID/ConversationID are non-unique routing context for receipts.
type ExecuteArgs struct {
	*t1river.TenantArgs
	EffectID       string `json:"effect_id" river:"unique"`
	RunID          string `json:"run_id"`
	ConversationID string `json:"conversation_id"`
}

// Kind implements riverqueue.JobArgs.
func (ExecuteArgs) Kind() string { return "effect.execute" }

// InsertOpts implements riverqueue.JobArgsWithInsertOpts.
func (ExecuteArgs) InsertOpts() riverqueue.InsertOpts {
	return riverqueue.InsertOpts{
		Queue:      QueueEffect,
		UniqueOpts: riverqueue.UniqueOpts{ByArgs: true},
	}
}
