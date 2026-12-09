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
