package jobs

import (
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
)

// NotifyArgs delivers one notification (A-09 notify.send). Converges
// forever per notification: a delivered/failed notification is never
// legitimately re-fired (transient failures retry the SAME job row).
type NotifyArgs struct {
	*t1river.TenantArgs
	NotificationID string `json:"notification_id" river:"unique"`
}

// Kind implements riverqueue.JobArgs.
func (NotifyArgs) Kind() string { return "notify.send" }

// InsertOpts implements riverqueue.JobArgsWithInsertOpts.
func (NotifyArgs) InsertOpts() riverqueue.InsertOpts {
	return riverqueue.InsertOpts{
		Queue:      QueueEffect,
		UniqueOpts: riverqueue.UniqueOpts{ByArgs: true},
	}
}
