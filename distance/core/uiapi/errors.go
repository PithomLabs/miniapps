package uiapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Error codes (same wire vocabulary as the agent API: the code is
// the contract, messages are human hints).
const (
	ErrCodeValidation = "validation"
	ErrCodeAuth       = "auth"
	ErrCodeNotFound   = "not_found"
	ErrCodeGone       = "gone"
	ErrCodeInternal   = "internal"
)

const (
	serviceMinBytes = 32
	// maxBodyBytes bounds intake-sized posts; message bodies carry
	// a separate lower cap (maxMsgBytes) enforced by validation.
	maxBodyBytes = 16 << 10
	maxMsgBytes  = 8 << 10
)

type wireError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	var e wireError
	e.Error.Code = code
	e.Error.Message = msg
	_ = json.NewEncoder(w).Encode(e)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeStrict reads a bounded JSON body with unknown fields
// rejected (fail-closed: tenant/contact smuggling attempts refuse
// instead of being silently ignored).
func decodeStrict(w http.ResponseWriter, r *http.Request, maxBytes int64, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if dec.Decode(&extra) == nil {
		return errors.New("uiapi: trailing body")
	}
	return nil
}

// bearerToken extracts the service bearer (shape-validated only;
// the hash comparison happens in the caller).
func bearerToken(r *http.Request) ([]byte, error) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return nil, errors.New("uiapi: bearer required")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("uiapi: bearer required")
	}
	return []byte(raw), nil
}

// checkService compares the presented bearer against the configured
// hash (constant time). One credential, one comparison — the UI
// process holds it server-side; it never reaches the browser.
func checkService(configuredHash, presented []byte) error {
	sum := sha256.Sum256(presented)
	if subtle.ConstantTimeCompare(configuredHash, sum[:]) != 1 {
		return errors.New("uiapi: bad service credential")
	}
	return nil
}
