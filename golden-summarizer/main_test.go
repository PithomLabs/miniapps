package main

import (
	"strings"
	"testing"
)

// Key derivation is the idempotency root: same input, same
// key, always. These tests call the REAL derivation funcs
// wired into the Specs above — never mirrors.
func TestRequestKeyStable(t *testing.T) {
	a, b := RequestKey(DocInput{ID: "x", BlobRef: "b1"}), RequestKey(DocInput{ID: "x", BlobRef: "b2"})
	if a != b {
		t.Fatalf("same ID, different keys: %q vs %q", a, b)
	}
	if !strings.HasPrefix(a, "summary-request:") {
		t.Fatalf("key = %q", a)
	}
}

func TestJobKeyStable(t *testing.T) {
	if RequestKey(DocInput{ID: "x"}) == JobKey(DocInput{ID: "x"}) {
		t.Fatal("command and job keys collide")
	}
	if got := JobKey(DocInput{ID: "x"}); got != "summary-job:x" {
		t.Fatalf("key = %q", got)
	}
}

func TestInputValidation(t *testing.T) {
	for _, in := range []DocInput{{}, {ID: "x"}, {BlobRef: "b"}} {
		if ValidateInput(in) == nil {
			t.Fatalf("invalid input accepted: %+v", in)
		}
	}
	if err := ValidateInput(DocInput{ID: "x", BlobRef: "b"}); err != nil {
		t.Fatalf("valid input refused: %v", err)
	}
}
