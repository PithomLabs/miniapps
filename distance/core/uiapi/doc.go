// Package uiapi is the narrow Role 2b HTTP API for the Distance UI
// process (server-to-server only — the browser never calls it).
// It exposes exactly what the POC page needs: submit a web message
// through the durable intake path, read the current conversation
// (messages + runs), and stream a durable event projection (SSE).
//
// Tenant, project, and contact are server-derived demo constants —
// the wire carries no identity fields, so callers cannot address
// other tenants. Authentication is one service bearer (hashed).
package uiapi
