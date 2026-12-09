package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Local manifest shape (this package must not import the resolver:
// the edge runs digests -> knowledge, never back, not even in test).
type diskEntry struct {
	Kind   string `json:"kind"`
	File   string `json:"file"`
	Bytes  int    `json:"bytes"`
	Digest string `json:"digest"`
}

type diskManifest struct {
	Version string      `json:"version"`
	Entries []diskEntry `json:"entries"`
}

func loadDiskManifest(t *testing.T) diskManifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("v1", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m diskManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestCorpusManifestVerifiesFromDisk proves the on-disk corpus is
// self-consistent: exact pinned entry set, every file present with
// matching byte count + sha256, and no orphan files outside the
// manifest (deterministic seed: fixed bytes, fixed set).
func TestCorpusManifestVerifiesFromDisk(t *testing.T) {
	m := loadDiskManifest(t)
	if m.Version != "v1" {
		t.Fatalf("version: %q", m.Version)
	}
	want := map[string]string{"kb-v1.md": "knowledge", "policy-v1.md": "policy"}
	if len(m.Entries) != len(want) {
		t.Fatalf("entries: %+v (corpus growth must be deliberate)", m.Entries)
	}
	seen := map[string]bool{}
	for _, e := range m.Entries {
		if want[e.File] != e.Kind {
			t.Fatalf("entry: %+v (want %v)", e, want)
		}
		seen[e.File] = true
		b, err := os.ReadFile(filepath.Join("v1", e.File))
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != e.Bytes {
			t.Fatalf("%s: disk %d bytes, manifest %d", e.File, len(b), e.Bytes)
		}
		sum := sha256.Sum256(b)
		if "sha256:"+hex.EncodeToString(sum[:]) != e.Digest {
			t.Fatalf("%s: disk digest mismatch", e.File)
		}
	}
	files, err := filepath.Glob(filepath.Join("v1", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !seen[filepath.Base(f)] {
			t.Fatalf("orphan corpus file outside manifest: %s", f)
		}
	}
}

// TestEmbeddedMatchesDisk proves the embedded FS serves exactly the
// on-disk bytes (no stale or divergent embed).
func TestEmbeddedMatchesDisk(t *testing.T) {
	for _, name := range []string{"manifest.json", "kb-v1.md", "policy-v1.md"} {
		disk, err := os.ReadFile(filepath.Join("v1", name))
		if err != nil {
			t.Fatal(err)
		}
		emb, err := FS.ReadFile("v1/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if string(emb) != string(disk) {
			t.Fatalf("%s: embedded bytes differ from disk", name)
		}
	}
}

// TestCorpusSingleSourced pins the no-copies rule: the pre-D-P5-04
// embed home under core/digests must stay gone. One canonical
// content set (here), consumed via import (resolver) or disk reads
// (eval harness) — never duplicated.
func TestCorpusSingleSourced(t *testing.T) {
	// No content may remain at the pre-D-P5-04 embed home: absent
	// dir and empty dir both pass; any file fails.
	old := filepath.Join("..", "..", "..", "..", "distance", "core", "digests", "corpus")
	var files []string
	_ = filepath.Walk(old, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if len(files) != 0 {
		t.Fatalf("second corpus copy exists: %v", files)
	}
}
