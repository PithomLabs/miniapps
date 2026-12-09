// Package lifecycle owns startup/init ordering, readiness,
// drain (stop claim, bounded in-flight work), and telemetry
// flush. It absorbs health-check responsibilities and is never
// a process supervisor.
package lifecycle
