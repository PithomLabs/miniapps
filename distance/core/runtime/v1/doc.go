// Package v1 implements the distance-agent-runtime/v1 wire contract
// (A-11; D-P3-04): versioned tool schemas, envelopes, outcomes,
// budgets, receipts, and run reports. Pure schemas + strict validation
// (unknown fields rejected, like Studio's ValidateReceipt). No I/O, no
// provider contact, no execution: proposals validate here and execute
// in Core (P4+). Version negotiation is explicitly NOT implemented
// (A-11 open design point): every message must carry exactly v1.
package v1
