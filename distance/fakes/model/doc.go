// Package model provides the local-development model double (D-P2-05):
// scripted turn outputs with A-11 usage accounting and stop reasons.
// No network, no API keys, deterministic. Shape follows the A-11 run
// report (usage{tokens, model_calls, tool_calls}, outcome, stop_reason)
// and the budget vocabulary (A-13 advisory fields); Core-side
// enforcement stays authoritative and is never simulated here.
package model
