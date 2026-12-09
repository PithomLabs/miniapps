package digests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/PithomLabs/miniapps/distance/db/seed/knowledge"
)

// TestManifestMatchesEmbeddedBytes pins the manifest to the corpus:
// every entry resolves to bytes whose hash and length match exactly.
// A content edit without a manifest update (or vice versa) fails here.
func TestManifestMatchesEmbeddedBytes(t *testing.T) {
	raw, err := knowledge.FS.ReadFile("v1/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "v1" || len(m.Entries) != 2 {
		t.Fatalf("manifest: %+v", m)
	}
	for _, e := range m.Entries {
		b, err := knowledge.FS.ReadFile("v1/" + e.File)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != e.Bytes {
			t.Fatalf("%s: bytes %d, manifest %d", e.File, len(b), e.Bytes)
		}
		sum := sha256.Sum256(b)
		if "sha256:"+hex.EncodeToString(sum[:]) != e.Digest {
			t.Fatalf("%s: digest drift (content or manifest changed)", e.File)
		}
	}
}

func TestDefaultsAndResolve(t *testing.T) {
	pol, kb, err := Defaults()
	if err != nil || pol == "" || kb == "" || pol == kb {
		t.Fatalf("defaults: %q %q %v", pol, kb, err)
	}
	kbBytes, err := Resolve(kb)
	if err != nil || len(kbBytes) == 0 {
		t.Fatalf("resolve kb: %v", err)
	}
	polBytes, err := Resolve(pol)
	if err != nil || len(polBytes) == 0 {
		t.Fatalf("resolve policy: %v", err)
	}
	if _, err := Resolve("sha256:0000000000000000000000000000000000000000000000000000000000000000"); !errors.Is(err, ErrUnknownDigest) {
		t.Fatalf("unknown digest: %v (want ErrUnknownDigest)", err)
	}
}

func TestBlobRefRoundTrip(t *testing.T) {
	pol, kb, err := Defaults()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{pol, kb} {
		ref, err := BlobRefFor(d)
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseBlobRef(ref)
		if err != nil || back != d {
			t.Fatalf("round trip %q: %q %v", d, back, err)
		}
	}
	for _, bad := range []string{"", "kb-v1.md", "../x", "corpus:v1:zzz",
		"corpus:v2:" + pol[len("sha256:"):], "http://x/y", "sha256:" + pol[len("sha256:"):]} {
		if _, err := ParseBlobRef(bad); !errors.Is(err, ErrBadRef) {
			t.Fatalf("ref %q: %v (want ErrBadRef)", bad, err)
		}
	}
}
