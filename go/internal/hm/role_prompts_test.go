package hm

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// pythonProofExample matches a Python proof or test command shown as an example:
// the factory runs Go, so prompts teach the native cmd: form instead.
var pythonProofExample = regexp.MustCompile(`python3? -m (unittest|pytest)|python3? tests/|\bpytest\b|test:tests[./]|test:\S+\.py\b|"command":\s*"python`)

// No role, planner, boss or skill prompt shows a python3 proof or command example.
func TestRolePromptsNoPython3ProofExample(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	scanned := map[string]int{}
	for _, dir := range []string{"roles", filepath.Join("go", "internal", "hm", "assets")} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if ext := filepath.Ext(path); ext != ".md" && ext != ".in" && ext != ".json" && ext != ".js" {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned[dir]++
			for i, line := range strings.Split(string(b), "\n") {
				if m := pythonProofExample.FindString(line); m != "" {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s:%d shows a Python proof example (%q); use the native cmd: form", rel, i+1, m)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"task.md", "planner.md", "boss.md"} {
		b, err := Asset(name)
		if err != nil {
			t.Fatal(err)
		}
		if m := pythonProofExample.FindString(string(b)); m != "" {
			t.Errorf("embedded assets/%s shows a Python proof example (%q)", name, m)
		}
	}
	if scanned["roles"] < 50 {
		t.Fatalf("scanned only %d prompt files under roles/; the walk missed them", scanned["roles"])
	}
}
