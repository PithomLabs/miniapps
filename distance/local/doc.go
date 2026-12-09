// Package local implements the P2 slice servers (D-P2-07): one binary,
// three roles (ui, core, agent), each an HTTP server with /healthz +
// /readyz. These prove the local lifecycle shape (start/stop/kill/
// restart converge); full roles land in P4/P5/P7 and replace this
// package's role handlers, not its lifecycle contract.
package local
