package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func testPins(kbContent, polContent []byte) Pins {
	return Pins{
		Policy:    Pin{Ref: "corpus:v1:pol", Digest: digestOf(polContent)},
		Knowledge: Pin{Ref: "corpus:v1:kb", Digest: digestOf(kbContent)},
		Version:   "v1",
	}
}

func TestLoadHappy(t *testing.T) {
	kb := []byte("# knowledge base v1")
	pol := []byte("# policy v1")
	pins := testPins(kb, pol)
	got, err := Load(Served{Ref: "corpus:v1:kb", Digest: pins.Knowledge.Digest, Content: kb}, pins)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if string(got.Content) != string(kb) || got.Ref != "corpus:v1:kb" || got.Digest != pins.Knowledge.Digest {
		t.Fatalf("loaded: %+v", got)
	}
	p := got.Provenance
	if p.Source != "core-context" || !p.Verified || p.Ref != got.Ref || p.Digest != got.Digest {
		t.Fatalf("provenance: %+v", p)
	}
	// Policy pin loads through the same path.
	if _, err := Load(Served{Ref: "corpus:v1:pol", Digest: pins.Policy.Digest, Content: pol}, pins); err != nil {
		t.Fatalf("policy: %v", err)
	}
}

func TestLoadMissing(t *testing.T) {
	kb := []byte("kb")
	pins := testPins(kb, []byte("pol"))
	for name, s := range map[string]Served{
		"no ref":     {Digest: pins.Knowledge.Digest, Content: kb},
		"no digest":  {Ref: "corpus:v1:kb", Content: kb},
		"no content": {Ref: "corpus:v1:kb", Digest: pins.Knowledge.Digest},
		"nil body":   {Ref: "corpus:v1:kb", Digest: pins.Knowledge.Digest, Content: nil},
	} {
		if _, err := Load(s, pins); !errors.Is(err, ErrMissing) {
			t.Fatalf("%s: %v (want ErrMissing)", name, err)
		}
	}
}

func TestLoadUnapprovedRef(t *testing.T) {
	kb := []byte("kb")
	pins := testPins(kb, []byte("pol"))
	// Correct bytes + self-consistent digest, but the ref is not a
	// run pin — every shape of arbitrary reference refuses.
	evil := []byte("attacker bundle")
	for name, ref := range map[string]string{
		"unknown": "corpus:v1:evil",
		"v2":      "corpus:v2:kb",
		"path":    "../../etc/passwd",
		"url":     "https://evil.example/kb",
		"suffix":  "corpus:v1:kb-extra",
	} {
		s := Served{Ref: ref, Digest: digestOf(evil), Content: evil}
		if _, err := Load(s, pins); !errors.Is(err, ErrUnapprovedRef) {
			t.Fatalf("%s: %v (want ErrUnapprovedRef)", name, err)
		}
	}
	// Correct ref but self-consistent WRONG digest+content (valid
	// bundle for the wrong pin): pin agreement fails closed.
	if _, err := Load(Served{Ref: "corpus:v1:kb", Digest: digestOf(evil), Content: evil}, pins); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("pin drift: %v (want ErrDigestMismatch)", err)
	}
}

func TestLoadMismatch(t *testing.T) {
	kb := []byte("kb")
	pins := testPins(kb, []byte("pol"))
	// Right ref + right digest, tampered bytes.
	tampered := []byte("kb!")
	if _, err := Load(Served{Ref: "corpus:v1:kb", Digest: pins.Knowledge.Digest, Content: tampered}, pins); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("tampered: %v (want ErrDigestMismatch)", err)
	}
	// Malformed digests (served and pinned sides).
	for name, d := range map[string]string{
		"no prefix":  strings.TrimPrefix(pins.Knowledge.Digest, "sha256:"),
		"short":      "sha256:abc",
		"nonhex":     "sha256:" + strings.Repeat("zz", 32),
		"uppercase":  "sha256:" + strings.Repeat("AB", 32),
		"wrong algo": "md5:" + strings.Repeat("ab", 16),
	} {
		if _, err := Load(Served{Ref: "corpus:v1:kb", Digest: d, Content: kb}, pins); !errors.Is(err, ErrDigestMismatch) {
			t.Fatalf("%s: %v (want ErrDigestMismatch)", name, err)
		}
	}
	bad := pins
	bad.Knowledge.Digest = "sha256:short"
	if _, err := Load(Served{Ref: "corpus:v1:kb", Digest: pins.Knowledge.Digest, Content: kb}, bad); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("bad pin: %v (want ErrDigestMismatch)", err)
	}
}

// TestLoadRealCorpusBytes loads the actual v1 corpus files through
// the loader (disk reads — the same mechanism the D-P5-07 eval
// harness will use — verified against digests recomputed here, not
// trusted from any manifest).
func TestLoadRealCorpusBytes(t *testing.T) {
	kbPath := filepath.Join("..", "..", "db", "seed", "knowledge", "v1", "kb-v1.md")
	kb, err := os.ReadFile(kbPath)
	if err != nil {
		t.Skipf("corpus not laid out beside agent tree: %v", err)
	}
	pins := Pins{Knowledge: Pin{Ref: "corpus:v1:kb", Digest: digestOf(kb)}, Version: "v1"}
	got, err := Load(Served{Ref: "corpus:v1:kb", Digest: digestOf(kb), Content: kb}, pins)
	if err != nil {
		t.Fatalf("real kb: %v", err)
	}
	if !got.Provenance.Verified || len(got.Content) == 0 {
		t.Fatalf("loaded: %+v", got)
	}
}

// TestKnowledgeImportsNoNet pins the never-fetch invariant: no net
// imports anywhere in this package (content arrives only inside
// Core context responses; there is no fetch path to audit).
func TestKnowledgeImportsNoNet(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{`"net"`, `"net/http"`, `"net/url"`, "http.", "url.URL"} {
			if strings.Contains(string(raw), banned) {
				t.Fatalf("%s contains %q (loader must not fetch)", e.Name(), banned)
			}
		}
	}
}
