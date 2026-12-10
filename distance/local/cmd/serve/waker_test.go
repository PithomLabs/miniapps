package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PithomLabs/miniapps/distance/local"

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

// childEnv separation: the UI child gets relay config only
// (never the DSN, bootstrap, sprite, or notify secrets); the
// Core child gets its four config groups; unknowns get PATH.
func TestChildEnvSeparation(t *testing.T) {
	full := map[string]string{
		"PATH":                        "/usr/bin",
		"DISTANCE_DATABASE_URL":       "postgres://dsn",
		"DISTANCE_AGENT_BOOTSTRAP":    "boot",
		"DISTANCE_UI_SERVICE_TOKEN":   "svc",
		"DISTANCE_UI_SESSION_SECRET":  "sess",
		"DISTANCE_CORE_URL":           "http://127.0.0.1:8082",
		"DISTANCE_CORE_PORT":          "8082",
		"DISTANCE_UI_BIND":            "0.0.0.0",
		"DISTANCE_DEMO_NOTIFY_URL":    "http://127.0.0.1:18099",
		"DISTANCE_NOTIFY_PORT":        "18099",
		"DISTANCE_SPRITE_WAKE_URL":    "https://sprite.invalid",
		"DISTANCE_SPRITE_WAKE_TOKEN":  "tok",
		"DISTANCE_AGENT_BIN":          "/bin/agent",
		"DISTANCE_AGENT_MODEL_SCRIPT": "/model.json",
		"HOME":                        "/root",
		"AWS_SECRET_ACCESS_KEY":       "nope",
	}
	for k, v := range full {
		t.Setenv(k, v)
	}
	has := func(env []string, k string) bool {
		for _, kv := range env {
			if kk, _, ok := strings.Cut(kv, "="); ok && kk == k {
				return true
			}
		}
		return false
	}
	ui := childEnv(local.RoleUI)
	for _, want := range []string{"PATH", "DISTANCE_CORE_URL", "DISTANCE_CORE_PORT",
		"DISTANCE_UI_SERVICE_TOKEN", "DISTANCE_UI_SESSION_SECRET", "DISTANCE_UI_BIND"} {
		if !has(ui, want) {
			t.Errorf("ui env misses %s", want)
		}
	}
	for _, no := range []string{"DISTANCE_DATABASE_URL", "DISTANCE_AGENT_BOOTSTRAP",
		"DISTANCE_SPRITE_WAKE_URL", "DISTANCE_SPRITE_WAKE_TOKEN",
		"DISTANCE_DEMO_NOTIFY_URL", "DISTANCE_NOTIFY_PORT",
		"DISTANCE_AGENT_BIN", "DISTANCE_AGENT_MODEL_SCRIPT",
		"HOME", "AWS_SECRET_ACCESS_KEY"} {
		if has(ui, no) {
			t.Errorf("ui env leaks %s", no)
		}
	}
	core := childEnv(local.RoleCore)
	for _, want := range []string{"PATH", "DISTANCE_DATABASE_URL", "DISTANCE_AGENT_BOOTSTRAP",
		"DISTANCE_UI_SERVICE_TOKEN", "DISTANCE_DEMO_NOTIFY_URL", "DISTANCE_NOTIFY_PORT",
		"DISTANCE_SPRITE_WAKE_URL", "DISTANCE_SPRITE_WAKE_TOKEN",
		"DISTANCE_AGENT_BIN", "DISTANCE_AGENT_MODEL_SCRIPT"} {
		if !has(core, want) {
			t.Errorf("core env misses %s", want)
		}
	}
	for _, no := range []string{"DISTANCE_UI_SESSION_SECRET", "DISTANCE_CORE_URL",
		"DISTANCE_CORE_PORT", "DISTANCE_UI_BIND", "HOME", "AWS_SECRET_ACCESS_KEY"} {
		if has(core, no) {
			t.Errorf("core env leaks %s", no)
		}
	}
	other := childEnv("agent")
	if len(other) != 1 || !has(other, "PATH") {
		t.Errorf("unknown role env: %q (want PATH only)", other)
	}
}
