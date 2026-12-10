package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/guard"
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

// pushCheck runs the worker guard on cmd as the coder session of run would: its own worktree recorded in the guard
// export and the environment taskEnv gives it.
func pushCheck(t *testing.T, r *Runner, s *SQLite, run *Run, cmd string) error {
	t.Helper()
	wt := filepath.Join(r.Env.Home, "worktrees", "G-001-"+run.Task)
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE tasks SET worktree=? WHERE id=?`, wt, run.Task); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteGuardExport(time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_HOME", r.Env.Home)
	t.Setenv("FACTORY_AGENT", "claude-coder-"+strings.ToLower(run.Task)+"-a7")
	t.Setenv(guard.PushTaskVar, r.taskEnv(run)[guard.PushTaskVar])
	return guard.Check(cmd, wt, "coder", false)
}

// freshRun is the run startBranch gives the re-file id.
func freshRun(t *testing.T, r *Runner, s *SQLite, id string) *Run {
	t.Helper()
	b := startFor(t, r, s, id)
	return &Run{Task: id, Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: b,
		Agent: "claude-coder-" + strings.ToLower(id) + "-a7", Continues: r.continuesFrom(id, b)}
}

func TestRefileFlaggedBranchStartsFresh(t *testing.T) {
	r, s, _, _ := freshCase(t, "id "+ptKey)
	id := refileOf1(t, s)
	want := "factory/" + strings.ToLower(id)
	run := freshRun(t, r, s, id)
	if run.Branch != want {
		t.Fatalf("flagged old branch: started on %q, want %q", run.Branch, want)
	}
	if run.Continues != "" {
		t.Errorf("the fresh branch must not pin a push to the old one: continues %q", run.Continues)
	}
	if err := pushCheck(t, r, s, run, "git push origin HEAD:"+want); err != nil {
		t.Errorf("the worker guard refuses the push of the fresh branch: %v", err)
	}
	if err := pushCheck(t, r, s, run, "git push origin HEAD:factory/t-0001"); err == nil {
		t.Errorf("the worker guard allows a push to the old branch")
	}
}

func TestRefileOldBranchKeptReadable(t *testing.T) {
	r, s, _, bare := freshCase(t, "id "+ptKey)
	before := oldTip(t, bare)
	id := refileOf1(t, s)
	run := freshRun(t, r, s, id)
	if after := oldTip(t, bare); after != before {
		t.Errorf("old branch moved: %s -> %s", before, after)
	}
	if out, err := exec.Command("git", "-C", bare, "show", "factory/t-0001:cfg.txt").Output(); err != nil || !strings.Contains(string(out), "id ") {
		t.Errorf("cannot read the old branch: %v %q", err, out)
	}
	if o, b := r.freshSource(run); o != "T-0001" || b != "factory/t-0001" {
		t.Errorf("fresh source = %q %q", o, b)
	}
	if note := freshNote("T-0001", "factory/t-0001"); !strings.Contains(note, "read-only") || !strings.Contains(note, "git show origin/factory/t-0001") {
		t.Errorf("note: %q", note)
	}
	// the reads the note names pass the worker guard
	for _, cmd := range []string{"git fetch origin factory/t-0001", "git show origin/factory/t-0001:cfg.txt"} {
		if err := pushCheck(t, r, s, run, cmd); err != nil {
			t.Errorf("%q: %v, want allow", cmd, err)
		}
	}
}

func TestRefileCleanOpenPRKeepsBranch(t *testing.T) {
	r, s, f, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	run := freshRun(t, r, s, id)
	if run.Branch != "factory/t-0001" {
		t.Fatalf("clean old branch: started on %q, want the old branch", run.Branch)
	}
	if run.Continues != "t-0001" {
		t.Errorf("a continued branch keeps its push pin: continues %q", run.Continues)
	}
	task, err := s.Task(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.adoptPR(run, task); err != nil {
		t.Fatal(err)
	}
	old := openPRof(1, "factory/t-0001").URL
	if run.PRURL != old || len(f.prs) != 1 {
		t.Errorf("PR %q (%d PRs), want the old PR %q", run.PRURL, len(f.prs), old)
	}
	if err := pushCheck(t, r, s, run, "git push origin HEAD:factory/t-0001"); err != nil {
		t.Errorf("the worker guard refuses the push of the continued branch: %v", err)
	}
}

func TestWorkerGuardStillRefusesForcePushAndOtherBranches(t *testing.T) {
	r, s, _, _ := freshCase(t, "id "+ptKey)
	id := refileOf1(t, s)
	run := freshRun(t, r, s, id)
	own := "factory/" + strings.ToLower(id)
	for _, cmd := range []string{
		"git push --force origin HEAD:" + own,
		"git push -f origin HEAD:" + own,
		"git push --force-with-lease origin HEAD:" + own,
		"git push origin +HEAD:" + own,
		"git push origin HEAD:factory/t-0001",
		"git push origin +HEAD:factory/t-0001",
		"git push origin HEAD:factory/t-0144",
		"git push origin HEAD:main",
		"git push origin --delete factory/t-0001",
	} {
		if err := pushCheck(t, r, s, run, cmd); err == nil || guard.IsDelegate(err) {
			t.Errorf("%q: %v, want block", cmd, err)
		}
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

// A person reopened and closed again a PR the runner had closed: the runner's older event record is not this close.
func TestRefileOfPersonReclosedPRStartsFresh(t *testing.T) {
	r, s, f, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	for url, p := range f.prs {
		p.State = "CLOSED"
		f.transitions[url] = 3 // runner close, person reopen, person close
		if err := s.SetMeta(prClosedKey+url, "event:transition-1"); err != nil {
			t.Fatal(err)
		}
	}
	if got := startFor(t, r, s, id); got != "factory/"+strings.ToLower(id) {
		t.Errorf("person's later close: started on %q", got)
	}
}

// A re-file already continuing the old branch is scanned again: a scan that could not run the first time must not keep
// it on a branch the gate refuses for good.
func TestRefileContinuedFlaggedBranchStartsFresh(t *testing.T) {
	r, s, _, _ := freshCase(t, "id "+ptKey)
	id := refileOf1(t, s)
	if _, err := s.db.Exec(`UPDATE tasks SET branch='factory/t-0001', pr_url=? WHERE id=?`, openPRof(1, "factory/t-0001").URL, id); err != nil {
		t.Fatal(err)
	}
	if got := startFor(t, r, s, id); got != "factory/"+strings.ToLower(id) {
		t.Errorf("continued flagged branch: started on %q", got)
	}
}

func TestFreshRetryBriefNamesTheOldBranch(t *testing.T) {
	old := &Run{Task: "T-0002", Branch: "factory/t-0001", State: Failed, FailReason: "guard"}
	b := freshRetryBrief(2, old, "factory/t-0002", "n")
	old.NotStarted, old.Unsent = "moved", "gate said x"
	b = freshRetryBrief(2, old, "factory/t-0002", "n")
	for _, want := range []string{"attempt 2", "factory/t-0001", "fresh branch factory/t-0002", "does not hold", "Planner note: n", "gate said x"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q: %s", want, b)
		}
	}
	if strings.Contains(b, "Do not start over") {
		t.Errorf("brief contradicts the fresh branch: %s", b)
	}
}

// Leaving a continued branch drops the task's link to the old PR, which adoptPR would refuse on the fresh branch.
func TestRefileLeavingContinuedBranchDropsOldPR(t *testing.T) {
	r, s, _, _ := freshCase(t, "id "+ptKey)
	id := refileOf1(t, s)
	if _, err := s.db.Exec(`UPDATE tasks SET branch='factory/t-0001', pr_url=? WHERE id=?`, openPRof(1, "factory/t-0001").URL, id); err != nil {
		t.Fatal(err)
	}
	run := freshRun(t, r, s, id)
	x, err := s.Task(id)
	if err != nil {
		t.Fatal(err)
	}
	if x.PRURL != "" {
		t.Errorf("task keeps the old PR %q", x.PRURL)
	}
	if err := r.adoptPR(run, x); err != nil {
		t.Errorf("adoptPR on the fresh branch: %v", err)
	}
}

// An asked-for fresh branch does not need the old PR: one that cannot be read does not stop the start.
func TestRefileFreshBranchRequestedWithUnreadablePR(t *testing.T) {
	r, s, f, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	if err := s.SetMeta(FreshBranchKey+id, "1"); err != nil {
		t.Fatal(err)
	}
	for url := range f.prs {
		delete(f.prs, url)
	}
	if got := startFor(t, r, s, id); got != "factory/"+strings.ToLower(id) {
		t.Errorf("requested fresh branch: started on %q", got)
	}
	if o, _ := r.freshSource(&Run{Task: id, Branch: "factory/" + strings.ToLower(id)}); o != "T-0001" {
		t.Errorf("fresh source %q", o)
	}
}

// A retry that leaves for a fresh branch does not adopt, or refuse on, the PR its earlier attempt had on the old branch.
func TestRefileFreshRetrySkipsEarlierAttemptPR(t *testing.T) {
	r, s, _, _ := freshCase(t, "id "+ptKey)
	id := refileOf1(t, s)
	url := openPRof(1, "factory/t-0001").URL
	prior := endedRun(id, Cancelled, url, time.Hour)
	prior.Branch = "factory/t-0001"
	putRuns(t, s, prior)
	if err := s.SetMeta(prClosedKey+url, "event:transition-1"); err != nil {
		t.Fatal(err)
	}
	run := freshRun(t, r, s, id)
	x, err := s.Task(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.adoptPR(run, x); err != nil {
		t.Fatalf("adoptPR on the fresh branch: %v", err)
	}
	if run.PRURL != "" {
		t.Errorf("the fresh run adopted the old branch's PR %q", run.PRURL)
	}
}

// A start refused after the switch to fresh dropped the old PR link: the next start is still fresh, not the old branch.
func TestRefileFreshDecisionSurvivesRefusedStart(t *testing.T) {
	r, s, f, _ := freshCase(t, "clean")
	id := refileOf1(t, s)
	url := openPRof(1, "factory/t-0001").URL
	if _, err := s.db.Exec(`UPDATE tasks SET branch='factory/t-0001', pr_url=? WHERE id=?`, url, id); err != nil {
		t.Fatal(err)
	}
	for _, p := range f.prs {
		p.State = "CLOSED"
	}
	want := "factory/" + strings.ToLower(id)
	if got := startFor(t, r, s, id); got != want {
		t.Fatalf("closed PR: started on %q", got)
	}
	// the run was never saved: the task still names the old branch, now without its PR
	if _, err := s.db.Exec(`UPDATE tasks SET branch='factory/t-0001', pr_url='' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if got := startFor(t, r, s, id); got != want {
		t.Errorf("after a refused start: started on %q, want %q", got, want)
	}
}

// A fresh retry may ignore only its recorded, same-repository source PR.
func TestFreshRetryRejectsUnrelatedPR(t *testing.T) {
	for _, source := range []string{"", "factory/t-9999"} {
		t.Run("source="+source, func(t *testing.T) {
			r, s, _, _ := freshCase(t, "clean")
			id := refileOf1(t, s)
			url := openPRof(1, "factory/t-0001").URL
			putRuns(t, s, endedRun(id, Cancelled, url, time.Hour))
			if err := s.SetMeta(prClosedKey+url, "event:transition-1"); err != nil {
				t.Fatal(err)
			}
			if err := s.SetMeta(freshSourceKey+id, source); err != nil {
				t.Fatal(err)
			}
			run := &Run{Task: id, Repo: "zz-test/www", Branch: "factory/" + strings.ToLower(id)}
			x, err := s.Task(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.adoptPR(run, x); err == nil || !strings.Contains(err.Error(), "ownership") {
				t.Fatalf("unrelated PR was not refused: %v", err)
			}
		})
	}
}
