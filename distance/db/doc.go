// Package db owns Distance schema management (D-P2-02): forward-only SQL
// migrations (embedded) plus River tables in one explicit migrate path.
// River migrations run here, never at worker start (A-09). P2 ships the
// minimal tenancy root (tenants/projects); the full A-12 table set is P3.
package db
