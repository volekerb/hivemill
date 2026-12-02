package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite" // the driver of the config DB the tests create

	"factory/go/internal/guard"
)

const zeros = "0000000000000000000000000000000000000000"

// makeHome is a temp factory home: db/factory.db with the two config rows, a terms file (synthetic terms only) and
// ci/scrub_allowlist.txt (the Go tool looks for it under the home).
func makeHome(t *testing.T, publicRepos string, withTerms bool) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "ci", "scrub_allowlist.txt"), "")
	write(t, filepath.Join(home, "terms.txt"), syntheticTerms)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	if _, err := db.Exec("CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{"public_text_repos": publicRepos}
	if withTerms {
		rows["scrub_terms_file"] = filepath.Join(home, "terms.txt")
	}
	for k, v := range rows {
		if _, err := db.Exec("INSERT INTO config VALUES (?, ?)", k, v); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// pushRepo has a base commit (the "origin/main" the hook merge-bases against) and a feature commit.
func pushRepo(t *testing.T, e []string, featureFile, featureMsg string) (repo, base, head string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, e, "init", "-q", "-b", "main")
	write(t, filepath.Join(repo, "README.md"), "base\n")
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "-m", "base")
	base = strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
	git(t, repo, e, "update-ref", "refs/remotes/origin/main", base)
	git(t, repo, e, "checkout", "-q", "-b", "feature")
	write(t, filepath.Join(repo, "f.txt"), featureFile)
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "-m", featureMsg)
	head = strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
	return repo, base, head
}

func TestPrePushParity(t *testing.T) {
	bin := goBin(t, "ci-pre-push-public-text")
	e := env(t)
	public := "https://github.com/acme/widgets.git"
	clean := "just words\nversion 1.2.3\n"
	blocked := "owner Zorbulonic and host db01\x2ecorp\x2elan\n"
	crepo, _, chead := pushRepo(t, e, clean, "clean change")
	brepo, bbase, bhead := pushRepo(t, e, blocked, "change mentioning qux")
	refs := func(sha, remoteSha string) string {
		return "refs/heads/feature " + sha + " refs/heads/feature " + remoteSha + "\n"
	}

	cases := []struct {
		name     string
		repo     string
		repos    string
		terms    bool
		url      string
		stdin    string
		wantExit int
	}{
		{"clean push to a public repo", crepo, "acme/widgets", true, public, refs(chead, zeros), 0},
		{"blocked push to a public repo", brepo, "acme/widgets", true, public, refs(bhead, zeros), 1},
		{"blocked push, remote sha known", brepo, "acme/widgets", true, public, refs(bhead, bbase), 1},
		{"blocked push to another repo", brepo, "acme/widgets", true, "git\x40github.com:other/thing.git", refs(bhead, zeros), 0},
		{"no public repos configured", brepo, "", true, public, refs(bhead, zeros), 0},
		{"blocked ref name", crepo, "acme/widgets", true, public, "refs/heads/feature " + chead + " refs/heads/Zorbulonic-x " + zeros + "\n", 1},
		{"delete publishes nothing", brepo, "acme/widgets", true, public, "(delete) " + zeros + " refs/heads/old " + chead + "\n", 0},
		{"short and blank lines", brepo, "acme/widgets", true, public, "\n   \nonly three fields\n", 0},
		{"no terms file configured", crepo, "acme/widgets", false, public, refs(chead, zeros), 1},
		{"unparsable url with a public repo", crepo, "acme/widgets", true, "nonsense", refs(chead, zeros), 0},
	}
	// Exact reference messages captured before removing the Python runtime.
	refusals := map[string]string{
		"blocked push to a public repo":  "public text: 3 hits: owner-term, private-host; reword or drop the commits (git rebase -i), then push again",
		"blocked push, remote sha known": "public text: 3 hits: owner-term, private-host; reword or drop the commits (git rebase -i), then push again",
		"blocked ref name":               "public text: 1 hits: owner-term; reword or drop the commits (git rebase -i), then push again",
		"no terms file configured":       "public-text-guard: no owner terms loaded. Set SCRUB_TERMS_FILE (or the scrub_terms_file config) to the owner terms file.",
	}
	for _, c := range cases {
		home := makeHome(t, c.repos, c.terms)
		args := []string{"--home", home, "origin", c.url}
		g := run(t, c.repo, e, c.stdin, append([]string{bin}, args...)...)
		expected := ""
		if refusal, ok := refusals[c.name]; ok {
			expected = "pre-push: refused (" + refusal + ")\n"
		}
		if g.code != c.wantExit || g.stdout != "" || g.err != expected || strings.Contains(g.err, "Zorbulonic") {
			t.Errorf("%s: exit %d stdout %q stderr %q; want exit %d stderr %q", c.name, g.code, g.stdout, g.err, c.wantExit, expected)
		}
	}
}

func TestPrePushParityErrors(t *testing.T) {
	bin := goBin(t, "ci-pre-push-public-text")
	e := env(t)
	repo, _, head := pushRepo(t, e, "x\n", "c")
	for _, args := range [][]string{{}, {"--home"}, {"--home", "h", "origin"}, {"origin", "url", "x", "y"}} {
		g := run(t, repo, e, "", append([]string{bin}, args...)...)
		if g.code != 1 || g.stdout != "" || g.err != "pre-push: refused (usage: pre_push_public_text.py --home DIR REMOTE URL)\n" {
			t.Errorf("usage %v: exit %d stderr %q", args, g.code, g.err)
		}
	}
	// a missing DB refuses the push (exit 1), as does a home without ci/ and a file that is no database
	missing := t.TempDir()
	for _, home := range []string{missing, func() string {
		h := t.TempDir()
		write(t, filepath.Join(h, "db", "factory.db"), "not a database")
		return h
	}()} {
		stdin := "refs/heads/f " + head + " refs/heads/f " + zeros + "\n"
		g := run(t, repo, e, stdin, bin, "--home", home, "origin", "https://github.com/acme/widgets")
		if g.code != 1 || !strings.Contains(g.err, "factory config unreadable") {
			t.Errorf("home %s: exit %d stderr %q", home, g.code, g.err)
		}
	}
	// no origin/main and no remote sha: nothing to check the push against
	norepo := t.TempDir()
	git(t, norepo, e, "init", "-q", "-b", "main")
	write(t, filepath.Join(norepo, "a"), "a\n")
	git(t, norepo, e, "add", "-A")
	git(t, norepo, e, "commit", "-q", "-m", "c")
	sha := strings.TrimSpace(git(t, norepo, e, "rev-parse", "HEAD"))
	home := makeHome(t, "acme/widgets", true)
	stdin := "refs/heads/main " + sha + " refs/heads/main " + zeros + "\n"
	g := run(t, norepo, e, stdin, bin, "--home", home, "origin", "https://github.com/acme/widgets")
	if g.code != 1 || g.err != "pre-push: refused (no base to check the push against: run git fetch origin so origin/main exists)\n" {
		t.Errorf("no base: exit %d stderr %q", g.code, g.err)
	}
}

// slugs are remote URL shapes: https, scp-style, local paths, queries, trailing slashes, odd leftovers.
var slugs = []string{
	"https://github.com/Acme/Widgets.git", "https://github.com/acme/widgets", "git\x40github.com:acme/widgets.git",
	"ssh://git\x40github.com/acme/widgets.git/", "/srv/git/Acme/Widgets.GIT", "https://github.com/acme/widgets.git?x=1#frag",
	"nonsense", "", "a/b", "./b", "../b", "x/..", "https://host/", "https://host/only", " https://github.com/a/b \n",
	"https://github.com/a/b.git\n/", "host:path", "u\x40h:a/b.git", "a/\u0130b", "a/b.git.git", "///a///b///",
}

func TestPrePushParityRepoSlug(t *testing.T) {
	raw, err := os.ReadFile("testdata/slugs.json")
	if err != nil {
		t.Fatal(err)
	}
	var expected []*string
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	if len(expected) != len(slugs) {
		t.Fatalf("got %d contracts for %d URLs", len(expected), len(slugs))
	}
	for i, url := range slugs {
		got, ok := guard.CIRepoSlug(url)
		want := expected[i]
		if ok != (want != nil) || (want != nil && got != *want) {
			t.Errorf("url %q: got %q valid=%v; expected %v", url, got, ok, want)
		}
	}
}
