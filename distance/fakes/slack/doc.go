// Package slack provides the local-development Slack double (D-P2-05):
// the exact A-05 request-verification scheme plus a scriptable fake
// event source and sender. No network: construction takes no URLs,
// and the package imports no net/* packages (enforced by TestNoNetImports).
//
// The verifier implements A-05 §7 verbatim (v0 base string, 5-minute
// freshness window, HMAC-SHA256, constant-time compare) and is shared
// with P6 (pure function, no I/O). The fake serves scripted inbound
// events (URL-verification challenge, message.im, app_mention, replays,
// oversize) and journals outbound sends with scriptable failures for
// UNKNOWN drills (A-14 §outbound, A-09 reconcile shape).
package slack
