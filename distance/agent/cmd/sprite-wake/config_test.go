package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// validLoadArgs builds a passing argument set (caller mutates
// one field per negative case).
func validLoadArgs(t *testing.T) (model, digest, bin, cfg string) {
	t.Helper()
	dir := t.TempDir()
	model = filepath.Join(dir, "model.json")
	raw := []byte(`{"scripted":true}`)
	if err := os.WriteFile(model, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	digest = hex.EncodeToString(sum[:])
	bin = filepath.Join(dir, "agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg = filepath.Join(dir, "wake.json")
	js := `{"wake_bearer":"synthetic-wake-bearer-test-value-0000","agent_bootstrap":"synthetic-bootstrap-test-value-00000"}`
	if err := os.WriteFile(cfg, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	return model, digest, bin, cfg
}

func loadDefaults(model, digest, bin, cfg string) (string, string, int, string, string, string, string, string, string, string, int, time.Duration, time.Duration, time.Duration, string, time.Duration) {
	return cfg, "127.0.0.1", 18080, "https://edge.invalid/_agent", "tenant-test",
		bin, model, digest, "DISTANCE_AGENT_BOOTSTRAP", "test",
		2, 15 * time.Minute, 5 * time.Minute, time.Minute, "/.sprite/api.sock", 10 * time.Second
}

func TestLoadConfigValid(t *testing.T) {
	model, digest, bin, cfg := validLoadArgs(t)
	got, err := loadConfig(loadDefaults(model, digest, bin, cfg))
	if err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	if got.Tenant != "tenant-test" || got.MaxInflight != 2 || got.WakeBearer == "" || got.Bootstrap == "" {
		t.Fatalf("config mangled: %+v", got)
	}
}

func TestLoadConfigRefusals(t *testing.T) {
	model, digest, bin, cfg := validLoadArgs(t)
	base := func() (string, string, int, string, string, string, string, string, string, string, int, time.Duration, time.Duration, time.Duration, string, time.Duration) {
		return loadDefaults(model, digest, bin, cfg)
	}
	cases := map[string]func(*string, *string, *int, *string, *string, *string, *string, *string, *string, *string, *int, *time.Duration, *time.Duration, *time.Duration, *string, *time.Duration){
		"bad-bind": func(cp, b *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*b = "not-an-ip"
		},
		"bad-port": func(_ *string, _ *string, p *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*p = 0
		},
		"http-core": func(_ *string, _ *string, _ *int, cu *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*cu = "http://edge.invalid/_agent"
		},
		"userinfo-core": func(_ *string, _ *string, _ *int, cu *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*cu = "https://u@edge.invalid/"
		},
		"loopback-core": func(_ *string, _ *string, _ *int, cu *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*cu = "https://127.0.0.1:8082/"
		},
		"empty-tenant": func(_ *string, _ *string, _ *int, _ *string, tn *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*tn = ""
		},
		"bad-bin": func(_ *string, _ *string, _ *int, _ *string, _ *string, bn *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*bn = "/nonexistent"
		},
		"empty-script": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, ms *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*ms = ""
		},
		"missing-script": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, ms *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*ms = "/nonexistent/model.json"
		},
		"empty-digest": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, dg *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*dg = ""
		},
		"digest-mismatch": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, dg *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*dg = "0000000000000000000000000000000000000000000000000000000000000000"
		},
		"bad-inflight": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, mi *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*mi = 0
		},
		"heartbeat-gte-expire": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, te *time.Duration, hb *time.Duration, _ *string, _ *time.Duration) {
			*hb, *te = 5*time.Minute, 5*time.Minute
		},
		"expire-over-hour": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, te *time.Duration, hb *time.Duration, _ *string, _ *time.Duration) {
			*te, *hb = 2*time.Hour, time.Minute
		},
		"empty-config": func(cp *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*cp = ""
		},
		"missing-config": func(cp *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*cp = "/nonexistent/wake.json"
		},
		"bootstrap-name-equals": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, be *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*be = "A=B"
		},
		"bootstrap-name-space": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, be *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*be = "MY VAR"
		},
		"bootstrap-name-digit": func(_ *string, _ *string, _ *int, _ *string, _ *string, _ *string, _ *string, _ *string, be *string, _ *string, _ *int, _ *time.Duration, _ *time.Duration, _ *time.Duration, _ *string, _ *time.Duration) {
			*be = "9LIVES"
		},
	}
	for name, mut := range cases {
		cp, b, p, cu, tn, bn, ms, dg, be, cb, mi, mr, te, hb, ts, sw := base()
		mut(&cp, &b, &p, &cu, &tn, &bn, &ms, &dg, &be, &cb, &mi, &mr, &te, &hb, &ts, &sw)
		if _, err := loadConfig(cp, b, p, cu, tn, bn, ms, dg, be, cb, mi, mr, te, hb, ts, sw); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// Config-file hardening: group/other readability refuses,
// malformed JSON refuses, short secrets refuse.
func TestLoadFileConfigHardening(t *testing.T) {
	dir := t.TempDir()
	world := filepath.Join(dir, "world.json")
	js := `{"wake_bearer":"synthetic-wake-bearer-test-value-0000","agent_bootstrap":"synthetic-bootstrap-test-value-00000"}`
	if err := os.WriteFile(world, []byte(js), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadFileConfig(world); err == nil {
		t.Error("accepted 0644 secret file")
	}
	grp := filepath.Join(dir, "grp.json")
	if err := os.WriteFile(grp, []byte(js), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := loadFileConfig(grp); err == nil {
		t.Error("accepted 0640 secret file")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"wake_bearer":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadFileConfig(bad); err == nil {
		t.Error("accepted malformed JSON")
	}
	short := filepath.Join(dir, "short.json")
	if err := os.WriteFile(short, []byte(`{"wake_bearer":"short","agent_bootstrap":"short"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadFileConfig(short); err == nil {
		t.Error("accepted short secrets")
	}
}
