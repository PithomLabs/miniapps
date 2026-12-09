package jobs

import (
	"testing"
	"time"
)

// Pure contract test (no DB): every job pins its kind, queue, and
// uniqueness shape. Changing any of these changes durable behavior —
// the test fails loudly so the change gets reviewed, not drifted.
func TestJobContractShapes(t *testing.T) {
	shapes := []struct {
		name     string
		kind     string
		queue    string
		byArgs   bool
		byPeriod time.Duration
	}{
		{"dispatch", DispatchArgs{}.Kind(), DispatchArgs{}.InsertOpts().Queue, DispatchArgs{}.InsertOpts().UniqueOpts.ByArgs, DispatchArgs{}.InsertOpts().UniqueOpts.ByPeriod},
		{"poll", PollArgs{}.Kind(), PollArgs{}.InsertOpts().Queue, PollArgs{}.InsertOpts().UniqueOpts.ByArgs, PollArgs{}.InsertOpts().UniqueOpts.ByPeriod},
		{"execute", ExecuteArgs{}.Kind(), ExecuteArgs{}.InsertOpts().Queue, ExecuteArgs{}.InsertOpts().UniqueOpts.ByArgs, ExecuteArgs{}.InsertOpts().UniqueOpts.ByPeriod},
		{"notify", NotifyArgs{}.Kind(), NotifyArgs{}.InsertOpts().Queue, NotifyArgs{}.InsertOpts().UniqueOpts.ByArgs, NotifyArgs{}.InsertOpts().UniqueOpts.ByPeriod},
		{"sweep", SweepArgs{}.Kind(), SweepArgs{}.InsertOpts().Queue, SweepArgs{}.InsertOpts().UniqueOpts.ByArgs, SweepArgs{}.InsertOpts().UniqueOpts.ByPeriod},
		{"reconcile", ReconcileArgs{}.Kind(), ReconcileArgs{}.InsertOpts().Queue, ReconcileArgs{}.InsertOpts().UniqueOpts.ByArgs, ReconcileArgs{}.InsertOpts().UniqueOpts.ByPeriod},
	}
	want := map[string]struct {
		kind     string
		queue    string
		byArgs   bool
		byPeriod time.Duration
	}{
		"dispatch":  {"agent.dispatch", QueueAgent, true, 24 * time.Hour},
		"poll":      {"agent.poll", QueueAgent, true, 0},
		"execute":   {"effect.execute", QueueEffect, true, 0},
		"notify":    {"notify.send", QueueEffect, true, 0},
		"sweep":     {"sweep.stuck", QueueSweep, true, time.Hour},
		"reconcile": {"reconcile.unknown", QueueEffect, true, time.Hour},
	}
	if len(shapes) != 6 {
		t.Fatalf("jobs: %d, want exactly the 6 A-09 kinds", len(shapes))
	}
	for _, s := range shapes {
		w := want[s.name]
		if s.kind != w.kind || s.queue != w.queue || s.byArgs != w.byArgs || s.byPeriod != w.byPeriod {
			t.Errorf("%s: got %+v, want %+v", s.name, s, w)
		}
	}
}
