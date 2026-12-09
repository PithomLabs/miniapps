package jobs

import (
	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
)

// ReconcileArgs resolves one UNKNOWN subject (A-09 reconcile.unknown).
// SubjectType is "effect" or "notification"; SubjectID its row ID.
//
// Uniqueness note (extends A-09, same A-04 rule): bare
// {subject_type, subject_id} would converge FOREVER across ByState
// completed, blocking a legitimate later episode after an earlier one
// resolved. The hourly period converges within one episode (all
// same-hour enqueues agree the subject needs reconciliation) while
// keeping later episodes schedulable.
type ReconcileArgs struct {
	*t1river.TenantArgs
	SubjectType string `json:"subject_type" river:"unique"`
	SubjectID   string `json:"subject_id" river:"unique"`
}

// Kind implements riverqueue.JobArgs.
func (ReconcileArgs) Kind() string { return "reconcile.unknown" }

// ReconcilePeriod scopes reconcile uniqueness (see note above).
const ReconcilePeriod = SweepPeriod

// InsertOpts implements riverqueue.JobArgsWithInsertOpts.
func (ReconcileArgs) InsertOpts() riverqueue.InsertOpts {
	return riverqueue.InsertOpts{
		Queue:      QueueEffect,
		UniqueOpts: riverqueue.UniqueOpts{ByArgs: true, ByPeriod: ReconcilePeriod},
	}
}

// Reconcile subjects.
const (
	SubjectEffect       = "effect"
	SubjectNotification = "notification"
)
