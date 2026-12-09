package main

import (
	"strings"
	"testing"

	"github.com/PithomLabs/miniapp-studio/t1/config"
)

func TestLoadBaseConfigDefaults(t *testing.T) {
	t.Setenv("ESTIMATOR_DATABASE_URL", "postgres://db/x")
	t.Setenv("ESTIMATOR_RATECARD", "")
	t.Setenv("ESTIMATOR_TENANT", "")
	t.Setenv("ESTIMATOR_ACTOR", "")
	t.Setenv("ESTIMATOR_ADDR", "")
	cfg, err := loadBaseConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DSN != "postgres://db/x" || cfg.RateCard != "config/ratecard.json" ||
		cfg.Tenant != "local" || cfg.Actor != "local-operator" || cfg.Addr != "127.0.0.1:8080" {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.Sender != "sim" {
		t.Fatalf("sender = %q", cfg.Sender)
	}
}

func TestLoadBaseConfigMissingDSNFails(t *testing.T) {
	t.Setenv("ESTIMATOR_DATABASE_URL", "")
	if _, err := loadBaseConfig(); err == nil {
		t.Fatal("missing DSN accepted")
	}
}

func TestLoadServeConfigRequiresTokens(t *testing.T) {
	t.Setenv("ESTIMATOR_DATABASE_URL", "postgres://db/x")
	t.Setenv("ESTIMATOR_OPERATOR_TOKEN", "")
	t.Setenv("ESTIMATOR_WEBHOOK_TOKEN", "")
	_, err := loadServeConfig()
	if err == nil {
		t.Fatal("missing tokens accepted")
	}
	// Complete report names BOTH missing vars (fail-fast, never first-only).
	if !strings.Contains(err.Error(), "OPERATOR_TOKEN") || !strings.Contains(err.Error(), "WEBHOOK_TOKEN") {
		t.Fatalf("error = %v, want both missing vars", err)
	}
}

func TestConfigSecretsRedacted(t *testing.T) {
	t.Setenv("ESTIMATOR_DATABASE_URL", "postgres://canary:secret@db/x")
	t.Setenv("ESTIMATOR_OPERATOR_TOKEN", "canary-opaque")
	t.Setenv("ESTIMATOR_WEBHOOK_TOKEN", "canary-hook")
	t.Setenv("ESTIMATOR_ADDR", "")
	t.Setenv("ESTIMATOR_TENANT", "acme")
	snap, err := config.LoadEnv("ESTIMATOR_", serveFields())
	if err != nil {
		t.Fatal(err)
	}
	red := snap.Redacted()
	for k, v := range red {
		if strings.Contains(v, "canary") || strings.Contains(v, "secret@") {
			t.Fatalf("secret visible at %s", k)
		}
	}
	if red["DATABASE_URL"] != config.MaskedValue || red["OPERATOR_TOKEN"] != config.MaskedValue ||
		red["WEBHOOK_TOKEN"] != config.MaskedValue {
		t.Fatalf("redacted = %v", red)
	}
	// Non-secrets stay visible (explicit value + default).
	if red["TENANT"] != "acme" || red["ADDR"] != "127.0.0.1:8080" {
		t.Fatalf("non-secrets wrong: %v", red)
	}
}
