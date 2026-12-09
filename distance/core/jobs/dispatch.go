package jobs

import (
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
)

// DispatchArgs requests one agent run's dispatch (A-09 agent.dispatch).
// TenantID is stamped by EnqueueTx (pointer-embedded TenantArgs);
// RunID is the stable dispatch identity.
type DispatchArgs struct {
	*t1river.TenantArgs
	RunID          string `json:"run_id" river:"unique"`
	ConversationID string `json:"conversation_id"`
}

// Kind implements riverqueue.JobArgs.
func (DispatchArgs) Kind() string { return "agent.dispatch" }

// InsertOpts implements riverqueue.JobArgsWithInsertOpts: agent queue,
// {run_id} uniqueness within the dispatch period.
func (DispatchArgs) InsertOpts() riverqueue.InsertOpts {
	return riverqueue.InsertOpts{
		Queue: QueueAgent,
		UniqueOpts: riverqueue.UniqueOpts{
			ByArgs:   true,
			ByPeriod: DispatchPeriod,
		},
	}
}
