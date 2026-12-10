// Package ui is the Distance POC operator UI (UI/Edge): one
// server-rendered page with a conversation section and an API v3
// examples section. It holds no business authority and no database
// handle — every read and command relays to Core's narrow uiapi
// over server-to-server HTTP with a service credential the browser
// never sees.
//
// Browser identity is an HMAC-signed session cookie minted on
// first visit (single demo identity for the POC); mutations carry
// double-submit CSRF. The SSE stream is a stateless relay of
// Core's durable event projection (Last-Event-ID forwarded).
package ui
