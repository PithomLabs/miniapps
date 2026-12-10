package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PithomLabs/miniapps/distance/core/wake"
	"github.com/PithomLabs/miniapps/distance/core/worker"
)

// selectWaker precedence: explicit Sprite config wins (fail
// closed on a half pair); else sidecar; else manual. The three
// never mix.
func TestSelectWaker(t *testing.T) {
	envOf := func(kv map[string]string) func(string) string {
		return func(k string) string { return kv[k] }
	}
	self := "http://127.0.0.1:8082"

	// Sprite wins when fully configured (even with a binary set).
	w, how, err := selectWaker(envOf(map[string]string{
		"DISTANCE_SPRITE_WAKE_URL":   "https://sprite-1.o.sprites.app",
		"DISTANCE_SPRITE_WAKE_TOKEN": "tok-1",
		"DISTANCE_AGENT_BIN":         "/bin/true",
	}), self, "core")
	if err != nil {
		t.Fatalf("sprite select: %v", err)
	}
	if _, ok := w.(*wake.RemoteSprite); !ok {
		t.Fatalf("type: %T (want *wake.RemoteSprite)", w)
	}
	if !strings.Contains(how, "remote") {
		t.Fatalf("how: %q", how)
	}
	// Half-present pair fails closed.
	for _, kv := range []map[string]string{
		{"DISTANCE_SPRITE_WAKE_URL": "https://sprite-1.o.sprites.app"},
		{"DISTANCE_SPRITE_WAKE_URL": "http://sprite-1.o.sprites.app", "DISTANCE_SPRITE_WAKE_TOKEN": "t"},
	} {
		if _, _, err := selectWaker(envOf(kv), self, "core"); err == nil {
			t.Fatalf("half pair accepted: %v", kv)
		}
	}
	// Sidecar when a binary resolves and no sprite config.
	bin := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w, how, err = selectWaker(envOf(map[string]string{"DISTANCE_AGENT_BIN": bin}), self, "core")
	if err != nil {
		t.Fatalf("sidecar select: %v", err)
	}
	if _, ok := w.(*wake.Sidecar); !ok {
		t.Fatalf("type: %T (want *wake.Sidecar)", w)
	}
	if !strings.Contains(how, "sidecar") {
		t.Fatalf("how: %q", how)
	}
	// Explicit-but-bad binary fails closed (never silent manual).
	if _, _, err := selectWaker(envOf(map[string]string{"DISTANCE_AGENT_BIN": "/nonexistent/agent"}), self, "core"); err == nil {
		t.Fatal("bad explicit binary accepted")
	}
	// Manual fallback when nothing resolves (no env, no
	// sibling, nothing named agent on PATH).
	if _, err := exec.LookPath("agent"); err == nil {
		t.Fatal("test assumption broken: `agent` resolvable on PATH")
	}
	w, how, err = selectWaker(envOf(map[string]string{}), self, "core")
	if err != nil {
		t.Fatalf("manual select: %v", err)
	}
	if _, ok := w.(wake.Manual); !ok {
		t.Fatalf("type: %T (want wake.Manual)", w)
	}
	if !strings.Contains(how, "manual") {
		t.Fatalf("how: %q", how)
	}
	var _ worker.Waker = w
}
