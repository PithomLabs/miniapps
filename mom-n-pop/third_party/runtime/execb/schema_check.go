package execb

// Deploy-skew schema gates (P7-REM-F04, v3 §14.3/§20.7).
// Workers compare the Start-recorded input shape against the
// deployed bind shape BEFORE decoding/executing; markers
// compare recorded result shapes against the replaying fn
// type. Incompatible ⇒ HOLD (deploy-skew semantics — the
// operator aligns the deploy or migrates; work is never
// silently reinterpreted). NULL/unrecorded shapes grandfather
// (pre-enforcement rows flow); unparsable recorded shapes and
// zero deployed shapes fail closed.

import (
	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// inputShapeHold reports whether the recorded-vs-deployed
// input comparison holds execution (with the reason).
func inputShapeHold(recorded *string, deployed wireschema.Schema) (bool, string) {
	if recorded == nil || *recorded == "" {
		return false, "" // grandfather: unversioned work flows
	}
	if deployed.Version == "" {
		return true, "deployed input shape unknown (fail closed)"
	}
	rec, err := wireschema.Parse(*recorded)
	if err != nil {
		return true, "recorded input shape unparsable: " + err.Error()
	}
	ok, reason := wireschema.Compatible(rec, deployed)
	if !ok {
		return true, "input schema skew: " + reason
	}
	return false, ""
}

// resultShapeHold reports whether a recorded marker result
// may replay into the current fn OUT type.
func resultShapeHold(recorded *string, current wireschema.Schema) (bool, string) {
	if recorded == nil || *recorded == "" {
		return false, "" // grandfather: unversioned marker replays
	}
	if current.Version == "" {
		return true, "replay expectation unknown (fail closed)"
	}
	rec, err := wireschema.Parse(*recorded)
	if err != nil {
		return true, "recorded result shape unparsable: " + err.Error()
	}
	ok, reason := wireschema.Compatible(rec, current)
	if !ok {
		return true, "result schema skew: " + reason
	}
	return false, ""
}
