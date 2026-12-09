package fakes

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoNetImports enforces the fake contract at the source level: no
// file under distance/fakes (except this test's own package helpers)
// may import net/* or dial-capable transports. Fakes are in-process
// doubles; any network capability is a defect, not a feature.
func TestNoNetImports(t *testing.T) {
	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	// Walk from the fakes root regardless of which package runs us.
	fakes := root
	for filepath.Base(fakes) != "fakes" {
		parent := filepath.Dir(fakes)
		if parent == fakes {
			t.Fatal("fakes root not found")
		}
		fakes = parent
	}
	fset := token.NewFileSet()
	var files int
	err = filepath.WalkDir(fakes, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		if strings.HasSuffix(path, "_test.go") {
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
			if p == "net" || strings.HasPrefix(p, "net/") ||
				p == "net/http/httptest" || p == "crypto/tls" {
				t.Errorf("%s imports network package %s", path, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("no fake files scanned")
	}
	t.Logf("scanned %d files", files)
}
