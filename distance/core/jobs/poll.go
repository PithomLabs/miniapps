package jobs

import (
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
)

// PollArgs reaps one run's progress (A-09 agent.poll). Attempt makes
// each chained poll unique; no period needed (fresh key every chain
// link, duplicates impossible by construction).
type PollArgs struct {
	*t1river.TenantArgs
	RunID   string `json:"run_id" river:"unique"`
	Attempt int    `json:"attempt" river:"unique"`
}

// Kind implements riverqueue.JobArgs.
func (PollArgs) Kind() string { return "agent.poll" }

// InsertOpts implements riverqueue.JobArgsWithInsertOpts.
func (PollArgs) InsertOpts() riverqueue.InsertOpts {
	return riverqueue.InsertOpts{
		Queue:      QueueAgent,
		UniqueOpts: riverqueue.UniqueOpts{ByArgs: true},
	}
}
