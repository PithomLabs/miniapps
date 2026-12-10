// Package demo is the POC's v3 demonstration Miniapp slice (Role 2b):
// one tiny synthetic domain (service requests) with one operation
// per API v3 execution class, consumed through the pinned public
// sdk/runtime — never reimplemented, never copied. All registration
// literals, key funcs, and handlers stay in ops.go (admission rule
// v3/logicalkey: same-file derivation); host wiring lives in host.go.
package demo
