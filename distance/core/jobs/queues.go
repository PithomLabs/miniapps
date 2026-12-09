package jobs

import "time"

// Queues (A-09): inbound (fast intake follow-ups), agent (bounded to
// Sprite capacity + 1), effect (default), sweep (singleton periodic).
const (
	QueueInbound = "inbound"
	QueueAgent   = "agent"
	QueueEffect  = "effect"
	QueueSweep   = "sweep"
)

// DispatchPeriod scopes agent.dispatch uniqueness: ByState spans
// completed jobs (A-04), so bare {run_id} keys would make legitimate
// redelivery permanently impossible. The 24h period keeps redelivery
// legal; within-window duplicates converge via K6 replay.
const DispatchPeriod = 24 * time.Hour
