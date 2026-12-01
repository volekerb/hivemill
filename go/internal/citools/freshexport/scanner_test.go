package freshexport

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanGoWithoutPythonAndWithExplicitTerms(t *testing.T) {
	root := t.TempDir()
	put := func(name, text string) string {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put("scrub_allowlist.txt", "")
	terms := put("terms.txt", "private-example-marker\n")
	target := put("input.txt", "private-example-marker\n")
	t.Setenv("SCRUB_"+"TERMS_FILE", terms)
	// No interpreter (or any other executable) can be found during the path scan.
	t.Setenv("PATH", root)
	for _, tc := range []struct {
		drop bool
		want int
	}{{false, 1}, {true, 0}} {
		out, errs, rc, err := ScanGo(root, tc.drop, "--path", target)
		if err != nil || rc != tc.want {
			t.Fatalf("drop=%v: rc=%d err=%v stdout=%s stderr=%s", tc.drop, rc, err, out, errs)
		}
		if os.Getenv("SCRUB_"+"TERMS_FILE") != terms {
			t.Fatal("scanner mutated the caller environment")
		}
	}
	target = put("input.txt", "gh"+"p_"+strings.Repeat("a", 36)+"\n")
	_, _, rc, err := ScanGo(root, true, "--path", target)
	if err != nil || rc != 1 {
		t.Fatalf("generic token not blocked: %d %v", rc, err)
	}
}

func TestScanGoHistoryIgnoresGitRedirects(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"scrub_allowlist.txt": "", "history.txt": "", "terms.txt": "private-example-marker\n", "repo/file": "private-example-marker\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "file"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = GitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	t.Setenv("SCRUB_"+"TERMS_FILE", filepath.Join(root, "terms.txt"))
	t.Setenv("GIT_DIR", filepath.Join(root, "missing"))
	out, errs, rc, err := ScanGo(root, false, "--history", repo, "--history-allowlist", filepath.Join(root, "history.txt"))
	if err != nil || rc != 1 {
		t.Fatalf("owner term missed or scan redirected: rc=%d err=%v out=%s stderr=%s", rc, err, out, errs)
	}
}
