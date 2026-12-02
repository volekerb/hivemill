package guard

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPushSkipsPublishedHistory(t *testing.T) {
	for _, scenario := range []string{"published", "message", "merge message", "author", "conflict", "missing remote", "symbolic default", "local symbolic target", "dangling default"} {
		t.Run(scenario, func(t *testing.T) {
			ptHermeticGit(t)
			dir := t.TempDir()
			g := func(args ...string) string { return strings.TrimSpace(runGit(t, dir, args...)) }
			write := func(name, body string) { putFile(t, filepath.Join(dir, name), []byte(body)) }
			commit := func(msg string) string { g("add", "-A"); g("commit", "-q", "-m", msg); return g("rev-parse", "HEAD") }
			term := "zebra" + "corp"
			allow := filepath.Join(t.TempDir(), "allow")
			putFile(t, allow, nil)
			g("init", "-q", "-b", "main")
			write("c.txt", "initial\n")
			commit("base")
			g("checkout", "-q", "-b", "feature")
			write("f.txt", "feature\n")
			base := commit("feature start")
			if scenario == "conflict" {
				write("c.txt", "feature side\n")
				commit("feature edit")
			}
			g("checkout", "-q", "main")
			write("m.txt", "published\n")
			if scenario == "conflict" {
				write("c.txt", "main side\n")
			}
			t.Setenv("GIT_AUTHOR_NAME", term)
			t.Setenv("GIT_COMMITTER_NAME", term)
			public := commit("published work")
			ptHermeticGit(t)
			g("update-ref", "refs/remotes/origin/main", public)
			if scenario == "symbolic default" {
				g("update-ref", "refs/remotes/origin/trunk", public)
				g("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
				g("update-ref", "-d", "refs/remotes/origin/main")
			}
			if scenario == "dangling default" {
				g("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/missing")
			}
			g("checkout", "-q", "feature")
			if scenario == "conflict" {
				out, err := exec.Command("git", "-C", dir, "merge", "--no-edit", "main").CombinedOutput()
				if err == nil || !strings.Contains(string(out), "CONFLICT") {
					t.Fatalf("expected merge conflict: %s %v", out, err)
				}
				write("c.txt", "resolved "+term+"\n")
				commit("resolve")
			} else {
				g("merge", "-q", "--no-edit", "main")
			}
			if scenario == "message" {
				write("g.txt", "g\n")
				commit("about " + term)
			}
			if scenario == "merge message" {
				g("commit", "-q", "--amend", "-m", "Merge main "+term)
			}
			if scenario == "author" {
				write("g.txt", "g\n")
				t.Setenv("GIT_AUTHOR_NAME", term)
				commit("branch work")
				ptHermeticGit(t)
			}
			if scenario == "missing remote" {
				g("update-ref", "-d", "refs/remotes/origin/main")
			}
			if scenario == "local symbolic target" {
				g("symbolic-ref", "refs/remotes/origin/HEAD", "refs/heads/feature")
			}
			al, err := ciLoadAllowlist(allow, nil)
			if err != nil {
				t.Fatal(err)
			}
			hits, err := ciCheckPush(dir, base, "HEAD", newCIScanner([]string{term}, true), al)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			switch scenario {
			case "message", "merge message":
				want = ":message"
			case "author", "missing remote", "local symbolic target", "dangling default":
				want = ":author"
			case "conflict":
				want = "c.txt:1"
			}
			if want == "" && len(hits) != 0 {
				t.Fatalf("published history produced findings: %v", hits)
			}
			if want != "" {
				found := false
				for _, hit := range hits {
					if hit.id == idOwnerTerm && strings.Contains(hit.loc, want) {
						found = true
					}
					if strings.Contains(hit.loc+hit.masked, term) {
						t.Fatal("term leaked")
					}
				}
				if !found {
					t.Fatalf("missing %s finding: %v", want, hits)
				}
			}
			ids, err := checkPush(dir, base, "HEAD", newScrubScanner([]string{term}), allow)
			if err != nil {
				t.Fatal(err)
			}
			if want != "" && scenario != "missing remote" && scenario != "local symbolic target" && scenario != "dangling default" && len(hits) != 1 {
				t.Fatalf("expected only the branch finding: %v", hits)
			}
			termsFile := filepath.Join(t.TempDir(), "terms")
			putFile(t, termsFile, []byte(term+"\n"))
			t.Setenv(termsVar, "")
			var out, stderr strings.Builder
			code := CIPublicTextGuardMain([]string{"--terms-file", termsFile, "push", "--repo", dir, "--allowlist", allow, base, "HEAD"}, strings.NewReader(""), &out, &stderr)
			expectedCode := 0
			if want != "" {
				expectedCode = 1
			}
			if code != expectedCode || strings.Contains(out.String()+stderr.String(), term) {
				t.Fatalf("command code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
			}
			if len(ids) != len(hits) {
				t.Fatalf("worker and command scanners disagree: %v vs %v", ids, hits)
			}
		})
	}
}
