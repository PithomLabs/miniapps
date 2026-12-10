module github.com/PithomLabs/miniapps/mom-n-pop

// Go floor 1.27.3 is FORCED by the drift-gated mirrors (kernel/t1/
// runtime declare go 1.27.3 upstream; `go mod tidy` maintains the main
// floor at the graph maximum, so a lower floor does not survive tidy).
// Consequence: Studio's sandbox validation image (go1.24.13,
// GOTOOLCHAIN=local) cannot build this tree — FullLoop validation is
// N/A by mechanism (proven loud-fail, D-P1-10), restoring it needs the
// E-followup (sandbox toolchain upgrade + module-cache seeding).
go 1.27.3

require (
	github.com/PithomLabs/miniapp-studio/kernel v0.1.4
	github.com/PithomLabs/miniapp-studio/runtime v0.1.4
	github.com/PithomLabs/miniapp-studio/sdk v0.1.3
	github.com/jackc/pgx/v5 v5.13.0
	github.com/riverqueue/river v0.51.2
	github.com/riverqueue/river/riverdriver/riverpgxv5 v0.51.2
)

require (
	github.com/PithomLabs/miniapp-studio v0.1.4-0.20261208224822-08ccb9c88820 // indirect
	github.com/PithomLabs/miniapp-studio/t1 v0.1.4 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/riverqueue/river/riverdriver v0.51.2 // indirect
	github.com/riverqueue/river/rivershared v0.51.2 // indirect
	github.com/riverqueue/river/rivertype v0.51.2 // indirect
	github.com/tidwall/gjson v1.20.0 // indirect
	github.com/tidwall/match v1.2.0 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace (
	github.com/PithomLabs/miniapp-studio/kernel => ./third_party/kernel
	github.com/PithomLabs/miniapp-studio/runtime => ./third_party/runtime
	github.com/PithomLabs/miniapp-studio/sdk => ./third_party/sdk
	github.com/PithomLabs/miniapp-studio/t1 => ./third_party/t1
)
