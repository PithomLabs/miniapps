package agentapi

import (
	"encoding/json"
	"errors"
	"net/http"
)

// Error codes (stable wire vocabulary; messages are human hints, the
// code is the contract).
const (
	ErrCodeValidation = "validation"
	ErrCodeAuth       = "auth"
	ErrCodeFenced     = "fenced"
	ErrCodeNotFound   = "not_found"
	ErrCodeConflict   = "conflict"
	ErrCodeGone       = "gone"
	ErrCodeInternal   = "internal"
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
// rejected (v1-style strictness at the transport edge too).
func decodeStrict(w http.ResponseWriter, r *http.Request, maxBytes int64, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if dec.Decode(&extra) == nil {
		return errors.New("agentapi: trailing body")
	}
	return nil
}
