package hygiene

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChecks(t *testing.T) {
	root := t.TempDir()
	put := func(p, s string) {
		t.Helper()
		p = filepath.Join(root, p)
		if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(s), 0644); e != nil {
			t.Fatal(e)
		}
	}
	git := func(args ...string) {
		t.Helper()
		if b, e := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); e != nil {
			t.Fatalf("%s: %v", b, e)
		}
	}
	put(".github/workflows/test.yml", "on: pull_request\npermissions: {}\njobs:\n  a:\n    runs-on: ubuntu-latest\n")
	put(".github/dependabot.yml", "updates:\n  - package-ecosystem: github-actions\n    schedule:\n      interval: weekly\n")
	put("roles/_common.md", "common")
	put("roles/task.md", "small")
	put("docs/example.md", "Title\n=======\ntext "+strings.Repeat("<", 7)+" in prose\n")
	put("state/generated", strings.Repeat("<", 7)+" HEAD\n")
	git("init", "-q")
	git("add", "-f", ".")
	if hits, e := Check(root); e != nil || len(hits) != 0 {
		t.Fatalf("clean: %v %v", hits, e)
	}
	put("docs/example.md", strings.Repeat("<", 7)+" HEAD\n")
	put("roles/task.md", strings.Repeat("a", 11413))
	put(".github/workflows/test.yml", "on: pull_request\npermissions: {}\njobs:\n  a:\n    runs-on: paid-runner\n")
	hits, e := Check(root)
	if e != nil || len(hits) != 3 {
		t.Fatalf("bad: %v %v", hits, e)
	}
}
