package fx

// Response envelopes (P7-REM-F04): confirmed effect responses
// journal as self-describing evidence (capability provenance +
// response wireschema + data), so redelivery replays compare
// recorded-vs-current Resp shapes BEFORE unmarshaling (hold on
// skew — never reinterpret). Legacy (unenveloped) evidence
// grandfathers (pre-enforcement rows replay as before).
//
// The envelope lives INSIDE journal CloseEvidence (frozen
// kernel tables gain no columns — atomic with the decide by
// construction, no side-table window). Only CONFIRMED
// response evidence envelopes; failure/denied/unknown evidence
// keeps its prefix matchers byte-identical.

import (
	"encoding/json"
	"strings"

	"github.com/PithomLabs/miniapp-studio/wireschema"
)

// envelopePrefix frames response envelopes (matches the
// \x1f-frame precedent; unambiguous vs raw response JSON).
const envelopePrefix = "\x1fFxEnv1\n"

// envelope is the framed body (data kept raw — no re-encode loss).
type envelope struct {
	Cap    string            `json:"cap"`
	Schema wireschema.Schema `json:"schema"`
	Data   json.RawMessage   `json:"data"`
}

// envelopeResponse frames raw response bytes with capability
// provenance + the value-derived response shape. Errors fail
// the try ambiguous (never record an unframed success).
func envelopeResponse(capID string, shape wireschema.Schema, data []byte) (string, error) {
	raw, err := json.Marshal(envelope{Cap: capID, Schema: shape, Data: data})
	if err != nil {
		return "", err
	}
	return envelopePrefix + string(raw), nil
}

// unenvelopeResponse splits framed evidence (enveloped=false
// for legacy raw responses — grandfather path).
func unenvelopeResponse(evidence string) (data []byte, capID string, schema wireschema.Schema, enveloped bool, err error) {
	if !strings.HasPrefix(evidence, envelopePrefix) {
		return []byte(evidence), "", wireschema.Schema{}, false, nil
	}
	var env envelope
	if err := json.Unmarshal([]byte(strings.TrimPrefix(evidence, envelopePrefix)), &env); err != nil {
		return nil, "", wireschema.Schema{}, true, err
	}
	return []byte(env.Data), env.Cap, env.Schema, true, nil
}
