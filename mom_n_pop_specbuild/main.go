// Command specbuild runs the deterministic Studio generation lane
// for a workspace Miniapp: validate the GenerationInput, build the
// MiniappSpec, strict-validate it, and write miniappspec.json +
// provenance.json beside the input. The model half (intent → input)
// is NOT RUN here — see provenance.json.
//
// Usage: go run ./specbuild --app estimator --dir spec
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/PithomLabs/miniapp-studio/genbuild"
	"github.com/PithomLabs/miniapp-studio/geninput"
	"github.com/PithomLabs/miniapp-studio/spec"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "specbuild:", err)
		os.Exit(1)
	}
}

func run() error {
	app := flag.String("app", "", "miniapp id (input: <dir>/<app>-input.json)")
	dir := flag.String("dir", "spec", "spec directory")
	flag.Parse()
	if *app == "" {
		return fmt.Errorf("--app required")
	}
	raw, err := os.ReadFile(filepath.Join(*dir, *app+"-input.json"))
	if err != nil {
		return err
	}
	in, errs := geninput.Validate(raw)
	if len(errs) != 0 {
		return fmt.Errorf("input invalid: %v", errs)
	}
	built, err := genbuild.Build(in, genbuild.BuildContext{
		AppID: *app, Owner: "workspace-owner", Now: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(built, "", "  ")
	if err != nil {
		return err
	}
	if _, errs := spec.Validate(out); len(errs) != 0 {
		return fmt.Errorf("spec invalid: %v", errs)
	}
	sum := sha256.Sum256(out)
	if err := os.WriteFile(filepath.Join(*dir, *app+"-miniappspec.json"), append(out, '\n'), 0644); err != nil {
		return err
	}
	prov := map[string]string{
		"app":                *app,
		"spec_digest_sha256": hex.EncodeToString(sum[:]),
		"builder":            genbuild.BuilderVersion,
		"model":              "NOT_RUN (hand-authored input; OpenCode lane needs owner model credentials)",
		"built_at":           time.Now().UTC().Format(time.RFC3339),
	}
	praw, _ := json.MarshalIndent(prov, "", "  ")
	return os.WriteFile(filepath.Join(*dir, *app+"-provenance.json"), append(praw, '\n'), 0644)
}
