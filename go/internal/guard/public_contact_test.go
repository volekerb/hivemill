package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicContactAllowlistScope(t *testing.T) {
	ptHermeticGit(t)
	t.Setenv(termsVar, "")
	addr := "hello" + "@hivemill.dev"
	other := "private" + "@hivemill.dev"
	primary := `<a class="btn btn--primary" href="mailto:` + addr + `">Discuss a pilot<span aria-hidden="true">↗</span></a>`
	footer := `<a class="ed-link" href="mailto:` + addr + `">` + addr + `<span aria-hidden="true">↗</span></a>`
	simple := `<a href="mailto:` + addr + `">Email ` + addr + `</a>`
	path := "work-with-me/index.html"
	allow := filepath.Join(g2RepoRoot(t), "ci", "scrub_allowlist.txt")
	for _, c := range []struct {
		name, path, line, term string
		blocked                bool
	}{
		{"primary", path, primary, "", false},
		{"footer", path, "  " + footer, "", false},
		{"simple", path, simple, "", false},
		{"another-path", "other/index.html", primary, "", true},
		{"same-line-other-address", path, primary + " " + other, "", true},
		{"other-link-target", path, strings.Replace(footer, addr, other, 1), "", true},
		{"domain-suffix", path, strings.ReplaceAll(primary, addr, addr+".invalid"), "", true},
		{"local-prefix", path, strings.ReplaceAll(primary, addr, "not"+addr), "", true},
		{"owner-term", path, primary, "Discuss", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			runGit(t, root, "init", "-q")
			runGit(t, root, "commit", "-q", "--allow-empty", "-m", "base")
			base := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
			putFile(t, filepath.Join(root, c.path), []byte(c.line+"\n"))
			runGit(t, root, "add", "-A")
			runGit(t, root, "commit", "-q", "-m", "page")
			var terms []string
			if c.term != "" {
				terms = []string{c.term}
			}
			hits, err := checkPush(root, base, "HEAD", newScrubScanner(terms), allow)
			if err != nil {
				t.Fatal(err)
			}
			if (len(hits) > 0) != c.blocked {
				t.Errorf("push blocked=%v want %v: %v", len(hits) > 0, c.blocked, hits)
			}
			termsFile := filepath.Join(t.TempDir(), "terms.txt")
			if err := os.WriteFile(termsFile, []byte(strings.Join(terms, "\n")), 0600); err != nil {
				t.Fatal(err)
			}
			var out, errs strings.Builder
			code := CIScrubScanWithTerms([]string{"--tree", root, "--allowlist", allow}, termsFile, &out, &errs)
			want := 0
			if c.blocked {
				want = 1
			}
			if code != want {
				t.Errorf("tree exit=%d want %d: %s %s", code, want, out.String(), errs.String())
			}
		})
	}
}
