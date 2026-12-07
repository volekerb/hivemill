package hm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"factory/go/internal/guard"
)

// fakePRs is the gh side of a repo: PRs by URL, and every call that changes one.
type fakePRs struct {
	prs         map[string]*PR
	calls       [][]string
	inputs      []string
	transitions map[string]int
}

func newFakePRs(r *Runner, prs ...PR) *fakePRs {
	f := &fakePRs{prs: map[string]*PR{}, transitions: map[string]int{}}
	for _, p := range prs {
		f.prs[p.URL] = &p
		if p.State == "CLOSED" {
			f.transitions[p.URL] = 1
		}
	}
	r.Tools.GH = func(in string, args ...string) (int, string, string) {
		if args[0] == "api" {
			for url, p := range f.prs {
				parts := strings.Split(url, "/")
				n := parts[len(parts)-1]
				if strings.Contains(args[len(args)-1], "pullRequest(number:"+n+")") {
					return 0, fakeTransitionJSON(p.State, f.transitions[url]), ""
				}
			}
			return 1, "", "unknown PR"
		}
		switch args[1] {
		case "view":
			p := f.prs[args[2]]
			if p == nil {
				return 1, "", "no such PR"
			}
			b, err := json.Marshal(p)
			if err != nil {
				panic(err)
			}
			return 0, string(b), ""
		case "list":
			for _, p := range f.prs {
				if strings.EqualFold(p.State, args[7]) && p.HeadRefName == args[5] {
					return 0, p.URL, ""
				}
			}
			return 0, "", ""
		}
		f.calls, f.inputs = append(f.calls, args), append(f.inputs, in)
		switch args[1] {
		case "close":
			f.transitions[args[2]]++
			f.prs[args[2]].State, f.prs[args[2]].ClosedAt = "CLOSED", nowISO()
		case "reopen":
			f.transitions[args[2]]++
			f.prs[args[2]].State = "OPEN"
		case "edit":
			f.prs[args[2]].Body = in
			for i, arg := range args {
				if arg == "--title" && i+1 < len(args) {
					f.prs[args[2]].Title = args[i+1]
				}
			}
		}
		return 0, "", ""
	}
	return f
}

// did lists the changing calls of one kind, each as one line.
func (f *fakePRs) did(kind string) []string {
	var out []string
	for _, c := range f.calls {
		if c[1] == kind {
			out = append(out, strings.Join(c, " "))
		}
	}
	return out
}

func openPRof(n int, branch string) PR {
	cross := false
	return PR{IsCrossRepository: &cross, State: "OPEN", HeadRefName: branch, HeadRefOid: landHead, Body: "## Summary\nx",
		URL: fmt.Sprintf("https://github.com/zz-test/www/pull/%d", n)}
}

func endedRun(task, state, url string, ago time.Duration) *Run {
	return &Run{Task: task, Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: "factory/" + strings.ToLower(task),
		Agent: "claude-coder-" + strings.ToLower(task) + "-a7", State: state, PRURL: url, Round: 1, FailReason: "budget spent",
		Dispatched: time.Now().Add(-2 * time.Hour).Format(time.RFC3339), Ended: time.Now().Add(-ago).Format(time.RFC3339)}
}

func setStatus(t *testing.T, s *SQLite, id, status string) {
	t.Helper()
	if err := s.TaskStatus(id, status, ""); err != nil {
		t.Fatal(err)
	}
}

func TestRefileReusesBranchAndPR(t *testing.T) {
	r, s, _, _ := cloneRunner(t)
	if err := s.SetCfg("session_machines", ""); err != nil {
		t.Fatal(err)
	}
	// the first run pushed its branch and opened a PR, then failed
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(t.TempDir(), "old")
	_, origin, _ := r.Tools.Git(task.RepoPath, "remote", "get-url", "origin")
	mustGit(t, task.RepoPath, "clone", "-q", origin, seed)
	if err := os.WriteFile(filepath.Join(seed, "old.txt"), []byte("old work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "old.txt")
	mustGit(t, seed, "commit", "-qm", "old work")
	mustGit(t, seed, "push", "-q", "origin", "HEAD:factory/t-0001")
	oldHead := mustGit(t, seed, "rev-parse", "HEAD")

	old := openPRof(1, "factory/t-0001")
	old.HeadRefOid = oldHead
	f := newFakePRs(r, old)
	run1 := endedRun("T-0001", Failed, old.URL, time.Hour)
	run1.Repo = task.GHRepo
	putRuns(t, s, run1)
	setStatus(t, s, "T-0001", "blocked")
	id, err := s.AddTask("G-001", "zz-test again", "spec", "1. marker - cmd:test -f marker.txt => exit 0", "todo", "[]", 1, "T-0001")
	if err != nil || id != "T-0002" {
		t.Fatal(id, err)
	}

	if err := r.Start(id); err != nil {
		t.Fatal(err)
	}
	run, err := s.Run(id)
	if err != nil || run == nil {
		t.Fatal(run, err)
	}
	if run.Branch != "factory/t-0001" || run.PRURL != old.URL || run.RescuedHead != oldHead {
		t.Fatalf("branch %q, PR %q, rescued %q", run.Branch, run.PRURL, run.RescuedHead)
	}
	if got := mustGit(t, run.Worktree, "rev-parse", "HEAD"); got != oldHead {
		t.Errorf("the clone is at %s, want the old branch head %s", got, oldHead)
	}
	if x, _ := s.Task(id); x.PRURL != old.URL || x.Branch != "factory/t-0001" {
		t.Errorf("task records PR %q, branch %q", x.PRURL, x.Branch)
	}
	if body := f.prs[old.URL].Body; !strings.HasPrefix(body, "## Summary\nx") || !strings.Contains(body, "Re-filed as T-0002") {
		t.Errorf("PR body %q", body)
	}
	if got := f.prs[old.URL].Title; got != "T-0002: zz-test again" {
		t.Fatalf("continued title: %q", got)
	}
	if got := r.taskEnv(run)[guard.PushTaskVar]; got != "t-0001" {
		t.Errorf("%s = %q: the worker guard would refuse the push", guard.PushTaskVar, got)
	}
	if got := r.taskEnv(run1)[guard.PushTaskVar]; got != "" {
		t.Errorf("a run on its own branch got %s = %q", guard.PushTaskVar, got)
	}

	// `hivemill pr create` of the new session updates that PR: no second one
	r.Env.Actor = run.Agent
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO agents(name,role,task_id,status) VALUES(?,'task',?,'live')`, run.Agent, id); err != nil {
		t.Fatal(err)
	}
	f.calls, f.inputs = nil, nil
	out, err := r.PR("create", "T-0002: finish the work", "## Summary\ny", run.Worktree)
	if err != nil || out != old.URL {
		t.Fatalf("pr create: %q %v", out, err)
	}
	if len(f.calls) != 1 || len(f.did("edit")) != 1 || !strings.Contains(f.inputs[0], "## Summary\ny") ||
		!strings.Contains(f.inputs[0], "Re-filed as T-0002") {
		t.Errorf("gh calls %v, body %q", f.calls, f.inputs)
	}

	var created, edited int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE entity='task' AND entity_id=? AND action='pr-create'`, id).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE entity='task' AND entity_id=? AND action='pr-edit'`, id).Scan(&edited); err != nil {
		t.Fatal(err)
	}
	if created != 0 || edited != 1 {
		t.Fatalf("adopted PR audit: create=%d edit=%d", created, edited)
	}

	// the old task's PR is the new run's now: no sweep closes it
	r.sweepPRs()
	if c := f.did("close"); len(c) != 0 {
		t.Errorf("closed a continued PR: %v", c)
	}

	// a re-file of a task whose PR the runner closed reopens it
	run.State, run.Ended, run.FailReason = Failed, nowISO(), "stalled"
	putRuns(t, s, run)
	setStatus(t, s, id, "cancelled")
	r.sweepPRs()
	if len(f.did("close")) != 1 || f.prs[old.URL].State != "CLOSED" {
		t.Fatalf("calls %v", f.calls)
	}
	id3, err := s.AddTask("G-001", "zz-test third", "spec", "1. marker - cmd:test -f marker.txt => exit 0", "todo", "[]", 1, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start(id3); err != nil {
		t.Fatal(err)
	}
	if run3, _ := s.Run(id3); run3.Branch != "factory/t-0001" || run3.PRURL != old.URL || f.prs[old.URL].State != "OPEN" {
		t.Errorf("branch %q, PR %q, state %s", run3.Branch, run3.PRURL, f.prs[old.URL].State)
	}
}

func TestCancelledTaskClosesPR(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	putRuns(t, s, endedRun("T-0001", Cancelled, "", 0)) // no recorded URL: it is found by branch
	cancelTask(t, s, "T-0001")
	r.sweepPRs()
	r.sweepPRs()
	c := f.did("close")
	if len(c) != 1 || !strings.Contains(c[0], pr.URL) || !strings.Contains(c[0], "T-0001 was cancelled") ||
		!strings.Contains(c[0], "`factory/t-0001` is kept") || strings.Contains(c[0], "--delete-branch") {
		t.Fatalf("close calls %v", f.calls)
	}
	if n := events(t, r, "pr.closed"); n != 1 {
		t.Errorf("%d pr.closed events", n)
	}
	if x, _ := s.Task("T-0001"); x.PRURL != pr.URL {
		t.Errorf("the PR found by branch is not recorded: %q", x.PRURL)
	}

	// a failed run waits 30 minutes for a re-file
	for _, c := range []struct {
		name   string
		ago    time.Duration
		refile bool
		closed int
	}{
		{"just failed", 29 * time.Minute, false, 0},
		{"nobody re-filed", 31 * time.Minute, false, 1},
		{"re-filed in time", 31 * time.Minute, true, 0},
	} {
		r, s := testRunner(t, "")
		f := newFakePRs(r, openPRof(1, "factory/t-0001"))
		putRuns(t, s, endedRun("T-0001", Failed, pr.URL, c.ago))
		setStatus(t, s, "T-0001", "blocked")
		if c.refile {
			if _, err := s.AddTask("G-001", "zz-test again", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "T-0001"); err != nil {
				t.Fatal(err)
			}
		}
		r.sweepPRs()
		got := f.did("close")
		if len(got) != c.closed || (c.closed == 1 && !strings.Contains(got[0], "budget spent")) {
			t.Errorf("%s: close calls %v", c.name, got)
		}
	}
}

func TestSupersededPRClosedOnLand(t *testing.T) {
	r, s := testRunner(t, "")
	oldPR, newPR := openPRof(1, "factory/t-0001"), openPRof(2, "factory/t-0002")
	f := newFakePRs(r, oldPR, newPR)
	putRuns(t, s, endedRun("T-0001", Failed, oldPR.URL, time.Minute))
	setStatus(t, s, "T-0001", "blocked")
	id, err := s.AddTask("G-001", "zz-test again", "spec", "1. works - cmd:true => exit 0", "in_progress", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	run := endedRun(id, Merging, newPR.URL, 0)
	run.Worktree = t.TempDir()
	putRuns(t, s, run)
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("before the re-file landed: %v", f.calls)
	}

	f.prs[newPR.URL].State = "MERGED"
	r.finish(run, &PR{State: "MERGED", HeadRefOid: landHead})
	putRuns(t, s, run)
	r.sweepPRs()
	c := f.did("close")
	if len(c) != 1 || !strings.Contains(c[0], oldPR.URL) || !strings.Contains(c[0], "superseded by #2") {
		t.Fatalf("close calls %v", f.calls)
	}
}

// A run held for the owner is theirs to decide: a landed re-file does not close its PR, their cancel does.
func TestHeldPRStaysOpenOnLand(t *testing.T) {
	r, s := testRunner(t, "")
	oldPR, newPR := openPRof(1, "factory/t-0001"), openPRof(2, "factory/t-0002")
	f := newFakePRs(r, oldPR, newPR)
	putRuns(t, s, endedRun("T-0001", Held, oldPR.URL, time.Hour))
	setStatus(t, s, "T-0001", "blocked")
	id, err := s.AddTask("G-001", "zz-test again", "spec", "1. works - cmd:true => exit 0", "in_progress", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	landed := endedRun(id, Merged, newPR.URL, 0)
	r.closeSuperseded(landed)
	putRuns(t, s, landed)
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("closed a held PR: %v", f.calls)
	}
	setStatus(t, s, "T-0001", "cancelled")
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Errorf("after the cancel: %v", f.calls)
	}
	// the run ends as cancelled: a held one would fail on the closed PR and block the task again
	if run, _ := s.Run("T-0001"); run.State != Cancelled {
		t.Errorf("the held run is %s", run.State)
	}
}

// A failed auto-revert stays open for the owner: the base may be broken until it merges.
func TestPRSweepLeavesAFailedRevert(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Failed, pr.URL, time.Hour)
	run.Kind = "revert"
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "blocked")
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Errorf("closed a revert PR: %v", f.calls)
	}
}

func TestStartBranchChecksTheContinuedBranch(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	putRuns(t, s, endedRun("T-0001", Failed, pr.URL, time.Hour))
	id, err := s.AddTask("G-001", "zz-test again", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	start := func(task, recorded, url string) (string, error) {
		x, err := s.Task(task)
		if err != nil {
			t.Fatal(err)
		}
		x.Branch, x.PRURL = recorded, url
		return r.startBranch(x)
	}
	for _, recorded := range []string{"", "factory/t-0001"} {
		if got, err := start(id, recorded, pr.URL); err != nil || got != "factory/t-0001" {
			t.Errorf("recorded %q: %q %v", recorded, got, err)
		}
		f.prs[pr.URL].State = "MERGED"
		if got, err := start(id, recorded, pr.URL); err != nil || got != "factory/t-0002" {
			t.Errorf("recorded %q, merged: %q %v", recorded, got, err)
		}
		f.prs[pr.URL].State = "OPEN"
		delete(f.prs, pr.URL) // gh cannot read it: the start waits
		if got, err := start(id, recorded, pr.URL); err == nil {
			t.Errorf("recorded %q, unreadable PR: started on %q", recorded, got)
		}
		f.prs[pr.URL] = &pr
	}
	// no PR recorded, but one of the branch has merged: not continued
	f.prs[pr.URL].State = "MERGED"
	if got, err := start(id, "factory/t-0001", ""); err != nil || got != "factory/t-0002" {
		t.Errorf("merged, unrecorded PR: %q %v", got, err)
	}
	f.prs[pr.URL].State = "OPEN"
	// the re-file's run holds the old branch: the old task cannot be retried onto it
	run := endedRun(id, Working, pr.URL, 0)
	run.Branch = "factory/t-0001"
	putRuns(t, s, run)
	if got, err := start("T-0001", "factory/t-0001", pr.URL); err == nil {
		t.Errorf("a second run on %q", got)
	}
}

func TestAdoptPRLeavesAHumanCloseAndForgetsIt(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	pr.State, pr.ClosedAt = "CLOSED", time.Now().Format(time.RFC3339)
	f := newFakePRs(r, pr)
	// The runner closed it one second ago; a later human closure must not be
	// attributed to the runner merely because it happened within five minutes.
	if err := s.SetMeta(prClosedKey+pr.URL, "github:"+time.Now().Add(-time.Second).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if err := s.TaskPR("T-0001", pr.URL, ""); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	run := &Run{Task: "T-0001", Repo: "zz-test/www", Branch: "factory/t-0001"}
	if err := r.adoptPR(run, task); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 || run.PRURL != "" {
		t.Errorf("reopened a PR a person closed: %v, %q", f.calls, run.PRURL)
	}
	if x, _ := s.Task("T-0001"); x.PRURL != "" {
		t.Errorf("the task keeps the closed PR %q", x.PRURL)
	}
}

// A PR that cannot be read stops the adoption: a start must not open a second one.
func TestAdoptPRWaitsForAnUnreadablePR(t *testing.T) {
	r, s := testRunner(t, "")
	newFakePRs(r)
	url := "https://github.com/zz-test/www/pull/9"
	if err := s.SetMeta(prClosedKey+url, nowISO()); err != nil {
		t.Fatal(err)
	}
	if err := s.TaskPR("T-0001", url, ""); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.adoptPR(&Run{Task: "T-0001", Repo: "zz-test/www", Branch: "factory/t-0001"}, task); err == nil {
		t.Error("no error")
	}
}

// A sweep that read a run before it started again does not close the new run's PR.
func TestPRCloseSkipsARestartedRun(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	old := endedRun("T-0001", Failed, pr.URL, time.Hour)
	again := *old
	again.State, again.Dispatched = Working, nowISO()
	putRuns(t, s, &again)
	if called, _, _ := r.closePR(old, "why", ""); called || len(f.calls) != 0 {
		t.Errorf("calls %v", f.calls)
	}
}

// Runs that cost no gh call do not use up the sweep's cap, and a failed one waits before it is tried again.
func TestPRSweepCapCountsGHCallsOnly(t *testing.T) {
	r, s := testRunner(t, "")
	f := newFakePRs(r)
	run := endedRun("T-0001", Cancelled, "https://github.com/zz-test/www/pull/9", 0) // gh cannot read it
	putRuns(t, s, run)
	cancelTask(t, s, "T-0001")
	views := 0
	gh := r.Tools.GH
	r.Tools.GH = func(in string, args ...string) (int, string, string) {
		views++
		return gh(in, args...)
	}
	first, _, _ := r.closePR(run, "why", "")
	if again, _, _ := r.closePR(run, "why", run.PRURL); !first || again {
		t.Error("called: want true for a gh read, false for the landed PR itself")
	}
	if err := s.SetMeta(prSweptKey+"T-0001", ""); err != nil {
		t.Fatal(err)
	}
	views = 0
	r.sweepPRs()
	if views != 0 || len(f.calls) != 0 {
		t.Errorf("%d gh calls right after a failure", views)
	}
}

// An eval deletes its branch when it ends: never one that another task's run works on.
func TestEvalRefusesASharedBranch(t *testing.T) {
	r, s := testRunner(t, "")
	f := newFakePRs(r, openPRof(1, "factory/t-0001"))
	other := endedRun("T-0099", Failed, "", time.Hour)
	other.Branch = "factory/t-0001"
	putRuns(t, s, other)
	if err := r.EvalStart("T-0001", EvalFull); err == nil || !strings.Contains(err.Error(), "shared") {
		t.Errorf("err %v, calls %v", err, f.calls)
	}
}

// `task cancel` closes the PR as the runner's own close, so a re-file reopens it, and leaves a shared branch alone.
func TestCancelCloseIsTheRunnersOwn(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	putRuns(t, s, endedRun("T-0001", Failed, pr.URL, 0))
	cancelTask(t, s, "T-0001")
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	other := endedRun("T-0002", Working, "", 0)
	other.Branch = "factory/t-0001"
	putRuns(t, s, other)
	if closed, err := r.CloseTaskPR(task); closed != "" || err != nil || len(f.calls) != 0 {
		t.Fatalf("shared branch: %q %v %v", closed, err, f.calls)
	}
	other.State = Cancelled
	putRuns(t, s, other)
	if closed, err := r.CloseTaskPR(task); closed != pr.URL || err != nil {
		t.Fatalf("close: %q %v", closed, err)
	}
	if !r.closedByUs(pr.URL, f.prs[pr.URL]) {
		t.Error("the close is not recorded as the runner's own")
	}
}

// A stale recorded PR does not hide the branch's open one, and a held run whose PR was closed before the cancel ends.
func TestPRCloseStaleRecordAndHeldRun(t *testing.T) {
	r, s := testRunner(t, "")
	stale, open := openPRof(10, "factory/t-0001"), openPRof(11, "factory/t-0001")
	stale.State = "CLOSED"
	f := newFakePRs(r, stale, open)
	run := endedRun("T-0001", Cancelled, stale.URL, 0)
	putRuns(t, s, run)
	cancelTask(t, s, "T-0001")
	// a person closed the recorded PR: the branch's other PR may be theirs
	if _, closed, err := r.closePR(run, "why", ""); closed != "" || err != nil || f.prs[open.URL].State != "OPEN" {
		t.Fatalf("closed by a person: %q %v %v", closed, err, f.calls)
	}
	// a closed recorded PR of another branch does not protect this branch's PR
	f.prs[stale.URL].HeadRefName = "factory/t-0099"
	if _, closed, err := r.closePR(run, "why", ""); closed != open.URL || err != nil {
		t.Fatalf("closed PR of another branch: %q %v %v", closed, err, f.calls)
	}
	f.prs[open.URL].State = "OPEN"
	f.prs[stale.URL].HeadRefName = "factory/t-0001"
	// one the runner closed itself does not protect it either
	f.prs[stale.URL].ClosedAt = nowISO()
	if err := s.SetMeta(prClosedKey+stale.URL, fmt.Sprintf("event:transition-%d", f.transitions[stale.URL])); err != nil {
		t.Fatal(err)
	}
	if _, closed, err := r.closePR(run, "why", ""); closed != open.URL || err != nil {
		t.Fatalf("closed by the runner: %q %v %v", closed, err, f.calls)
	}
	f.prs[open.URL].State = "OPEN"
	f.prs[stale.URL].State = "MERGED"
	if _, closed, err := r.closePR(run, "why", ""); closed != open.URL || err != nil {
		t.Fatalf("stale record: %q %v %v", closed, err, f.calls)
	}
	id, err := s.AddTask("G-001", "zz-test held", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	gone := openPRof(12, "factory/"+strings.ToLower(id))
	gone.State = "CLOSED"
	held := endedRun(id, Held, gone.URL, 0)
	newFakePRs(r, gone)
	putRuns(t, s, held)
	cancelTask(t, s, id)
	r.closePR(held, "why", "")
	if x, err := s.Run(id); err != nil || x.State != Cancelled {
		t.Errorf("held run: %+v %v", x, err)
	}
}

func TestPRAdoptionRequiresCoordinationLock(t *testing.T) {
	r, s := testRunner(t, "")
	f := newFakePRs(r)
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(r.Env.StateDir(), "locks", prLock+".lock")
	if err := os.MkdirAll(lock, 0700); err != nil {
		t.Fatal(err)
	}
	run := endedRun(task.ID, Working, "", 0)
	if err := r.saveStarted(run, task); err == nil {
		t.Fatal("saved run without PR coordination lock")
	}
	if saved, err := s.Run(task.ID); err != nil || saved != nil {
		t.Fatalf("run changed: %+v %v", saved, err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("mutated PR without lock: %v", f.calls)
	}
}

func TestPRCloseRechecksTaskAfterRemoteRead(t *testing.T) {
	for _, change := range []string{"requeued", "refiled"} {
		t.Run(change, func(t *testing.T) {
			r, s := testRunner(t, "")
			pr := openPRof(1, "factory/t-0001")
			f := newFakePRs(r, pr)
			run := endedRun("T-0001", Failed, pr.URL, time.Hour)
			putRuns(t, s, run)
			setStatus(t, s, run.Task, "blocked")
			gh := r.Tools.GH
			r.Tools.GH = func(in string, args ...string) (int, string, string) {
				if args[1] == "view" {
					if change == "requeued" {
						setStatus(t, s, run.Task, "todo")
					} else {
						if _, err := s.AddTask("G-001", "zz-test again", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, run.Task); err != nil {
							t.Fatal(err)
						}
					}
				}
				return gh(in, args...)
			}
			r.sweepPRs()
			if len(f.did("close")) != 0 || f.prs[pr.URL].State != "OPEN" {
				t.Fatalf("closed after %s: %v", change, f.calls)
			}
		})
	}
}

type unreadablePRRunStore struct{ Store }

func (s unreadablePRRunStore) Run(string) (*Run, error) {
	return nil, fmt.Errorf("run storage unavailable")
}

func TestNoRunPRCloseRefusesUncertainOwnership(t *testing.T) {
	for _, mode := range []string{"lock unavailable", "run unreadable", "task requeued"} {
		t.Run(mode, func(t *testing.T) {
			r, s := testRunner(t, "")
			cancelTask(t, s, "T-0001")
			task, err := s.Task("T-0001")
			if err != nil {
				t.Fatal(err)
			}
			closes := 0
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				if args[1] == "list" {
					if mode == "task requeued" {
						setStatus(t, s, task.ID, "todo")
					}
					return 0, "https://github.com/zz-test/www/pull/9\n", ""
				}
				if args[1] == "view" {
					p := openPRof(9, "factory/t-0001")
					b, _ := json.Marshal(p)
					return 0, string(b), ""
				}
				if args[1] == "close" {
					closes++
				}
				return 0, "", ""
			}
			if mode == "lock unavailable" {
				if err := os.MkdirAll(filepath.Join(r.Env.StateDir(), "locks", prLock+".lock"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "run unreadable" {
				r.Store = unreadablePRRunStore{r.Store}
			}
			closed, err := r.CloseTaskPR(task)
			if closes != 0 || closed != "" {
				t.Fatalf("closed with %s: %q, err=%v", mode, closed, err)
			}
			if mode != "task requeued" && err == nil {
				t.Fatal("missing error")
			}
		})
	}
}

func TestForkPRIsNeverAutomaticallyClosed(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	cross := true
	pr.IsCrossRepository = &cross
	f := newFakePRs(r, pr)
	putRuns(t, s, endedRun("T-0001", Failed, pr.URL, time.Hour))
	setStatus(t, s, "T-0001", "blocked")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed fork PR: %v", f.calls)
	}
}

func TestContinuationOwnershipRequiresCompleteIdentity(t *testing.T) {
	for _, kind := range []string{"valid", "unknown fork status", "fork", "wrong repository", "wrong branch", "missing branch", "missing URL"} {
		t.Run(kind, func(t *testing.T) {
			p := openPRof(1, "factory/t-0001")
			switch kind {
			case "unknown fork status":
				p.IsCrossRepository = nil
			case "fork":
				yes := true
				p.IsCrossRepository = &yes
			case "wrong repository":
				p.URL = "https://github.com/zz-test/other/pull/1"
			case "wrong branch":
				p.HeadRefName = "factory/t-0002"
			case "missing branch":
				p.HeadRefName = ""
			case "missing URL":
				p.URL = ""
			}
			if got := ownedContinuationPR(&p, "zz-test/www", "factory/t-0001"); got != (kind == "valid") {
				t.Fatalf("ownership=%v", got)
			}
		})
	}
}

func TestLegacyCloseTimestampDoesNotAuthorizeReopen(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	pr.State = "CLOSED"
	pr.ClosedAt = nowISO()
	if err := s.SetMeta(prClosedKey+pr.URL, pr.ClosedAt); err != nil {
		t.Fatal(err)
	}
	if r.closedByUs(pr.URL, &pr) {
		t.Fatal("legacy local timestamp authorized reopen")
	}
	if err := s.SetMeta(prClosedKey+pr.URL, "github:"+pr.ClosedAt); err != nil {
		t.Fatal(err)
	}
	if r.closedByUs(pr.URL, &pr) {
		t.Fatal("timestamp without event authorized reopen")
	}
}

func fakeTransitionJSON(state string, count int) string {
	nodes := "[]"
	if count > 0 {
		kind := "ClosedEvent"
		if state == "OPEN" {
			kind = "ReopenedEvent"
		}
		nodes = fmt.Sprintf(`[{"__typename":%q,"id":"transition-%d"}]`, kind, count)
	}
	return fmt.Sprintf(`{"data":{"repository":{"pullRequest":{"state":%q,"timelineItems":{"filteredCount":%d,"nodes":%s}}}}}`, state, count, nodes)
}

func TestLaterClosureEventPreventsReopenAtSameTimestamp(t *testing.T) {
	r, s := testRunner(t, "")
	p := openPRof(1, "factory/t-0001")
	p.State = "CLOSED"
	p.ClosedAt = nowISO()
	f := newFakePRs(r, p)
	if err := s.SetMeta(prClosedKey+p.URL, "event:transition-1"); err != nil {
		t.Fatal(err)
	}
	if !r.closedByUs(p.URL, &p) {
		t.Fatal("own event not recognized")
	}
	f.transitions[p.URL] = 3 // human reopen+close, with the same timestamp
	if r.closedByUs(p.URL, &p) {
		t.Fatal("later human event authorized reopening")
	}
}

func TestInterveningCloseCycleDoesNotGrantReopenPermission(t *testing.T) {
	r, s := testRunner(t, "")
	p := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, p)
	putRuns(t, s, endedRun("T-0001", Failed, p.URL, time.Hour))
	setStatus(t, s, "T-0001", "blocked")
	gh := r.Tools.GH
	r.Tools.GH = func(in string, args ...string) (int, string, string) {
		rc, out, err := gh(in, args...)
		if args[0] == "pr" && args[1] == "close" {
			f.transitions[p.URL] += 2
		}
		return rc, out, err
	}
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatal("closure not exercised")
	}
	if got := s.Meta(prClosedKey + p.URL); got != "" {
		t.Fatalf("intervening close recorded as own: %s", got)
	}
}

func TestUnreadableCloseIdentityDefersAdoption(t *testing.T) {
	r, s := testRunner(t, "")
	p := openPRof(1, "factory/t-0001")
	p.State = "CLOSED"
	f := newFakePRs(r, p)
	if err := s.SetMeta(prClosedKey+p.URL, "event:transition-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.TaskPR("T-0001", p.URL, ""); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	gh := r.Tools.GH
	r.Tools.GH = func(in string, args ...string) (int, string, string) {
		if args[0] == "api" {
			return 1, "", "temporarily unavailable"
		}
		return gh(in, args...)
	}
	if err := r.adoptPR(&Run{Task: task.ID, Repo: task.GHRepo, Branch: "factory/t-0001"}, task); err == nil {
		t.Fatal("unreadable identity accepted")
	}
	got, err := s.Task(task.ID)
	if err != nil || got.PRURL != p.URL || len(f.calls) != 0 {
		t.Fatalf("adoption changed task or PR: %+v %v %v", got, err, f.calls)
	}
}

type failedTaskPRStore struct{ Store }

func (s failedTaskPRStore) TaskPR(string, string, string) error {
	return fmt.Errorf("task PR write unavailable")
}

func TestPRAdoptionDoesNotStartAfterTaskWriteFailure(t *testing.T) {
	r, s := testRunner(t, "")
	p := openPRof(1, "factory/t-0001")
	newFakePRs(r, p)
	if err := s.TaskPR("T-0001", p.URL, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(prClosedKey+p.URL, "event:previous"); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	r.Store = failedTaskPRStore{r.Store}
	run := endedRun(task.ID, Working, "", 0)
	if err := r.saveStarted(run, task); err == nil {
		t.Fatal("started without persisting PR adoption")
	}
	if got, err := s.Run(task.ID); err != nil || got != nil {
		t.Fatalf("run persisted: %+v %v", got, err)
	}
	if run.PRURL != "" {
		t.Fatalf("in-memory adoption advanced on failed write: %s", run.PRURL)
	}
}

func TestContinuedPRTitleRespectsPublicTextGuard(t *testing.T) {
	r, s := testRunner(t, "")
	p := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, p)
	putRuns(t, s, endedRun("T-0001", Failed, p.URL, time.Hour))
	id, err := s.AddTask("G-001", "private-fixture-term", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	terms := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(terms, []byte("private-fixture-term\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFactoryCfg("public_text_repos", "zz-test/www"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFactoryCfg("scrub_terms_file", terms); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task(id)
	if err != nil {
		t.Fatal(err)
	}
	run := endedRun(id, Working, "", 0)
	run.Branch = "factory/t-0001"
	run.Continues = "t-0001"
	if err := r.saveStarted(run, task); err == nil || !strings.Contains(err.Error(), "public text") && !strings.Contains(err.Error(), "text refused") {
		t.Fatalf("expected text refusal, got %v", err)
	}
	if len(f.did("edit")) != 0 {
		t.Fatalf("published private title: %v", f.calls)
	}
	if got, err := s.Run(id); err != nil || got != nil {
		t.Fatalf("started after text refusal: %+v %v", got, err)
	}
}

// A run that failed on a spec defect keeps its PR for spec_defect_grace, so the planner can repair the proof and retry the
// task in place; other failures still close after prDropGrace, and grace 0 restores that for spec defects too.
func TestPRSweepSpecDefectGrace(t *testing.T) {
	const defect = "gate blocked 3 times; spec defect: criterion 2 exited 2 on head and base"
	for _, c := range []struct {
		name, reason, grace string
		ago                 time.Duration
		closed              bool
	}{
		{"spec defect within the grace", defect, "", time.Hour, false},
		{"spec defect past the grace", defect, "", 73 * time.Hour, true},
		{"spec defect, grace 0", defect, "0", time.Hour, true},
		{"spec defect, grace off", defect, "off", time.Hour, true},
		{"spec defect, short grace", defect, "2", 3 * time.Hour, true},
		{"budget", "budget: $5.20 spent", "", time.Hour, true},
		{"judge", "judge REJECT 2 rounds", "", time.Hour, true},
		{"budget inside the drop grace", "budget: $5.20 spent", "", 10 * time.Minute, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s := testRunner(t, "")
			if c.grace != "" {
				if err := s.SetCfg("spec_defect_grace", c.grace); err != nil {
					t.Fatal(err)
				}
			}
			pr := openPRof(1, "factory/t-0001")
			f := newFakePRs(r, pr)
			run := endedRun("T-0001", Failed, pr.URL, c.ago)
			run.FailReason = c.reason
			if strings.Contains(c.reason, specDefect) {
				run.SpecDefect, run.FailKind = "spec defect: criterion 2: exit 2", reasonSpecDefect
			}
			putRuns(t, s, run)
			setStatus(t, s, "T-0001", "blocked")
			r.sweepPRs()
			if got := len(f.did("close")) == 1; got != c.closed {
				t.Fatalf("closed %v, want %v: %v", got, c.closed, f.calls)
			}
		})
	}
}

// A retried spec-defect task is not failed any more: its PR stays open however long ago the old run ended.
func TestPRSweepSpecDefectRetriedStaysOpen(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Failed, pr.URL, 100*time.Hour)
	run.FailReason = "gate blocked 3 times; spec defect: criterion 1 exited 127"
	run.SpecDefect, run.FailKind = "spec defect: criterion 1: exit 127", reasonSpecDefect
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "todo")
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("closed a retried task's PR: %v", f.calls)
	}
}

// The planner wake names the tasks whose failure is a spec defect.
func TestPlannerWakeNamesSpecDefect(t *testing.T) {
	r, s := testRunner(t, "")
	bad := endedRun("T-0001", Failed, "", time.Hour)
	bad.FailReason = "gate blocked 3 times; spec defect: criterion 2 exited 2"
	bad.SpecDefect, bad.FailKind = "spec defect: criterion 2: exit 2", reasonSpecDefect
	forged := endedRun("T-0003", Failed, "", time.Hour) // the words and a stale classification, saved before the kind existed
	forged.FailReason = "gate blocked 3 times: spec defect: printed by the proof"
	forged.SpecDefect = "spec defect: criterion 1: exit 2"
	putRuns(t, s, bad, endedRun("T-0002", Failed, "", time.Hour), forged)
	got := r.specDefectRefs([]PlannerWork{{Kind: "task.failed", Ref: "T-0001"}, {Kind: "task.failed", Ref: "T-0002"},
		{Kind: "task.failed", Ref: "T-0003"},
		{Kind: "run.held", Ref: "T-0001"}, {Kind: "task.failed", Ref: "T-0001"}})
	if !slices.Equal(got, []string{"T-0001"}) {
		t.Fatalf("spec defect refs %v", got)
	}
}

// A spec defect the gate saw on an older head is not the failure's kind: fail clears it, so the sweep and the planner
// wake do not treat the run as a spec defect even when its gate-blocked reason quotes the words.
func TestPRSweepSpecDefectStaleHeadIsNotKept(t *testing.T) {
	r, s := testRunner(t, "")
	r.Tools.Git = func(string, ...string) (int, string, string) { return 0, strings.Repeat("b", 40), "" }
	run := &Run{Task: "T-0001", Worktree: t.TempDir(), SpecDefect: "spec defect: criterion 2: exit 2",
		SpecDefectHead: strings.Repeat("a", 40)}
	r.fail(run, "gate blocked 3 times in round 1: spec defect: criterion 2: exit 2")
	if specDefectFail(run) {
		t.Fatalf("stale classification kept: %+v", run)
	}
	if got, _ := s.Run("T-0001"); got == nil || got.SpecDefect != "" {
		t.Fatalf("saved run %+v", got)
	}
}

// fail records the spec-defect kind when the classification holds on the current head, and the sweep keeps that PR.
func TestPRSweepSpecDefectKindFromFail(t *testing.T) {
	r, s := testRunner(t, "")
	head := strings.Repeat("a", 40)
	r.Tools.Git = func(string, ...string) (int, string, string) { return 0, head, "" }
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Working, pr.URL, 0)
	run.Worktree, run.SpecDefect, run.SpecDefectHead = t.TempDir(), "spec defect: criterion 2: exit 2", head
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "in_progress")
	r.fail(run, "gate blocked 3 times in round 1: spec defect: criterion 2: exit 2")
	if !specDefectFail(run) {
		t.Fatalf("kind not recorded: %+v", run)
	}
	saved, _ := s.Run("T-0001")
	saved.Ended = time.Now().Add(-time.Hour).Format(time.RFC3339)
	putRuns(t, s, saved)
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed a spec-defect PR within the grace: %v", f.calls)
	}
}

// draftBlocked is a failed run whose merge was blocked by a draft PR (a deliberate release hold), ended ago, on a
// blocked task: the sweep closes its PR after prDropGrace unless an ask on the task holds it.
func draftBlocked(t *testing.T, ago time.Duration) (*Runner, *SQLite, *fakePRs, *bytes.Buffer) {
	t.Helper()
	r, s := testRunner(t, "")
	out := &bytes.Buffer{}
	r.Out = out
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Failed, pr.URL, ago)
	run.FailReason = "merge blocked: the PR is a draft"
	if heldForOwner(run) {
		t.Fatal("a draft block is held for the owner: the test reads nothing")
	}
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "blocked")
	return r, s, f, out
}

// addRefile files task as a blocked re-file of origin.
func addRefile(t *testing.T, s *SQLite, task, origin string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES(?,'G-001','zz-test re-file','spec','1. x - cmd:true => 0','blocked')`, task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO hm_refile(task, refile_of) VALUES(?,?)`, task, origin); err != nil {
		t.Fatal(err)
	}
}

func addTaskAsk(t *testing.T, s *SQLite, task string) int64 {
	t.Helper()
	id, _, err := s.AddAsk(Ask{Task: task, Question: "hold the draft until the release?", AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// An open ask on the task keeps the PR of its failed run open, however long ago the run ended, and the sweep says so.
func TestSweepPRsKeepsPRWithOpenAsk(t *testing.T) {
	r, s, f, out := draftBlocked(t, 3*time.Hour)
	id := addTaskAsk(t, s, "T-0001")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed a PR its open ask holds: %v", f.calls)
	}
	want := fmt.Sprintf("T-0001: kept its PR: open ask #%d on T-0001 holds it from the failed-run sweep\n", id)
	if out.String() != want {
		t.Fatalf("log %q, want %q", out.String(), want)
	}
	// an ask on a failed re-file that shares the PR holds it too, and the line names the task of the ask
	r4, s4, f4, out4 := draftBlocked(t, 3*time.Hour)
	shared := endedRun("T-0002", Failed, "https://github.com/zz-test/www/pull/1", 3*time.Hour)
	shared.Branch = "factory/t-0001"
	putRuns(t, s4, shared)
	addRefile(t, s4, "T-0002", "T-0001")
	held := addTaskAsk(t, s4, "T-0001")
	r4.sweepPRs()
	if len(f4.did("close")) != 0 {
		t.Fatalf("closed a shared PR its origin's open ask holds: %v", f4.calls)
	}
	if !strings.Contains(out4.String(), fmt.Sprintf("T-0002: kept its PR: open ask #%d on T-0001 holds it", held)) {
		t.Fatalf("log %q", out4.String())
	}
	// an ask on another task holds nothing, nor does an ask on a failed re-file of the task with its own PR
	r3, s3, f3, _ := draftBlocked(t, 3*time.Hour)
	refile := endedRun("T-0002", Failed, "", 3*time.Hour)
	putRuns(t, s3, refile)
	addRefile(t, s3, "T-0002", "T-0001")
	addTaskAsk(t, s3, "T-0002")
	r3.sweepPRs()
	if len(f3.did("close")) != 1 {
		t.Fatalf("a re-file's ask kept the origin's PR: %v", f3.calls)
	}
	r2, s2, f2, _ := draftBlocked(t, 3*time.Hour)
	addTaskAsk(t, s2, "T-0002")
	r2.sweepPRs()
	if len(f2.did("close")) != 1 {
		t.Fatalf("another task's ask kept the PR: %v", f2.calls)
	}
}

// Once the ask is answered or withdrawn the drop grace applies again, counted from when it closed.
func TestSweepPRsGraceAfterAskClosed(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		ago    time.Duration
		closed bool
	}{
		{"answered 5 minutes ago", "answered", 5 * time.Minute, false},
		{"withdrawn 5 minutes ago", "withdrawn", 5 * time.Minute, false},
		{"answered over 30 minutes ago", "answered", prDropGrace + 5*time.Minute, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s, f, out := draftBlocked(t, 3*time.Hour)
			id := addTaskAsk(t, s, "T-0001")
			at := time.Now().Add(-c.ago).Format(time.RFC3339)
			if _, err := s.db.Exec(`UPDATE hm_asks SET status=?, answer='ok', answered=? WHERE id=?`, c.status, at, id); err != nil {
				t.Fatal(err)
			}
			r.sweepPRs()
			if got := len(f.did("close")) == 1; got != c.closed {
				t.Fatalf("closed %v, want %v: %v", got, c.closed, f.calls)
			}
			if strings.Contains(out.String(), "open ask") {
				t.Fatalf("a closed ask logged as open: %q", out.String())
			}
		})
	}
}

// The last ask to close is the latest instant, whatever offset its time was written in: text order would pick the
// older close here and drop the PR early.
func TestSweepPRsGraceAfterAskClosedComparesInstants(t *testing.T) {
	r, s, f, _ := draftBlocked(t, 3*time.Hour)
	older := time.Now().Add(-time.Hour).In(time.FixedZone("", -7*3600)).Format(time.RFC3339)
	newer := time.Now().Add(-5 * time.Minute).In(time.FixedZone("", -8*3600)).Format(time.RFC3339)
	if older <= newer {
		t.Fatalf("setup: %s does not sort after %s", older, newer)
	}
	for _, at := range []string{older, newer} {
		id := addTaskAsk(t, s, "T-0001")
		if _, err := s.db.Exec(`UPDATE hm_asks SET status='answered', answer='ok', answered=? WHERE id=?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("closed inside the grace of the latest ask close: %v", f.calls)
	}
}

// Without an ask the failed draft-blocked run's PR closes after prDropGrace, as before.
func TestSweepPRsClosesWithoutAsk(t *testing.T) {
	r, _, f, _ := draftBlocked(t, 3*time.Hour)
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatalf("did not close the failed run's PR: %v", f.calls)
	}
}

// A re-file that shares its origin's PR, recorded on its task row rather than its run, is held by the origin's open
// ask, and once that ask is answered the grace counts from the answer for the re-file too.
func TestSweepPRsSharedPRAskGrace(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		ago    time.Duration
		closed bool
	}{
		{"open", "open", 0, false},
		{"answered 5 minutes ago", "answered", 5 * time.Minute, false},
		{"answered over 30 minutes ago", "answered", prDropGrace + 5*time.Minute, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s, f, _ := draftBlocked(t, 3*time.Hour)
			refile := endedRun("T-0002", Failed, "", 3*time.Hour)
			refile.Branch = "factory/t-0001"
			putRuns(t, s, refile)
			addRefile(t, s, "T-0002", "T-0001")
			if _, err := s.db.Exec(`UPDATE tasks SET pr_url=? WHERE id='T-0002'`, "https://github.com/zz-test/www/pull/1"); err != nil {
				t.Fatal(err)
			}
			id := addTaskAsk(t, s, "T-0001")
			if c.status != "open" {
				at := time.Now().Add(-c.ago).Format(time.RFC3339)
				if _, err := s.db.Exec(`UPDATE hm_asks SET status=?, answer='ok', answered=? WHERE id=?`, c.status, at, id); err != nil {
					t.Fatal(err)
				}
			}
			r.sweepPRs()
			if got := len(f.did("close")) > 0; got != c.closed {
				t.Fatalf("closed %v, want %v: %v", got, c.closed, f.calls)
			}
		})
	}
}

// A re-file on its origin's branch with no PR url recorded anywhere is held by the origin's open ask: closePR records
// the PR it finds by branch on the task and re-reads the sweep before closing. An open ask on a cancelled task holds no
// PR it shares.
func TestSweepPRsBranchShareAndCancelledAsk(t *testing.T) {
	r, s, f, _ := draftBlocked(t, 3*time.Hour)
	refile := endedRun("T-0002", Failed, "", 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	addTaskAsk(t, s, "T-0001")
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("a re-file found the held PR by branch and closed it: %v", f.calls)
	}

	r2, s2, f2, out2 := draftBlocked(t, 3*time.Hour)
	cancelled := endedRun("T-0002", Failed, "https://github.com/zz-test/www/pull/1", 3*time.Hour)
	cancelled.Branch = "factory/t-0001"
	putRuns(t, s2, cancelled)
	addRefile(t, s2, "T-0002", "T-0001")
	setStatus(t, s2, "T-0002", "cancelled")
	addTaskAsk(t, s2, "T-0002")
	r2.sweepPRs()
	if len(f2.did("close")) == 0 {
		t.Fatalf("a cancelled task's ask held the shared PR: %v", f2.calls)
	}
	if strings.Contains(out2.String(), "kept its PR") {
		t.Fatalf("logged a hold by a cancelled task's ask: %q", out2.String())
	}
}

// closePR, finding the task's recorded PR stale, closes the branch's open PR instead only when no open ask holds that
// one: a re-file whose ask holds the branch's PR keeps it from its origin's sweep too.
func TestSweepPRsHoldsBranchPRFoundForStaleURL(t *testing.T) {
	r, s := testRunner(t, "")
	stale := openPRof(1, "factory/elsewhere")
	live := openPRof(2, "factory/t-0001")
	f := newFakePRs(r, stale, live)
	origin := endedRun("T-0001", Failed, stale.URL, 3*time.Hour)
	putRuns(t, s, origin)
	setStatus(t, s, "T-0001", "blocked")
	refile := endedRun("T-0002", Failed, live.URL, 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	addTaskAsk(t, s, "T-0002")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed the branch's PR its re-file's open ask holds: %v", f.calls)
	}
	if len(f.calls) != 0 {
		t.Fatalf("acted on a held branch PR: %v", f.calls)
	}
}

// A re-file on its origin's branch that failed before recording the PR it shares holds that PR with its own ask.
func TestSweepPRsUnrecordedRefileAskHoldsBranchPR(t *testing.T) {
	r, s, f, out := draftBlocked(t, 3*time.Hour)
	refile := endedRun("T-0002", Failed, "", 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	id := addTaskAsk(t, s, "T-0002")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed the PR a re-file's ask holds on the shared branch: %v", f.calls)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("T-0001: kept its PR: open ask #%d on T-0002", id)) {
		t.Fatalf("log %q", out.String())
	}
}

// A PR closePR finds by branch keeps the grace of an ask on its own task that closed a minute ago.
func TestSweepPRsBranchPRFoundKeepsAskGrace(t *testing.T) {
	for _, c := range []struct {
		name   string
		ago    time.Duration
		spec   bool
		closed bool
	}{
		{"answered a minute ago", time.Minute, false, false},
		{"answered over 30 minutes ago", prDropGrace + 5*time.Minute, false, true},
		{"spec defect answered an hour ago", time.Hour, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s := testRunner(t, "")
			stale := openPRof(1, "factory/elsewhere")
			live := openPRof(2, "factory/t-0001")
			f := newFakePRs(r, stale, live)
			origin := endedRun("T-0001", Failed, stale.URL, 3*time.Hour)
			putRuns(t, s, origin)
			setStatus(t, s, "T-0001", "blocked")
			owner := endedRun("T-0003", Failed, live.URL, 3*time.Hour)
			owner.Branch = "factory/t-0003"
			if c.spec {
				owner.FailKind = reasonSpecDefect
			}
			putRuns(t, s, owner)
			setStatus(t, s, "T-0003", "blocked")
			id := addTaskAsk(t, s, "T-0003")
			at := time.Now().Add(-c.ago).Format(time.RFC3339)
			if _, err := s.db.Exec(`UPDATE hm_asks SET status='answered', answer='ok', answered=? WHERE id=?`, at, id); err != nil {
				t.Fatal(err)
			}
			r.sweepPRs()
			closedLive := false
			for _, call := range f.did("close") {
				if strings.Contains(call, live.URL) {
					closedLive = true
				}
			}
			if closedLive != c.closed {
				t.Fatalf("closed %s %v, want %v: %v", live.URL, closedLive, c.closed, f.calls)
			}
		})
	}
}

// An open ask on a merged task that once used the branch holds no PR: its work is done.
func TestSweepPRsMergedTaskAskHoldsNoBranchPR(t *testing.T) {
	r, s, f, out := draftBlocked(t, 3*time.Hour)
	done := endedRun("T-0005", Merged, "", 3*time.Hour)
	done.Branch = "factory/t-0001"
	putRuns(t, s, done)
	addTaskAsk(t, s, "T-0005")
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatalf("a merged task's ask held the branch's PR: %v", f.calls)
	}
	if strings.Contains(out.String(), "kept its PR") {
		t.Fatalf("log %q", out.String())
	}
}

// An origin that failed on a spec defect keeps the PR its re-file shares for its own grace after its ask closes, and
// the sweep asks gh nothing about it.
func TestSweepPRsSharedPRKeepsHolderGrace(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	origin := endedRun("T-0001", Failed, pr.URL, 3*time.Hour)
	origin.FailKind = reasonSpecDefect
	putRuns(t, s, origin)
	setStatus(t, s, "T-0001", "blocked")
	refile := endedRun("T-0002", Failed, pr.URL, 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	id := addTaskAsk(t, s, "T-0001")
	at := time.Now().Add(-time.Hour).Format(time.RFC3339)
	if _, err := s.db.Exec(`UPDATE hm_asks SET status='answered', answer='ok', answered=? WHERE id=?`, at, id); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("acted on a PR its spec-defect origin still holds: %v", f.calls)
	}
}
