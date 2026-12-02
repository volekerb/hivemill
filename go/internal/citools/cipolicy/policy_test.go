package cipolicy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Frozen outputs of all 32 legacy fixture tests: no Python at test runtime.
func TestLegacyPolicyContracts(t *testing.T) {
	b, err := os.ReadFile("testdata/legacy.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Kind, Text string
		Want       []string
	}
	if err = json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 54 {
		t.Fatalf("fixture count %d", len(cases))
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%s-%02d", c.Kind, i), func(t *testing.T) {
			got := Workflow("w.yml", c.Text)
			if c.Kind == "dependabot" {
				got = Dependabot("w.yml", c.Text)
			}
			if !reflect.DeepEqual(got, c.Want) {
				t.Fatalf("got %q; want %q", got, c.Want)
			}
		})
	}
}
func TestRepositoryPolicy(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	hits, err := Check(root)
	if err != nil || len(hits) != 0 {
		t.Fatalf("%v: %v", err, hits)
	}
	if _, err := os.Stat(filepath.Join(root, ".github/workflows/tests.yml")); err != nil {
		t.Fatal(err)
	}
}
func TestMissingPolicyInputsFail(t *testing.T) {
	root := t.TempDir()
	if _, err := Check(root); err == nil {
		t.Fatal("missing workflows accepted")
	}
	dir := filepath.Join(root, ".github/workflows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(root); err == nil {
		t.Fatal("empty workflows accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "x.yml"), []byte("permissions: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(root); err == nil {
		t.Fatal("missing dependabot accepted")
	}
}

func TestOverlayPolicy(t *testing.T) {
	root := t.TempDir()
	put := func(path, text string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(".github/workflows/test.yml", "permissions: {}\n")
	put(".github/dependabot.yml", "updates:\n  - package-ecosystem: github-actions\n    interval: weekly\n")
	hits, err := Check(root)
	if err != nil || len(hits) != 0 {
		t.Fatalf("no overlay: %v %v", hits, err)
	}
	put("ci/public-overlay/.github/workflows/test.yaml", "permissions: {}\njobs:\n  test:\n    runs-on: self-hosted\n")
	put("ci/public-overlay/.github/dependabot.yml", "updates:\n  - package-ecosystem: pip\n")
	hits, err = Check(root)
	if err != nil || len(hits) != 2 {
		t.Fatalf("overlay: %v %v", hits, err)
	}
}
