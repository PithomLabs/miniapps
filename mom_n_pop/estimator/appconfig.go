package main

import (
	"github.com/PithomLabs/miniapp-studio/t1/config"
)

// AppConfig is the estimator's typed boot configuration (single
// choke point: every entry path loads through here, never raw
// os.Getenv). Secrets never print (see Redacted).
type AppConfig struct {
	DSN      string
	RateCard string
	Tenant   string
	Actor    string
	Addr     string
	OpToken  string
	WhToken  string
	Tenants  string
	Sender   string
	TLSCert  string
	TLSKey   string
}

// baseFields declares DSN + operational values (CLI + serve).
func baseFields() []config.Field {
	return []config.Field{
		{Name: "DATABASE_URL", Required: true, Secret: true, Desc: "Miniapp-owned Postgres DSN"},
		{Name: "RATECARD", Default: "config/ratecard.json", Desc: "Rate card JSON path"},
		{Name: "TENANT", Default: "local", Desc: "Tenant id"},
		{Name: "ACTOR", Default: "local-operator", Desc: "Audit actor (CLI identity)"},
		{Name: "ADDR", Default: "127.0.0.1:8080", Desc: "Serve address"},
		{Name: "TENANTS", Desc: "CSV tenant allowlist (River fencing)"},
		{Name: "SENDER", Default: "sim", Desc: "Provider name"},
		{Name: "TLS_CERT", Desc: "TLS cert file (HTTPS serve)"},
		{Name: "TLS_KEY", Secret: true, Desc: "TLS key file (HTTPS serve)"},
	}
}

// serveFields adds the serve-required tokens.
func serveFields() []config.Field {
	return append(baseFields(),
		config.Field{Name: "OPERATOR_TOKEN", Required: true, Secret: true, Desc: "UI login token"},
		config.Field{Name: "WEBHOOK_TOKEN", Required: true, Secret: true, Desc: "Webhook bearer token"},
	)
}

// loadBaseConfig loads CLI-usable configuration (tokens optional).
func loadBaseConfig() (AppConfig, error) {
	return loadConfig(baseFields())
}

// loadServeConfig loads serving configuration (tokens required).
func loadServeConfig() (AppConfig, error) {
	return loadConfig(serveFields())
}

func loadConfig(fields []config.Field) (AppConfig, error) {
	snap, err := config.LoadEnv("ESTIMATOR_", fields)
	if err != nil {
		return AppConfig{}, err
	}
	return AppConfig{
		DSN:      snap.Get("DATABASE_URL"),
		RateCard: snap.Get("RATECARD"),
		Tenant:   snap.Get("TENANT"),
		Actor:    snap.Get("ACTOR"),
		Addr:     snap.Get("ADDR"),
		OpToken:  snap.Get("OPERATOR_TOKEN"),
		WhToken:  snap.Get("WEBHOOK_TOKEN"),
		Tenants:  snap.Get("TENANTS"),
		Sender:   snap.Get("SENDER"),
		TLSCert:  snap.Get("TLS_CERT"),
		TLSKey:   snap.Get("TLS_KEY"),
	}, nil
}
