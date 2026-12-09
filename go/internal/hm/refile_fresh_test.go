package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// freshCase is a project checkout whose origin holds main and the branch factory/t-0001, whose one commit adds content.
func freshCase(t *testing.T, content string) (*Runner, *SQLite, *fakePRs, string) {
	t.Helper()
	r, s := testRunner(t, "")
	home, root := r.Env.Home, t.TempDir()
	list := filepath.Join(home, "owner.list")
	if err := os.WriteFile(list, []byte(ptTerm+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "ci"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "ci", "scrub_allowlist.txt"), []byte(HomeAllowlist), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFactoryCfg("scrub_terms_file", list); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCRUB_TERMS_FILE", "")
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@users.noreply.github.com",
			"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	bare, repo := filepath.Join(root, "origin.git"), filepath.Join(root, "repo")
	git(root, "init", "-q", "--bare", "-b", "main", bare)
	git(root, "init", "-q", "-b", "main", repo)
	git(repo, "remote", "add", "origin", bare)
	git(repo, "commit", "-q", "--allow-empty", "-m", "base")
	git(repo, "push", "-q", "origin", "main")
	git(repo, "checkout", "-q", "-b", "factory/t-0001")
	if err := os.WriteFile(filepath.Join(repo, "cfg.txt"), []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(repo, "add", "-A")
	git(repo, "commit", "-q", "-m", "early")
	git(repo, "push", "-q", "origin", "factory/t-0001")
	git(repo, "checkout", "-q", "main")
	git(repo, "branch", "-q", "-D", "factory/t-0001")
	git(repo, "update-ref", "-d", "refs/remotes/origin/factory/t-0001")
	if _, err := s.db.Exec(`UPDATE projects SET repo_path=? WHERE id='www'`, repo); err != nil {
		t.Fatal(err)
	}
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			return 1, string(out), err.Error()
		}
		return 0, string(out), ""
	}
	putRuns(t, s, endedRun("T-0001", Failed, pr.URL, 0))
	return r, s, f, bare
}

func startFor(t *testing.T, r *Runner, s *SQLite, task string) string {
	t.Helper()
	x, err := s.Task(task)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.startBranch(x)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func refileOf1(t *testing.T, s *SQLite) string {
	t.Helper()
	id, err := s.AddTask("G-001", "zz-test again", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func oldTip(t *testing.T, bare string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", bare, "rev-parse", "factory/t-0001").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestRefileOfFlaggedBranchStartsFresh(t *testing.T) {
	r, s, _, bare := freshCase(t, "id "+ptKey)
	before := oldTip(t, bare)
	id := refileOf1(t, s)
	want := "factory/" + strings.ToLower(id)
	if got := startFor(t, r, s, id); got != want {
		t.Fatalf("flagged old branch: started on %q, want %q", got, want)
	}
	if r.continuesFrom(id, want) != "" {
		t.Errorf("the fresh branch must not pin a push to the old one")
	}
	// the old branch is unchanged and its files stay readable
	if after := oldTip(t, bare); after != before {
		t.Errorf("old branch moved: %s -> %s", before, after)
	}
	if out, err := exec.Command("git", "-C", bare, "show", "factory/t-0001:cfg.txt").Output(); err != nil || !strings.Contains(string(out), "id ") {
		t.Errorf("cannot read the old branch: %v %q", err, out)
	}
	if o, b := r.freshSource(&Run{Task: id, Branch: want}); o != "T-0001" || b != "factory/t-0001" {
		t.Errorf("fresh source = %q %q", o, b)
	}
	if note := freshNote("T-0001", "factory/t-0001"); !strings.Contains(note, "read-only") || !strings.Contains(note, "git show origin/factory/t-0001") {
		t.Errorf("note: %q", note)
	}
}

func TestRefileOfCleanBranchWithOpenPRContinues(t *testing.T) {
	r, s, _, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	if got := startFor(t, r, s, id); got != "factory/t-0001" {
		t.Errorf("clean old branch: started on %q, want the old branch", got)
	}
	if r.continuesFrom(id, "factory/t-0001") != "t-0001" {
		t.Errorf("a continued branch keeps its push pin")
	}
}

func TestRefileFreshBranchRequestedByPlanner(t *testing.T) {
	r, s, _, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	if err := s.SetMeta(FreshBranchKey+id, "1"); err != nil {
		t.Fatal(err)
	}
	if got := startFor(t, r, s, id); got != "factory/"+strings.ToLower(id) {
		t.Errorf("requested fresh branch: started on %q", got)
	}
}

func TestRefileOfHumanClosedPRStartsFresh(t *testing.T) {
	r, s, f, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	for _, p := range f.prs {
		p.State = "CLOSED"
	}
	if got := startFor(t, r, s, id); got != "factory/"+strings.ToLower(id) {
		t.Errorf("closed PR: started on %q", got)
	}
}
