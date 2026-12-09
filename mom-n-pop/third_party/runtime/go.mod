module github.com/PithomLabs/miniapp-studio/runtime

go 1.27.3

require (
	github.com/PithomLabs/miniapp-studio v0.0.0
	github.com/PithomLabs/miniapp-studio/kernel v0.0.0-00010101000000-000000000000
	github.com/PithomLabs/miniapp-studio/sdk v0.0.0
	github.com/PithomLabs/miniapp-studio/t1 v0.0.0-00010101000000-000000000000
	github.com/jackc/pgx/v5 v5.13.0
	github.com/riverqueue/river v0.51.2
	github.com/riverqueue/river/riverdriver/riverpgxv5 v0.51.2
	github.com/riverqueue/river/rivertype v0.51.2
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/riverqueue/river/riverdriver v0.51.2 // indirect
	github.com/riverqueue/river/rivershared v0.51.2 // indirect
	github.com/tidwall/gjson v1.20.0 // indirect
	github.com/tidwall/match v1.2.0 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace github.com/PithomLabs/miniapp-studio/kernel => ../kernel

replace github.com/PithomLabs/miniapp-studio/sdk => ../sdk

replace github.com/PithomLabs/miniapp-studio/t1 => ../t1

// Main-module replace: runtime imports exactly four root
// packages (M-13 audited — the old "flowtranslate ONLY"
// comment was stale): flowtranslate (execb manifests),
// admit (operator contract diff/check), wireschema
// (F-04 bind-time wire shapes), secretspan (M-10 output
// redaction). flowtranslate/wireschema/secretspan are
// stdlib-only leaves; admit pulls spec + x/mod. None import
// runtime back (verified — the DAG holds, no cycle);
// runtime/go.mod is outside the policy gate's scanned trees.
replace github.com/PithomLabs/miniapp-studio => ../
