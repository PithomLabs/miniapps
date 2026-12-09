// Package db owns Distance schema management (D-P2-02, D-P3-01):
// forward-only SQL migrations (embedded from the Core-owned set at
// distance/core/migrations) plus River tables in one explicit migrate
// path. River migrations run here, never at worker start (A-09).
package db
