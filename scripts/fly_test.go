package scripts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stubFly is a fake flyctl (written per-test, never shipped):
// dispatches on subcommands via STUB_* fixtures, records argv +
// secret-import stdin for assertions. Tests run with cwd =
// scripts/, so fly/ is local and ../.fly stays untouched via
// FLY_DIR_OVERRIDE.
const stubFly = `#!/usr/bin/env bash
# shellcheck disable=all
echo "ARGV:$*" >> "$STUB_ARGV_LOG"
case "$1 $2" in
  "version"|"version ") echo "flyctl v9.9.9-test";;
  "auth whoami") [ "${STUB_LOGIN:-1}" = 1 ] && echo "${STUB_IDENTITY:-owner-test@example.invalid}" || exit 1;;
  "sprites --help"|"sprites ") [ "${STUB_SPRITES:-1}" = 1 ] || exit 1; echo "sprites ok";;
  "orgs list") echo "${STUB_ORGS:-[]}";;
  "apps list") echo "${STUB_APPS:-[]}";;
  "apps create") echo "created";;
  "apps destroy") echo "destroyed";;
  "sprites list") printf '%s' "${STUB_SPRITES:-}";;
  "sprites info") printf 'Name: stub-sprite\nOrganization: %s\nURL: %s\n' "${STUB_HANDLE:-stub-handle-000}" "${STUB_SPRITE_URL:-https://stub-test.sprites.app}";;
  "sprites exec") if printf '%s' "$*" | grep -q "services get"; then printf '%s' "${STUB_SERVICE:-}"; elif printf '%s' "$*" | grep -q "sha256sum"; then printf '%s' "${STUB_SHA:-}"; else printf '%s' "${STUB_EXEC:-}"; fi;;
  "sprites config") echo "url-auth updated";;
  "sprites destroy") echo "sprite destroyed";;
  "sprites file") echo "pushed";;
  "sprites api") printf '%s' "${STUB_API:-}";;
  "sprites create") echo "sprite created";;
  "secrets import") if printf '%s' "$*" | grep -q -- "-o "; then echo "stub: unknown shorthand flag: 'o'" >&2; exit 1; fi; cat > "$STUB_SECRET_STDIN"; echo "imported";;
  "secrets list") if printf '%s' "$*" | grep -q -- "-o "; then echo "stub: unknown shorthand flag: 'o'" >&2; exit 1; fi; echo "${STUB_SECRETS:-[]}";;
  "machine list") echo "${STUB_MACHINES:-[]}";;
  "machine stop") echo "stopped $3";;
  "releases -a") echo "${STUB_RELEASES:-[]}";;
  "volumes list") echo "${STUB_VOLUMES:-[]}";;
  "ips list") printf '%s' "${STUB_IPS:-[]}";;

  "platform regions") echo "${STUB_REGIONS:-iad sin}";;
  "status ") echo "app status ok";;
  "checks list") echo "checks ok";;
  "deploy ") echo "deployed";;
  *) echo "stub: unknown: $*" >&2; exit 1;;
esac
`

func writeStub(t *testing.T) (flybin, argvLog string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "fly")
	if err := os.WriteFile(p, []byte(stubFly), 0o755); err != nil {
		t.Fatal(err)
	}
	return p, filepath.Join(dir, "argv.log")
}

func flyEnv(t *testing.T, flybin string) {
	t.Helper()
	t.Setenv("FLYBIN", flybin)
	t.Setenv("FLY_DIR_OVERRIDE", t.TempDir())
	t.Setenv("STUB_ARGV_LOG", filepath.Join(t.TempDir(), "argv.log"))
}

func runFly(t *testing.T, script string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join("fly", script)}, args...)...)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return string(out), code
}

// The harness stub itself parses (a broken stub fails every
// test with misleading errors — check it first, explicitly).
func TestFlyStubParses(t *testing.T) {
	flybin, _ := writeStub(t)
	if out, err := exec.Command("bash", "-n", flybin).CombinedOutput(); err != nil {
		t.Fatalf("stub syntax: %v\n%s", err, out)
	}
}

// stubNeon is a fake neon CLI (written per-test, never shipped):
// serves fixture JSON for projects/endpoints/branches via
// STUB_NEON_* env. Exit codes simulate auth/API outages.
const stubNeon = `#!/usr/bin/env bash
# shellcheck disable=all
if [ -n "${STUB_NEON_DEAD:-}" ] && [ "$1" != "me" ]; then exit 1; fi
if [ "$1" = "me" ]; then exit ${STUB_NEON_AUTH_EXIT:-0}; fi
neon_default() {
  if [ -n "$2" ]; then printf '%s' "$2"; else printf '%s' "$3"; fi
}
if [ "$1" = "projects" ] && [ "$2" = "list" ]; then
  neon_default x "$STUB_NEON_PROJECTS" '{"projects":[{"id":"proj-test-1"}]}'
  exit 0
fi
if [ "$1" = "api" ]; then
  path="$2"
  case "$path" in
    */endpoints)
      neon_default x "$STUB_NEON_ENDPOINTS" '{"endpoints":[]}'
      exit 0
      ;;
    */branches/*)
      bid="${path##*/branches/}"
      bid="${bid%%/*}"
      python3 -c 'import json,os,sys; b=json.loads(os.environ.get("STUB_NEON_BRANCHES","{}")).get(sys.argv[1]); print(json.dumps({"branch":b})) if b else sys.exit(1)' "$bid"
      exit $?
      ;;
  esac
fi
echo "neon-stub: unknown: $*" >&2
exit 1
`

func writeNeonStub(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "neon")
	if err := os.WriteFile(p, []byte(stubNeon), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// All suite scripts parse.
func TestFlyScriptsParse(t *testing.T) {
	for _, s := range []string{"lib.sh", "preflight.sh", "owner-bind.sh", "deploy.sh", "status.sh", "proof.sh", "stop.sh", "destroy.sh"} {
		out, err := exec.Command("bash", "-n", filepath.Join("fly", s)).CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", s, err, out)
		}
	}
}

// secret_scan fails tainted files, passes clean ones.
func TestFlySecretScan(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	tainted := filepath.Join(t.TempDir(), "t.log")
	clean := filepath.Join(t.TempDir(), "c.log")
	mustWrite := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		body string
		bad  bool
	}{
		{"dsn", "x postgres://u:" + "pw@h/db y", true},
		{"bearer", "Authorization: Bearer " + "abcdefghijklmnop", true},
		{"wake-key", `{"wake_bearer":"x"}`, true},
		{"token-assign", "DISTANCE_UI_SERVICE_TOKEN=abc", true},
		{"dsn-assign", "DISTANCE_DATABASE_URL=post", true},
		{"clean-names", "secrets: DISTANCE_UI_SERVICE_TOKEN DISTANCE_DATABASE_URL", false},
		{"clean-digest", "digest_boot=9f2c…", false},
		{"clean-url", "ui=https://distance-ref-live.fly.dev", false},
	} {
		mustWrite(tainted, tc.body+"\n")
		cmd := exec.Command("bash", "-c", `. fly/lib.sh; secret_scan "$1"`, "x", tainted)
		err := cmd.Run()
		if tc.bad && err == nil {
			t.Errorf("%s: taint not caught", tc.name)
		}
		if !tc.bad && err != nil {
			t.Errorf("%s: clean file refused", tc.name)
		}
	}
	mustWrite(clean, "all clear\n")
}

// Scrub removes the authenticated identity AND the Sprites
// account handle (auto-resolved from our sprite's info) from a
// stream. Regression: sprites info once leaked the handle into
// a WP6 transcript (caught pre-commit, file deleted).
func TestFlyScrub(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	t.Setenv("STUB_IDENTITY", "owner-test@example.invalid")
	t.Setenv("STUB_HANDLE", "handle-test-000")
	cmd := exec.Command("bash", "-c", `. fly/lib.sh; printf 'login owner-test@example.invalid org handle-test-000 ok\n' | fly_scrub`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "owner-test@example.invalid") {
		t.Fatalf("identity not scrubbed: %q", out)
	}
	if strings.Contains(string(out), "handle-test-000") {
		t.Fatalf("handle not scrubbed: %q", out)
	}
	if strings.Count(string(out), "redacted") < 2 {
		t.Fatalf("want 2 redaction markers: %q", out)
	}
}

// Preflight: ready path + every refusal.
func TestFlyPreflight(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	t.Setenv("STUB_ORGS", `{"personal":"Redacted Name"}`)
	out, code := runFly(t, "preflight.sh")
	if code != 0 {
		t.Fatalf("ready path blocked:\n%s", out)
	}
	if strings.Contains(out, "owner-test@example.invalid") {
		t.Fatal("preflight prints identity")
	}
	// No login blocks.
	t.Setenv("STUB_LOGIN", "0")
	if _, code := runFly(t, "preflight.sh"); code == 0 {
		t.Error("no-login accepted")
	}
	t.Setenv("STUB_LOGIN", "1")
	// Taken-but-empty app: convergable note, still READY.
	t.Setenv("STUB_APPS", `[{"Name":"distance-ref-live"}]`)
	if out, code := runFly(t, "preflight.sh"); code != 0 {
		t.Errorf("taken-but-empty blocked:\n%s", out)
	} else if !strings.Contains(out, "taken-but-empty") {
		t.Errorf("no converge note:\n%s", out)
	}
	// Taken with live state: BLOCKED, never adopt.
	t.Setenv("STUB_MACHINES", `[{"id":"m1"}]`)
	if out, code := runFly(t, "preflight.sh"); code == 0 {
		t.Error("taken app with machines accepted")
	} else if !strings.Contains(out, "live state") {
		t.Errorf("no live-state warning:\n%s", out)
	}
	t.Setenv("STUB_MACHINES", `[]`)
	// Taken with a dedicated (billable) IP: BLOCKED.
	t.Setenv("STUB_IPS", `[{"Type":"dedicated"}]`)
	if _, code := runFly(t, "preflight.sh"); code == 0 {
		t.Error("taken app with dedicated IP accepted")
	}
	t.Setenv("STUB_IPS", `[]`)
	t.Setenv("STUB_APPS", `[]`)
	t.Setenv("STUB_SPRITES", "distance-ref-agent")
	if _, code := runFly(t, "preflight.sh"); code == 0 {
		t.Error("taken sprite name accepted")
	}
	t.Setenv("STUB_SPRITES", "")
	// Missing region blocks.
	t.Setenv("STUB_REGIONS", "sin")
	if _, code := runFly(t, "preflight.sh"); code == 0 {
		t.Error("missing region accepted")
	}
}

// Deploy refuses unless bound (and calls nothing live).
func TestFlyDeployRefusesUnbound(t *testing.T) {
	flybin, argvLog := writeStub(t)
	flyEnv(t, flybin)
	t.Setenv("STUB_ARGV_LOG", argvLog)
	if out, code := runFly(t, "deploy.sh"); code == 0 {
		t.Fatalf("unbound deploy accepted:\n%s", out)
	}
	if raw, _ := os.ReadFile(argvLog); len(raw) != 0 {
		t.Fatalf("unbound deploy called fly: %q", raw)
	}
}

// Proof harness: unknown batteries refuse; unimplemented ones
// exit 3 (never a pass); missing deploy record refuses.
func TestFlyProofHarness(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	if _, code := runFly(t, "proof.sh", "bogus"); code == 0 {
		t.Error("proof without deploy record accepted")
	}
	dir := os.Getenv("FLY_DIR_OVERRIDE")
	rec := "ts=1\napp=distance-ref-live\nsprite=distance-ref-agent\nsprite_url=https://s.invalid\nui=https://u.invalid\nregion=iad\ngoarch=amd64\n"
	if err := os.WriteFile(filepath.Join(dir, "deployed"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code := runFly(t, "proof.sh", "bogus"); code != 2 {
		t.Errorf("unknown battery exit=%d (want 2)", code)
	}
	// Implemented batteries dispatch (they fail here only
	// because the fixture URLs are unroutable — the point is
	// they ATTEMPT, exit != 3).
	for _, b := range []string{"conversation", "lifecycle", "classes"} {
		if _, code := runFly(t, "proof.sh", b); code == 3 || code == 0 {
			t.Errorf("battery %s exit=%d (want nonzero, not 3)", b, code)
		}
	}
	// Failure transcripts are still captured (failures need
	// evidence too), scrubbed and scanned.
	evdir := t.TempDir()
	if _, code := runFly(t, "proof.sh", "conversation", evdir); code == 0 {
		t.Error("fixture battery passed (impossible)")
	}
	matches, err := filepath.Glob(filepath.Join(evdir, "proof-conversation-*.log"))
	if err != nil || len(matches) != 1 {
		t.Errorf("failure transcript missing: %v %v", matches, err)
	}
}

// scrub_staged removes staged values; missing staging passes
// through (backstop: secret_scan still applies downstream).
func TestFlyScrubStaged(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	dir := os.Getenv("FLY_DIR_OVERRIDE")
	staged := `{"agent_bootstrap":"synthetic-bootstrap-fixture-value-01","wake_bearer":"synthetic-wake-fixture-value-000002","ui_service":"x","ui_session":"y"}`
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(staged), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", `. fly/lib.sh; printf 'a synthetic-bootstrap-fixture-value-01 b synthetic-wake-fixture-value-000002 c\n' | scrub_staged`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "synthetic-bootstrap-fixture-value-01") ||
		strings.Contains(string(out), "synthetic-wake-fixture-value-000002") {
		t.Fatalf("staged value survives: %q", out)
	}
	if strings.Count(string(out), "[redacted]") != 2 {
		t.Fatalf("want 2 redactions: %q", out)
	}
}

// Stop refuses on live holds; proceeds when idle.
func TestFlyStop(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	dir := os.Getenv("FLY_DIR_OVERRIDE")
	rec := "ts=1\napp=distance-ref-live\nsprite=distance-ref-agent\nsprite_url=https://s.invalid\nui=https://u.invalid\nregion=iad\ngoarch=amd64\n"
	if err := os.WriteFile(filepath.Join(dir, "deployed"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_EXEC", `{"tasks":[{"name":"wake-1"}]}`)
	if out, code := runFly(t, "stop.sh"); code == 0 {
		t.Fatalf("stop with live holds accepted:\n%s", out)
	} else if !strings.Contains(out, "live Sprite holds") {
		t.Errorf("no holds warning:\n%s", out)
	}
	t.Setenv("STUB_EXEC", `{"tasks":[]}`)
	t.Setenv("STUB_MACHINES", `[{"id":"m1","state":"started"}]`)
	if out, code := runFly(t, "stop.sh"); code != 0 {
		t.Fatalf("idle stop refused:\n%s", out)
	}
}

// Destroy refuses without a TTY (positive path is owner-only).
func TestFlyDestroyRefusesHeadless(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	if out, code := runFly(t, "destroy.sh"); code == 0 {
		t.Fatalf("headless destroy accepted:\n%s", out)
	} else if !strings.Contains(out, "no TTY") {
		t.Errorf("no TTY warning:\n%s", out)
	}
}

const stubDbctl = `#!/usr/bin/env bash
echo "$STUB_PROBE"
exit ${STUB_PROBE_EXIT:-0}
`

func writeDbctlStub(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dbctl")
	if err := os.WriteFile(p, []byte(stubDbctl), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func bindEnv(t *testing.T) (flybin, argvLog, secretIn string) {
	t.Helper()
	flybin, _ = writeStub(t)
	flyEnv(t, flybin)
	dir := t.TempDir()
	argvLog = filepath.Join(dir, "argv.log")
	secretIn = filepath.Join(dir, "secrets-in.txt")
	t.Setenv("STUB_ARGV_LOG", argvLog)
	t.Setenv("STUB_SECRET_STDIN", secretIn)
	t.Setenv("STUB_ORGS", `{"personal":"Redacted Name"}`)
	t.Setenv("FLY_BIND_DBCTL", writeDbctlStub(t))
	t.Setenv("STUB_PROBE", "host=test-branch.neon.tech pg=18 tables=0 list=")
	lineageEnv(t, defaultLineage())
	return flybin, argvLog, secretIn
}

// lineageFixture is one stub-Neon world: projects/endpoints/
// per-branch objects + the attestation answer.
type lineageFixture struct {
	projects  string
	endpoints string
	branches  string
	attest    string
}

// defaultLineage is the happy path: host test-branch.neon.tech
// -> ep-test-1 (read_write) -> br-test-1 -> br-root-1 (root).
func defaultLineage() lineageFixture {
	return lineageFixture{
		projects:  `{"projects":[{"id":"proj-test-1"}]}`,
		endpoints: `{"endpoints":[{"id":"ep-test-1","host":"test-branch.neon.tech","branch_id":"br-test-1","type":"read_write","project_id":"proj-test-1"}]}`,
		branches: `{"br-test-1":{"id":"br-test-1","name":"test-branch","parent_id":"br-root-1","created_at":"2026-12-10T00:00:00Z"},` +
			`"br-root-1":{"id":"br-root-1","name":"synthetic-root","created_at":"2026-12-01T00:00:00Z"}}`,
		attest: "br-root-1",
	}
}

func lineageEnv(t *testing.T, fx lineageFixture) {
	t.Helper()
	t.Setenv("NEONBIN", writeNeonStub(t))
	t.Setenv("STUB_NEON_PROJECTS", fx.projects)
	t.Setenv("STUB_NEON_ENDPOINTS", fx.endpoints)
	t.Setenv("STUB_NEON_BRANCHES", fx.branches)
	t.Setenv("FLY_LINEAGE_ATTEST", fx.attest)
}

// DSN validation matrix: every refusal + the upgrade rule.
func TestFlyBindDSNMatrix(t *testing.T) {
	for _, tc := range []struct {
		name string
		dsn  string
		ok   bool
	}{
		{"valid", "postgres://testuser@test-branch.neon.tech/db?sslmode=verify-full", true},
		{"upgrade-absent", "postgres://testuser@test-branch.neon.tech/db", true},
		{"upgrade-require", "postgres://testuser@test-branch.neon.tech/db?sslmode=require", true},
		{"upgrade-disable", "postgres://testuser@test-branch.neon.tech/db?sslmode=disable", true},
		{"nonpostgres", "mysql://testuser@h/db", false},
		{"pooler", "postgres://testuser@test-pooler.neon.tech/db?sslmode=verify-full", false},
		{"nonneon", "postgres://testuser@db.example.com/db?sslmode=verify-full", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bindEnv(t)
			t.Setenv("FLY_BIND_DSN", tc.dsn)
			out, code := runFly(t, "owner-bind.sh")
			if tc.ok && code != 0 {
				t.Fatalf("valid DSN refused:\n%s", out)
			}
			if !tc.ok && code == 0 {
				t.Fatalf("bad DSN accepted: %s", tc.dsn)
			}
		})
	}
}

// Upgrade paths provably land verify-full in the imported
// secret (absent, require, and disable all normalize up;
// the live probe fails closed if verification cannot
// establish — covered by the unreachable case).
func TestFlyBindUpgradesTLS(t *testing.T) {
	for _, dsn := range []string{
		"postgres://testuser@test-branch.neon.tech/db",
		"postgres://testuser@test-branch.neon.tech/db?sslmode=require",
		"postgres://testuser@test-branch.neon.tech/db?sslmode=disable",
	} {
		_, _, secretIn := bindEnv(t)
		t.Setenv("FLY_BIND_DSN", dsn)
		if out, code := runFly(t, "owner-bind.sh"); code != 0 {
			t.Fatalf("bind failed for %s:\n%s", dsn, out)
		}
		raw, err := os.ReadFile(secretIn)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "sslmode=verify-full") {
			t.Fatalf("imported DSN lacks verify-full for %s: %q", dsn, raw)
		}
		if strings.Contains(string(raw), "sslmode=require") || strings.Contains(string(raw), "sslmode=disable") {
			t.Fatalf("weak mode survives for %s: %q", dsn, raw)
		}
	}
}

// Secrets travel via stdin import (never argv); staging is 0600;
// the bound marker carries digests, never values.
func TestFlyBindSecretsHygiene(t *testing.T) {
	_, argvLog, secretIn := bindEnv(t)
	t.Setenv("FLY_BIND_DSN", "postgres://testuser@test-branch.neon.tech/db?sslmode=verify-full")
	if out, code := runFly(t, "owner-bind.sh"); code != 0 {
		t.Fatalf("bind failed:\n%s", out)
	}
	// argv must name no secret values (import path only).
	argv, _ := os.ReadFile(argvLog)
	for _, shape := range []string{"DISTANCE_DATABASE_URL=", "DISTANCE_AGENT_BOOTSTRAP=", "DISTANCE_UI_SERVICE_TOKEN=", "DISTANCE_UI_SESSION_SECRET=", "DISTANCE_SPRITE_WAKE_TOKEN=", "postgres://"} {
		if strings.Contains(string(argv), shape) {
			t.Fatalf("argv leaks %q", shape)
		}
	}
	// stdin import carries exactly the 5 secrets.
	raw, err := os.ReadFile(secretIn)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 5 {
		t.Fatalf("import lines: %d (want 5)", len(lines))
	}
	// Staging is 0600 with 4 tokens; marker has digests only.
	dir := os.Getenv("FLY_DIR_OVERRIDE")
	st, err := os.Stat(filepath.Join(dir, "tokens.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("staging perms: %v", st)
	}
	bound, err := os.ReadFile(filepath.Join(dir, "bound"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"app=distance-ref-live", "host=test-branch.neon.tech", "pg=18", "digest_boot=", "digest_dsn="} {
		if !strings.Contains(string(bound), want) {
			t.Errorf("marker misses %s:\n%s", want, bound)
		}
	}
	for _, no := range []string{"postgres://", "BOOT", "WAKE"} {
		if strings.Contains(string(bound), no) {
			t.Errorf("marker leaks %q", no)
		}
	}
}

// Retry reuses staged tokens (never regenerates); a populated
// branch proceeds only when recorded as ours.
func TestFlyBindRetryAndLineage(t *testing.T) {
	bindEnv(t)
	t.Setenv("FLY_BIND_DSN", "postgres://testuser@test-branch.neon.tech/db?sslmode=verify-full")
	if _, code := runFly(t, "owner-bind.sh"); code != 0 {
		t.Fatal("first bind failed")
	}
	dir := os.Getenv("FLY_DIR_OVERRIDE")
	first, _ := os.ReadFile(filepath.Join(dir, "bound"))
	// Retry: same digests (tokens stable).
	if _, code := runFly(t, "owner-bind.sh"); code != 0 {
		t.Fatal("retry bind failed")
	}
	second, _ := os.ReadFile(filepath.Join(dir, "bound"))
	dig := func(b []byte) string {
		var out []string
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "digest_") {
				out = append(out, l)
			}
		}
		return strings.Join(out, "\n")
	}
	if dig(first) != dig(second) {
		t.Fatal("retry regenerated tokens")
	}
	// Populated tables + proven lineage: PROCEEDS (contents
	// don't gate; lineage does — the prompt9 distinction).
	t.Setenv("STUB_PROBE", "host=test-branch.neon.tech pg=18 tables=42 list=tenants,users")
	if _, code := runFly(t, "owner-bind.sh"); code != 0 {
		t.Error("proven lineage with tables refused")
	}
	// Foreign host (no endpoint match): refuses via lineage,
	// before any secret is imported.
	t.Setenv("FLY_DIR_OVERRIDE", t.TempDir()) // fresh state, no marker
	t.Setenv("STUB_PROBE", "host=other.neon.tech pg=18 tables=0 list=")
	t.Setenv("FLY_BIND_DSN", "postgres://testuser@other.neon.tech/db?sslmode=verify-full")
	if out, code := runFly(t, "owner-bind.sh"); code == 0 {
		t.Error("unmapped endpoint accepted")
	} else if !strings.Contains(out, "lineage") && !strings.Contains(out, "maps to 0 endpoints") {
		t.Errorf("no mapping/lineage warning:\n%s", out)
	}
}

// PG16 refuses; unreachable refuses; app-adopt refuses.
func TestFlyBindRefusals(t *testing.T) {
	bindEnv(t)
	t.Setenv("FLY_BIND_DSN", "postgres://testuser@test-branch.neon.tech/db?sslmode=verify-full")
	t.Setenv("STUB_PROBE", "host=test-branch.neon.tech pg=16 tables=0 list=")
	if _, code := runFly(t, "owner-bind.sh"); code == 0 {
		t.Error("PG16 accepted")
	}
	t.Setenv("STUB_PROBE", "")
	t.Setenv("STUB_PROBE_EXIT", "1")
	if _, code := runFly(t, "owner-bind.sh"); code == 0 {
		t.Error("unreachable branch accepted")
	}
	t.Setenv("STUB_PROBE", "host=test-branch.neon.tech pg=18 tables=0 list=")
	t.Setenv("STUB_PROBE_EXIT", "0")
	// Taken + live state: hard refuse (never adopt).
	t.Setenv("STUB_APPS", `[{"Name":"distance-ref-live"}]`)
	t.Setenv("STUB_SECRETS", `[{"name":"OTHER"}]`)
	if out, code := runFly(t, "owner-bind.sh"); code == 0 {
		t.Error("adopted app with live state")
	} else if !strings.Contains(out, "live state") {
		t.Errorf("no live-state warning:\n%s", out)
	}
	t.Setenv("STUB_SECRETS", `[]`)
	// Taken + empty + no TTY: refuses (choice needs interaction).
	if out, code := runFly(t, "owner-bind.sh"); code == 0 {
		t.Error("adopted without a choice")
	} else if !strings.Contains(out, "no TTY") {
		t.Errorf("no TTY warning:\n%s", out)
	}
	// Taken + empty + adopt choice: converges.
	t.Setenv("FLY_BIND_CHOICE", "adopt")
	if out, code := runFly(t, "owner-bind.sh"); code != 0 {
		t.Fatalf("adopt-choice bind failed:\n%s", out)
	}
}

// Headless bind without the harness env refuses (TTY rule).
func TestFlyBindRefusesHeadless(t *testing.T) {
	flybin, _ := writeStub(t)
	flyEnv(t, flybin)
	t.Setenv("STUB_ORGS", `{"personal":"Redacted Name"}`)
	if out, code := runFly(t, "owner-bind.sh"); code == 0 {
		t.Fatalf("headless bind accepted:\n%s", out)
	} else if !strings.Contains(out, "no TTY") {
		t.Errorf("no TTY warning:\n%s", out)
	}
}

// sprite_resolve matrix: free creates, recorded converges,
// foreign refuses hard, ours prompts (adopt/rename/abort).
func TestFlySpriteResolve(t *testing.T) {
	resolve := func(t *testing.T) (string, int) {
		t.Helper()
		cmd := exec.Command("bash", "-c", `. fly/lib.sh; sprite_resolve "$FLYBIN" && echo "ACTION=$SPRITE_ACTION NAME=$FLY_SPRITE"`)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		return string(out), code
	}
	newEnv := func(t *testing.T) {
		t.Helper()
		flybin, _ := writeStub(t)
		flyEnv(t, flybin)
	}
	// Free name creates.
	newEnv(t)
	if out, code := resolve(t); code != 0 || !strings.Contains(out, "ACTION=create") {
		t.Errorf("free: code=%d out=%q", code, out)
	}
	// Recorded-ours converges.
	dir := os.Getenv("FLY_DIR_OVERRIDE")
	rec := "ts=1\napp=distance-ref-live\nsprite=distance-ref-agent\nsprite_url=https://s.invalid\nui=https://u.invalid\nregion=iad\ngoarch=amd64\n"
	if err := os.WriteFile(filepath.Join(dir, "deployed"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	newEnv(t)
	t.Setenv("STUB_SPRITES", "distance-ref-agent")
	dir2 := os.Getenv("FLY_DIR_OVERRIDE")
	if err := os.WriteFile(filepath.Join(dir2, "deployed"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := resolve(t); code != 0 || !strings.Contains(out, "ACTION=converge") {
		t.Errorf("recorded: code=%d out=%q", code, out)
	}
	// Taken + foreign service refuses hard.
	newEnv(t)
	t.Setenv("STUB_SPRITES", "distance-ref-agent")
	t.Setenv("STUB_SERVICE", "cmd: /other/bin")
	if out, code := resolve(t); code == 0 {
		t.Errorf("foreign adopted: %q", out)
	} else if !strings.Contains(out, "foreign") {
		t.Errorf("no foreign warning: %q", out)
	}
	// Taken + ours + no TTY refuses (choice needs interaction).
	newEnv(t)
	t.Setenv("STUB_SPRITES", "distance-ref-agent")
	digest := modelDigest(t)
	t.Setenv("STUB_SERVICE", "cmd: /home/sprite/ref/agent/sprite-wake")
	t.Setenv("STUB_SHA", digest+"  /home/sprite/ref/agent/model.json")
	if out, code := resolve(t); code == 0 {
		t.Errorf("adopted without a choice: %q", out)
	} else if !strings.Contains(out, "no TTY") {
		t.Errorf("no TTY warning: %q", out)
	}
	// Taken + ours + adopt converges.
	t.Setenv("FLY_DEPLOY_CHOICE", "adopt")
	if out, code := resolve(t); code != 0 || !strings.Contains(out, "ACTION=converge") {
		t.Errorf("adopt failed: code=%d out=%q", code, out)
	}
	// Taken + ours + rename creates under the new name.
	t.Setenv("FLY_DEPLOY_CHOICE", "new")
	t.Setenv("FLY_SPRITE_OVERRIDE", "distance-ref-agent2")
	if out, code := resolve(t); code != 0 || !strings.Contains(out, "ACTION=create NAME=distance-ref-agent2") {
		t.Errorf("rename failed: code=%d out=%q", code, out)
	}
}

func modelDigest(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "scripts", "demo", "model.json"))
	if err != nil {
		// cwd is scripts/ in this package.
		raw, err = os.ReadFile(filepath.Join("demo", "model.json"))
		if err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// branchMap builds a STUB_NEON_BRANCHES fixture from id -> parent pairs
// (empty parent = root). Names are labels only; verdicts never
// depend on them.
func branchMap(t *testing.T, pairs ...string) string {
	t.Helper()
	if len(pairs)%2 != 0 {
		t.Fatal("branchMap needs id/parent pairs")
	}
	m := map[string]map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		id, parent := pairs[i], pairs[i+1]
		b := map[string]string{"id": id, "name": id, "created_at": "2026-01-01T00:00:00Z"}
		if parent != "" {
			b["parent_id"] = parent
		}
		m[id] = b
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func seedPolicy(t *testing.T, dir, project, endpoint, host, branch, root string, chainIDs ...string) {
	t.Helper()
	chain := []map[string]string{}
	for _, id := range chainIDs {
		chain = append(chain, map[string]string{"id": id, "name": id})
	}
	pol := map[string]any{
		"project_id": project, "endpoint_id": endpoint, "host": host,
		"branch_id": branch, "chain": chain, "approved_root": root,
		"attested_at": "2026-01-02T00:00:00Z", "last_verified_at": "2026-01-02T00:00:00Z",
		"verifier": "neon-lineage.sh v1",
	}
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lineage.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runLineage(t *testing.T, host string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join("fly", "neon-lineage.sh"), host)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return string(out), code
}

func neonEnv(t *testing.T) {
	t.Helper()
	flyEnv(t, "true")
	t.Setenv("FLY_DIR_OVERRIDE", t.TempDir())
	t.Setenv("NEONBIN", writeNeonStub(t))
	t.Setenv("STUB_NEON_PROJECTS", `{"projects":[{"id":"proj-test-1"}]}`)
}

// TestFlyLineageMatrix covers the prompt9 §11 decision table.
// Machine verdicts come from exact chain/policy comparison —
// never from branch names, table counts, or hostname markers.
func TestFlyLineageMatrix(t *testing.T) {
	host := "test-branch.neon.tech"
	ep := func(branch, typ string) string {
		return `{"endpoints":[{"id":"ep-test-1","host":"test-branch.neon.tech","branch_id":"` + branch + `","type":"` + typ + `","project_id":"proj-test-1"}]}`
	}

	// Approved source, first bind: attested root matches walked root.
	t.Run("approved-source", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-root-1", "br-root-1", ""))
		t.Setenv("FLY_LINEAGE_ATTEST", "br-root-1")
		out, code := runLineage(t, host)
		if code != 0 {
			t.Fatalf("approved source refused:\n%s", out)
		}
		if _, err := os.Stat(filepath.Join(os.Getenv("FLY_DIR_OVERRIDE"), "lineage.json")); err != nil {
			t.Fatal("policy not recorded")
		}
	})

	// Wrong attestation: must name the EXACT walked root.
	t.Run("attestation-mismatch", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-root-1", "br-root-1", ""))
		t.Setenv("FLY_LINEAGE_ATTEST", "br-something-else")
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("wrong attestation accepted:\n%s", out)
		}
	})

	// Production ancestor: live root differs from attested root.
	t.Run("production-ancestor", func(t *testing.T) {
		neonEnv(t)
		seedPolicy(t, os.Getenv("FLY_DIR_OVERRIDE"), "proj-test-1", "ep-test-1", host, "br-test-1", "br-synth-root", "br-test-1", "br-synth-root")
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-prod-9", "br-prod-9", ""))
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("production root accepted:\n%s", out)
		} else if !strings.Contains(out, "root drift") {
			t.Errorf("no root-drift reason:\n%s", out)
		}
	})

	// Production-derived intermediate: chain shape differs.
	t.Run("intermediate-drift", func(t *testing.T) {
		neonEnv(t)
		seedPolicy(t, os.Getenv("FLY_DIR_OVERRIDE"), "proj-test-1", "ep-test-1", host, "br-test-1", "br-synth-root", "br-test-1", "br-synth-root")
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-mid-7", "br-mid-7", "br-synth-root", "br-synth-root", ""))
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("drifted chain accepted:\n%s", out)
		} else if !strings.Contains(out, "ancestry drift") {
			t.Errorf("no drift reason:\n%s", out)
		}
	})

	// Unknown parent: referenced branch has no metadata.
	t.Run("missing-parent", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-ghost-0"))
		t.Setenv("FLY_LINEAGE_ATTEST", "br-ghost-0")
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("unresolvable parent accepted:\n%s", out)
		}
	})

	// Endpoint serves a different branch than recorded.
	t.Run("endpoint-branch-drift", func(t *testing.T) {
		neonEnv(t)
		seedPolicy(t, os.Getenv("FLY_DIR_OVERRIDE"), "proj-test-1", "ep-test-1", host, "br-test-1", "br-synth-root", "br-test-1", "br-synth-root")
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-other-2", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-other-2", "br-synth-root", "br-synth-root", ""))
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("repointed endpoint accepted:\n%s", out)
		} else if !strings.Contains(out, "branch drift") {
			t.Errorf("no drift reason:\n%s", out)
		}
	})

	// Project mismatch.
	t.Run("project-mismatch", func(t *testing.T) {
		neonEnv(t)
		seedPolicy(t, os.Getenv("FLY_DIR_OVERRIDE"), "proj-test-1", "ep-test-1", host, "br-test-1", "br-synth-root", "br-test-1", "br-synth-root")
		t.Setenv("STUB_NEON_PROJECTS", `{"projects":[{"id":"proj-test-1"},{"id":"proj-test-2"}]}`)
		t.Setenv("STUB_NEON_ENDPOINTS", `{"endpoints":[]}`)
		if _, code := runLineage(t, host); code == 0 {
			t.Error("endpoint resolved outside recorded project")
		}
	})

	// Endpoint must be read_write direct (pooler-shaped refused).
	t.Run("read-only-refused", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_only"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-root-1", "br-root-1", ""))
		t.Setenv("FLY_LINEAGE_ATTEST", "br-root-1")
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("read_only endpoint accepted:\n%s", out)
		}
	})

	// API outage fails closed.
	t.Run("api-down", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_DEAD", "1")
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("API outage accepted:\n%s", out)
		}
	})

	// Missing management auth fails closed with the prerequisite.
	t.Run("no-auth", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_AUTH_EXIT", "1")
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("missing auth accepted:\n%s", out)
		} else if !strings.Contains(out, "neon login") {
			t.Errorf("no prerequisite named:\n%s", out)
		}
	})

	// Cycle in parent graph fails closed (bounded walk).
	t.Run("cycle", func(t *testing.T) {
		neonEnv(t)
		t.Setenv("STUB_NEON_ENDPOINTS", ep("br-test-1", "read_write"))
		t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-test-2", "br-test-2", "br-test-1"))
		t.Setenv("FLY_LINEAGE_ATTEST", "br-test-1")
		if out, code := runLineage(t, host); code == 0 {
			t.Errorf("cyclic lineage accepted:\n%s", out)
		}
	})
}

// Lineage output carries IDs and verdicts only — never DSN
// passwords, management keys, or bootstrap material.
func TestFlyLineageHygiene(t *testing.T) {
	neonEnv(t)
	t.Setenv("STUB_NEON_ENDPOINTS", `{"endpoints":[{"id":"ep-test-1","host":"test-branch.neon.tech","branch_id":"br-test-1","type":"read_write","project_id":"proj-test-1"}]}`)
	t.Setenv("STUB_NEON_BRANCHES", branchMap(t, "br-test-1", "br-root-1", "br-root-1", ""))
	t.Setenv("FLY_LINEAGE_ATTEST", "br-root-1")
	out, code := runLineage(t, "test-branch.neon.tech")
	if code != 0 {
		t.Fatalf("valid lineage refused:\n%s", out)
	}
	for _, bad := range []string{"NEON_API_KEY", "BEGIN", "xox", "passwd", "://", "@"} {
		if strings.Contains(out, bad) {
			t.Fatalf("output contains %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "PROVEN") {
		t.Fatalf("no verdict:\n%s", out)
	}
}
