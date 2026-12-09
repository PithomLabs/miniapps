package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// allowlistRoots reads the role-guard root allowlist (skips blanks +
// comments). Tests run with cwd = scripts/, so ci/ is local.
func allowlistRoots(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("ci", "role-roots-allowlist.txt"))
	if err != nil {
		t.Fatal(err)
	}
	roots := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		roots[line] = true
	}
	if len(roots) == 0 {
		t.Fatal("allowlist empty")
	}
	return roots
}

// TestRoleGuardAllowlistCoversTree: every .go file in the worktree
// (minus .git and third_party mirrors, like the guard itself) lives
// under an allowlisted root. Adding Go code in a new top directory
// fails here until the allowlist deliberately admits it.
func TestRoleGuardAllowlistCoversTree(t *testing.T) {
	roots := allowlistRoots(t)
	var bad []string
	err := filepath.Walk("..", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		name := info.Name()
		if info.IsDir() {
			if name == ".git" || name == "third_party" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		rel, err := filepath.Rel("..", path)
		if err != nil {
			t.Fatal(err)
		}
		top := rel
		if i := strings.Index(rel, string(os.PathSeparator)); i >= 0 {
			top = rel[:i]
		} else {
			top = "."
		}
		if !roots[top] {
			bad = append(bad, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("go files outside allowlisted roots: %v", bad)
	}
}

// TestRoleGuardForbidsPlanningRoots pins the prohibition positively:
// role-definition, contract-doctrine, and planning homes must never
// appear in the implementation allowlist.
func TestRoleGuardForbidsPlanningRoots(t *testing.T) {
	roots := allowlistRoots(t)
	for _, banned := range []string{"distance-agent-2a", "distance-agent-2b-ui", "contracts", "plans", "."} {
		if roots[banned] {
			t.Fatalf("allowlist admits %q (must stay implementation-free)", banned)
		}
	}
}

// TestRoleGuardScriptPasses runs the actual guard end to end.
func TestRoleGuardScriptPasses(t *testing.T) {
	cmd := exec.Command("./ci/role-guard.sh")
	cmd.Dir = "."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("role-guard.sh: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "role-guard: PASS") {
		t.Fatalf("guard output: %s", out)
	}
}

// agentImportAllowed mirrors role-guard.sh check 5 for the live tree:
// stdlib + v1 contract + agent-local code only. The script remains
// authoritative (tested end to end below); this walk fails fast with
// file-level detail.
func agentImportAllowed(imp string) bool {
	if strings.Contains(imp, "distance/core/runtime/v1") {
		return true
	}
	for _, banned := range []string{"jackc/pgx", "database/sql", "miniapp-studio",
		"distance/db", "distance/core/", "distance/local"} {
		if strings.Contains(imp, banned) {
			return false
		}
	}
	return true
}

// TestAgentImportDirectionCleanTree: every production .go file under
// distance/agent/ (when the tree exists) imports only allowed
// packages. Absent tree passes (nothing to violate yet); presence is
// proven by the agent suites themselves from D-P5-03 on.
func TestAgentImportDirectionCleanTree(t *testing.T) {
	root := filepath.Join("..", "distance", "agent")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Log("distance/agent/ absent: nothing to check yet")
		return
	}
	var bad []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(info.Name(), ".go") ||
			strings.HasSuffix(info.Name(), "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "\"") && !strings.Contains(line, "\"") {
				continue
			}
			start := strings.Index(line, "\"")
			end := strings.LastIndex(line, "\"")
			if start < 0 || end <= start {
				continue
			}
			imp := line[start+1 : end]
			if strings.Contains(imp, ".") && !agentImportAllowed(imp) {
				bad = append(bad, path+": "+imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("forbidden agent imports: %v", bad)
	}
}

// fakeGuardRoot builds a hermetic fixture tree running the REAL guard
// script (copied, so ROOT resolves inside the fixture): no repo
// pollution, no shared-state flakes.
func fakeGuardRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	script, err := os.ReadFile(filepath.Join("ci", "role-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	allow, err := os.ReadFile(filepath.Join("ci", "role-roots-allowlist.txt"))
	if err != nil {
		t.Fatal(err)
	}
	mustWrite := func(rel, content string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("scripts/ci/role-guard.sh", string(script), 0o755)
	mustWrite("scripts/ci/role-roots-allowlist.txt", string(allow), 0o644)
	for rel, content := range files {
		mustWrite(rel, content, 0o644)
	}
	return root
}

func runGuard(t *testing.T, root string) (string, error) {
	t.Helper()
	cmd := exec.Command("./scripts/ci/role-guard.sh")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestRoleGuardRejectsAgentViolations proves both P5 rules against the
// real script: a database import in agent production code fails, and
// an agent-runtime symbol outside distance/agent/ fails.
func TestRoleGuardRejectsAgentViolations(t *testing.T) {
	root := fakeGuardRoot(t, map[string]string{
		"distance/agent/bad.go": "package agent\n\nimport _ \"github.com/jackc/pgx/v5\"\n\nvar X = 1\n",
		"distance/core/evil.go": "package core\n\n// llm helper\nvar Y = 1\n",
	})
	out, err := runGuard(t, root)
	if err == nil {
		t.Fatalf("guard passed a violating tree:\n%s", out)
	}
	if !strings.Contains(out, "forbidden agent import") {
		t.Fatalf("missing pgx verdict:\n%s", out)
	}
	if !strings.Contains(out, "agent-runtime symbol outside distance/agent/") {
		t.Fatalf("missing symbol verdict:\n%s", out)
	}
}

// TestRoleGuardAcceptsCleanAgent proves the allowlist direction: v1 +
// stdlib imports inside distance/agent/ pass.
func TestRoleGuardAcceptsCleanAgent(t *testing.T) {
	root := fakeGuardRoot(t, map[string]string{
		"distance/agent/ok.go": "package agent\n\nimport (\n\t\"context\"\n\tv1 \"github.com/PithomLabs/miniapps/distance/core/runtime/v1\"\n)\n\nvar _ = context.Background\nvar _ = v1.Tool(\"\")\n",
	})
	out, err := runGuard(t, root)
	if err != nil {
		t.Fatalf("guard rejected a clean agent tree:\n%s", out)
	}
}
