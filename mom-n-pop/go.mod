module github.com/PithomLabs/miniapps/mom-n-pop

// go 1.24: Studio's sandbox validation image runs go1.24.13 with
// GOTOOLCHAIN=local and validates THIS module (flattened post-P1;
// pre-move only the go1.24 root was in scope). The tree must build
// there — do not raise without upgrading the validator toolchain.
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
