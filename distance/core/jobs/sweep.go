package jobs

import (
	"time"

	t1river "github.com/PithomLabs/miniapp-studio/t1/river"
	riverqueue "github.com/riverqueue/river"
)

// SweepArgs reaps one tenant's stuck work (A-09 sweep.stuck).
// Singleton per tenant per period: ByPeriod matches the registration
// interval so overlapping sweeps converge instead of piling up.
type SweepArgs struct {
	*t1river.TenantArgs
}

// Kind implements riverqueue.JobArgs.
func (SweepArgs) Kind() string { return "sweep.stuck" }

// SweepPeriod scopes sweep uniqueness; the runner registers the
// periodic job on the same interval.
const SweepPeriod = time.Hour // tests use RunOnStart instead of waiting.

// InsertOpts implements riverqueue.JobArgsWithInsertOpts.
func (SweepArgs) InsertOpts() riverqueue.InsertOpts {
	return riverqueue.InsertOpts{
		Queue: QueueSweep,
		UniqueOpts: riverqueue.UniqueOpts{
			ByArgs:   true,
			ByPeriod: SweepPeriod,
		},
	}
}
