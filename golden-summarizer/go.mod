module github.com/PithomLabs/miniapps/golden-summarizer

// go 1.24: Studio's sandbox validation image runs go1.24.13 with
// GOTOOLCHAIN=local (see FullLoop evidence); the tree must build there.
// Matches the pre-migration floor (example.local module) and sdk's floor.
go 1.24

require github.com/PithomLabs/miniapp-studio/sdk v0.1.3

replace github.com/PithomLabs/miniapp-studio/sdk => ./third_party/sdk
