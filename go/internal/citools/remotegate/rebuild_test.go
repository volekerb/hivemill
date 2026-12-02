package remotegate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRebuiltTreeIncludesIgnoredTrackedFiles(t *testing.T) {
	f := newFixture(t)
	run := filepath.Join(f.home, "run")
	f.write(filepath.Join(run, "base", "old.txt"), "base only\n", 0600)
	f.write(filepath.Join(run, "base", "changed.txt"), "before\n", 0600)
	f.write(filepath.Join(run, "head", "changed.txt"), "after\n", 0600)
	f.write(filepath.Join(run, "head", ".gitignore"), "docs/hidden.md\n", 0600)
	f.write(filepath.Join(run, "head", "docs/hidden.md"), "tracked document\n", 0600)
	out, rc := f.command("bash", filepath.Join(f.root, "ci/remote_gate_driver.sh"), "--rebuild-tree", run, "abcdef", "123456")
	if rc != 0 {
		t.Fatalf("%d %s", rc, out)
	}
	f.repo = filepath.Join(run, "head")
	diff := f.git("diff", "--name-status", "gate-base", "HEAD")
	for _, want := range []string{"A\t.gitignore", "A\tdocs/hidden.md", "M\tchanged.txt", "D\told.txt"} {
		if !strings.Contains(diff, want) {
			t.Fatalf("missing %q: %s", want, diff)
		}
	}
	if status := f.git("status", "--porcelain", "--ignored"); status != "" {
		t.Fatalf("unclean reconstructed tree: %s", status)
	}
	if f.git("rev-parse", "origin/main") != f.git("rev-parse", "gate-base") {
		t.Fatal("origin/main does not identify reconstructed base")
	}
	if f.git("show", "gate-base:changed.txt") != "before" {
		t.Fatal("base content changed")
	}
	b, err := os.ReadFile(filepath.Join(run, "base", "old.txt"))
	if err != nil || string(b) != "base only\n" {
		t.Fatalf("base tree mutated: %s %v", b, err)
	}
	f.noSSH()
}
