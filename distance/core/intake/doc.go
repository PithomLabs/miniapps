// Package intake implements P4 durable inbound acceptance (D-P4-02):
// one transaction persists message + dedup + conversation update +
// run request + River dispatch scheduling (EnqueueTx). Commit means
// durable acceptance; duplicates converge by channel event identity.
// Internal intake contract + fixtures only — P6 owns Slack transport.
package intake
