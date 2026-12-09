package momnpop

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoStudioImports enforces the handoff boundary at the source
// level: no file in this module (any package, including tests) may
// import Studio-root packages. The pinned leaf dependencies (the
// kernel and t1 subtrees, required + replaced in go.mod) are
// explicitly carved out — they are pre-existing leaf requires,
// not Studio-proper imports. Recursive: a root-only scan would
// miss subpackage violations.
func TestNoStudioImports(t *testing.T) {
	fset := token.NewFileSet()
	var files int
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		files++
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			return nil
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if isPinnedLeafDep(p) {
				continue
			}
			if strings.HasPrefix(p, "github.com/PithomLabs/miniapp-studio") {
				t.Errorf("%s imports Studio package %s", path, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("no Go files scanned")
	}
	t.Logf("scanned %d files", files)
}

// isPinnedLeafDep reports whether an import path is one of the two
// pinned leaf dependencies (segment-exact: lookalikes such as
// miniapp-studio/kernel-evil do not match).
func isPinnedLeafDep(p string) bool {
	const (
		kernel = "github.com/PithomLabs/miniapp-studio/kernel"
		t1     = "github.com/PithomLabs/miniapp-studio/t1"
	)
	return p == kernel || strings.HasPrefix(p, kernel+"/") ||
		p == t1 || strings.HasPrefix(p, t1+"/")
}
