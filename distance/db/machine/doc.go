// Package machine implements the A-10 conversation state machine
// (D-P3-03): every transition is one serialized Core transaction holding
// the conversation row lock (SELECT .. FOR UPDATE). Cross-conversation
// work never shares a lock. The package lives under distance/db (not
// distance/core) deliberately: the transition engine is storage
// mechanics; P4 Core orchestration calls it (owner boundary: Core
// imports stores in P4).
package machine
