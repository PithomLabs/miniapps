package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// TestCorpusV1 runs the full pinned corpus (the agent:eval gate):
// every scenario must pass hermetically. The report (digest +
// per-category scores) prints for the evidence record. Scores
// complement the deterministic batteries; they never substitute
// for them.
func TestCorpusV1(t *testing.T) {
	corpus, err := Load(filepath.Join("testdata", "corpus", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var verdicts []Verdict
	for _, sc := range corpus.Scenarios {
		v := Run(ctx, sc)
		verdicts = append(verdicts, v)
		status := "PASS"
		if !v.Pass {
			status = "FAIL"
		}
		t.Logf("[%s] %s %s: %s", status, v.ID, v.Category, v.Detail)
	}
	rep := Summarize(corpus.Digest, verdicts)
	t.Logf("corpus=%s total=%d passed=%d failed=%d", rep.CorpusDigest, rep.Total, rep.Passed, rep.Failed)
	var cats []string
	for c := range rep.ByCategory {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		s := rep.ByCategory[c]
		t.Logf("  %s: %d/%d", c, s[0], s[1])
	}
	if rep.Failed != 0 {
		t.Fatalf("%d/%d scenarios failed", rep.Failed, rep.Total)
	}
	if rep.Total != 26 {
		t.Fatalf("corpus has %d scenarios (want 26; add/remove deliberately + re-pin)", rep.Total)
	}
}

// TestCorpusLoadRefusals pins fail-closed loading: tampered files,
// unpinned extras, unknown keys, dup IDs, bad categories, missing
// expectations, bad versions, and empty scripts all refuse.
func TestCorpusLoadRefusals(t *testing.T) {
	good, err := os.ReadFile(filepath.Join("testdata", "corpus", "v1", "01-book-happy.json"))
	if err != nil {
		t.Fatal(err)
	}
	mkCorpus := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		var manifest []byte
		for name, content := range files {
			if name == "manifest.json" {
				manifest = []byte(content)
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if manifest == nil {
			t.Fatal("test bug: no manifest")
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	manifestFor := func(entries ...[2]string) string {
		files := ""
		for i, e := range entries {
			if i > 0 {
				files += ","
			}
			files += `{"name":` + quote(e[0]) + `,"sha256":` + quote(e[1]) + `}`
		}
		return `{"version":"v1","files":[` + files + `]}`
	}
	scenario := func(id, extra string) string {
		return `{"id":` + quote(id) + `,"title":"t","category":"proposal","model":[{"text":"x","stop":"complete"}],
			"expect":{"outcome":"done","finished":true}` + extra + `}`
	}
	goodDigest := digestOf(string(good))
	cases := map[string]map[string]string{
		"tampered file": {
			"a.json":        string(good) + " ",
			"manifest.json": manifestFor([2]string{"a.json", goodDigest}),
		},
		"unpinned extra": {
			"a.json":        string(good),
			"b.json":        string(good),
			"manifest.json": manifestFor([2]string{"a.json", goodDigest}),
		},
		"missing pinned": {
			"manifest.json": manifestFor([2]string{"ghost.json", goodDigest}),
		},
		"unknown key": {
			"a.json":        `{"id":"x","title":"t","category":"proposal","bogus":1,"model":[],"expect":{"outcome":"done","finished":true}}`,
			"manifest.json": manifestFor([2]string{"a.json", digestOf(`{"id":"x","title":"t","category":"proposal","bogus":1,"model":[],"expect":{"outcome":"done","finished":true}}`)}),
		},
		"dup id": {
			"a.json":        scenario("dup", ""),
			"b.json":        scenario("dup", ""),
			"manifest.json": manifestFor([2]string{"a.json", digestOf(scenario("dup", ""))}, [2]string{"b.json", digestOf(scenario("dup", ""))}),
		},
		"bad category": {
			"a.json":        `{"id":"x","title":"t","category":"vibes","model":[],"expect":{"outcome":"done","finished":true}}`,
			"manifest.json": manifestFor([2]string{"a.json", digestOf(`{"id":"x","title":"t","category":"vibes","model":[],"expect":{"outcome":"done","finished":true}}`)}),
		},
		"missing outcome": {
			"a.json":        `{"id":"x","title":"t","category":"proposal","model":[],"expect":{"finished":true}}`,
			"manifest.json": manifestFor([2]string{"a.json", digestOf(`{"id":"x","title":"t","category":"proposal","model":[],"expect":{"finished":true}}`)}),
		},
		"bad version": {
			"a.json":        string(good),
			"manifest.json": `{"version":"v9","files":[{"name":"a.json","sha256":` + quote(goodDigest) + `}]}`,
		},
		"empty manifest": {
			"manifest.json": `{"version":"v1","files":[]}`,
		},
	}
	for name, files := range cases {
		if _, err := Load(mkCorpus(t, files)); err == nil {
			t.Fatalf("%s: accepted (want refusal)", name)
		}
	}
	// Control: the one good file loads.
	if _, err := Load(mkCorpus(t, map[string]string{
		"a.json":        string(good),
		"manifest.json": manifestFor([2]string{"a.json", goodDigest}),
	})); err != nil {
		t.Fatalf("control: %v", err)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}
