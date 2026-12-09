// Package budgets implements P4 Core budget enforcement (D-P4-06):
// multi-scope atomic spend (run + conversation + tenant-day ledgers),
// dispatch gating with hard-stop, owner raise/resume, Needs-you
// surfacing, and the pure agent-behavior Limits assessed by P5.
// Agent-reported budgets are advisory only — ledgers decide.
package budgets
