package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stopCalls records the git pushes and hc kills of a runner in order, so a test can see the branch pushed before the
// session is stopped. hc lists the agent as live while alive is true. The public-text check before the push passes
// (TestStopPushRunsPublicTextGuard runs the real one).
func stopCalls(t *testing.T, r *Runner, agent string, alive *bool) *[]string {
	check := stopPushCheck
	stopPushCheck = func(_ *Runner, run *Run) (string, string, bool, string) { return run.Worktree, stubOID, true, "" }
	t.Cleanup(func() { stopPushCheck = check })
	var calls []string
	git, hc, gh := r.Tools.Git, r.Tools.HC, r.Tools.GH
	r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			return 0, `{"state":"OPEN"}`, "" // the branch's PR is open: the stop pushes its branch
		}
		return gh(dir, args...)
	}
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "push" {
			calls = append(calls, "push "+strings.Join(args[1:], " "))
			return 0, "", ""
		}
		return git(repo, args...)
	}
	r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "kill", "send", "run", "new", "resume":
			calls = append(calls, args[0]+" "+args[1])
		case "ls":
			if *alive {
				return 0, `{"terminals": [{"name": "` + agent + `", "state": "live", "status": "working"}]}`, ""
			}
		}
		return hc(args...)
	}
	return &calls
}

// stubOID is the commit stopCalls' public-text check passes.
var stubOID = strings.Repeat("c", 40)

func liveList(agent string) []Terminal {
	return []Terminal{{Name: agent, State: "live", Status: "working"}}
}

// A run whose task spend across attempts passes task_budget_usd mid-run: branch pushed, session stopped, run FAIL budget.
func TestMidRunBudgetStop(t *testing.T) {
	r, s, run := spentBeforeRetry(t) // an earlier attempt's session already cost more than $1
	before := SessionCosts(r.Env.UserHome, []string{"previous"})["previous"]
	// the cap sits above the earlier attempt's spend: this attempt starts under it
	if err := s.SetCfg("task_budget_usd", fmt.Sprintf("%.2f", before+1)); err != nil {
		t.Fatal(err)
	}
	// the earlier spend is past the budget warnings, which would send to the session (budget_guard_test.go)
	if err := s.SetCfg("budget_warn_pct", "off"); err != nil {
		t.Fatal(err)
	}
	run.Agent, run.Worktree, run.Branch, run.Round = "zz-test-agent", t.TempDir(), "factory/t-0001", 1
	run.RoundStart = time.Now().Format(time.RFC3339)
	putRuns(t, s, run)
	alive := true
	calls := stopCalls(t, r, run.Agent, &alive)

	if st, err := r.Advance(run.Task, liveList(run.Agent), true); err != nil || st != Working || len(*calls) != 0 {
		t.Fatalf("under the cap: %s %v %v", st, err, *calls)
	}
	// this attempt's session spends: the task's sum crosses the cap while the run is working
	if err := s.AddSession(Session{SID: "current", Task: run.Task, Role: "task", Agent: run.Agent,
		Started: time.Now().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture")
	if err := os.WriteFile(filepath.Join(dir, "current.jsonl"), []byte(`{"type":"assistant","timestamp":"2026-12-07T10:00:00Z","requestId":"r2","message":{"id":"m2","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"output_tokens":1000000}}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := r.Advance(run.Task, liveList(run.Agent), true)
	if err != nil || st != Failed {
		t.Fatalf("over the cap: %s %v", st, err)
	}
	got, _ := s.Run(run.Task)
	if got.State != Failed || !strings.HasPrefix(got.FailReason, "budget: ") ||
		!strings.Contains(got.FailReason, "over task_budget_usd") {
		t.Fatalf("run: %s %q", got.State, got.FailReason)
	}
	if len(*calls) < 2 || (*calls)[0] != "push -q origin "+stubOID+":refs/heads/factory/t-0001" || (*calls)[1] != "kill zz-test-agent" {
		t.Fatalf("want the push, then the kill: %v", *calls)
	}
}

// T-2223: the runner made no pass for 13 hours while the run was in working; when it came back it resumed the lost
// session, then sent the limit message and waited a new grace, so the run failed at 814 minutes instead of at the limit
// plus the grace. Now the deadline is fixed: the run fails at the limit plus the grace, branch pushed first, and a run
// found past it is failed without being resumed.
func TestWorkingLimitT2223(t *testing.T) {
	r, s := testRunner(t, "") // the default limit: 120 minutes
	now := time.Now()
	limit := 120*time.Minute + workGrace
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
		Resumes: 1, Worktree: t.TempDir(), Branch: "factory/t-0001",
		RoundStart: now.Add(-limit + 2*time.Minute).Format(time.RFC3339)}
	putRuns(t, s, run)
	alive := true
	calls := stopCalls(t, r, run.Agent, &alive)

	// just inside the deadline: the one message, no stop
	if st, err := r.Advance(run.Task, liveList(run.Agent), true); err != nil || st != Working {
		t.Fatalf("inside the deadline: %s %v %v", st, err, *calls)
	}
	if len(*calls) != 1 || (*calls)[0] != "send zz-test-agent" {
		t.Fatalf("want the limit message: %v", *calls)
	}
	// a relaunched session (reconcile clears LongResumed) gets no new grace
	got, _ := s.Run(run.Task)
	got.LongResumed = ""
	got.RoundStart = now.Add(-limit).Format(time.RFC3339)
	putRuns(t, s, got)
	*calls = nil
	if st, err := r.Advance(run.Task, liveList(run.Agent), true); err != nil || st != Failed {
		t.Fatalf("at the deadline: %s %v %v", st, err, *calls)
	}
	got, _ = s.Run(run.Task)
	if !strings.HasPrefix(got.FailReason, "timed out: 150 minutes in working") {
		t.Fatalf("reason: %q", got.FailReason)
	}
	if len(*calls) < 2 || (*calls)[0] != "push -q origin "+stubOID+":refs/heads/factory/t-0001" || (*calls)[1] != "kill zz-test-agent" {
		t.Fatalf("want the push, then the kill: %v", *calls)
	}

	// the T-2223 shape: 783 minutes in working, the session lost while the runner was down. The run fails at once: no
	// resume of the lost session, no message, no new grace.
	run.RoundStart, run.State, run.LongPct, run.LongResumed = now.Add(-783*time.Minute).Format(time.RFC3339), Working, 0, ""
	run.FailReason, run.Outcome = "", ""
	putRuns(t, s, run)
	alive, *calls = false, nil
	if st, err := r.Advance(run.Task, nil, true); err != nil || st != Failed {
		t.Fatalf("T-2223 shape: %s %v %v", st, err, *calls)
	}
	got, _ = s.Run(run.Task)
	if !strings.HasPrefix(got.FailReason, "timed out: 783 minutes in working") || got.Resumes != 1 {
		t.Fatalf("run: %q resumes %d", got.FailReason, got.Resumes)
	}
	if len(*calls) == 0 || (*calls)[0] != "push -q origin "+stubOID+":refs/heads/factory/t-0001" {
		t.Fatalf("want the push first: %v", *calls)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "send") || strings.HasPrefix(c, "run") || strings.HasPrefix(c, "new") {
			t.Fatalf("resumed or messaged a run past its deadline: %v", *calls)
		}
	}
}

func TestRunMaxWorkingDefaultIs120(t *testing.T) {
	_, s := testRunner(t, "")
	if got := s.Cfg("run_max_working_min"); got != "120" {
		t.Fatalf("run_max_working_min default %q, want 120", got)
	}
}

// A worker that disconnects after the one limit message moves the deadline: the run fails workGrace after the outage,
// not at the round start plus the limit plus the grace. A branch on a disconnected worker or of an eval run is not pushed.
func TestRunMaxWorkingOutageAfterMessage(t *testing.T) {
	r, s := testRunner(t, "")
	now := time.Now()
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
		Machine: "m1", Worktree: t.TempDir(), Branch: "factory/t-0001", LongPct: 100,
		LongResumed: now.Add(-20 * time.Minute).Format(time.RFC3339),
		RoundStart:  now.Add(-140 * time.Minute).Format(time.RFC3339)}
	putRuns(t, s, run)
	check := stopPushCheck
	stopPushCheck = func(_ *Runner, run *Run) (string, string, bool, string) { return run.Worktree, stubOID, true, "" }
	t.Cleanup(func() { stopPushCheck = check })
	down := true
	var calls []string
	git, hc := r.Tools.Git, r.Tools.HC
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, `{"state":"OPEN"}`, "" }
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "push" {
			calls = append(calls, "push")
			return 0, "", ""
		}
		return git(repo, args...)
	}
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "ls" {
			state := "connected"
			if down {
				state = "disconnected"
			}
			return 0, `{"machines": [{"name": "m1", "state": "` + state + `"}]}`, ""
		}
		return hc(args...)
	}
	if r.workingLimit(run, now) || run.LongOutage == "" {
		t.Fatalf("an outage after the message is recorded: %q", run.LongOutage)
	}
	down = false
	// 160 minutes: past the round start plus the limit plus the grace (150), inside the outage plus the grace (170)
	if r.workingLimit(run, now.Add(20*time.Minute)) || run.State != Working {
		t.Fatalf("failed inside the grace after the outage: %s %q", run.State, run.FailReason)
	}
	if !r.workingLimit(run, now.Add(31*time.Minute)) || run.State != Failed || calls[0] != "push" {
		t.Fatalf("past the outage plus the grace: %s %q %v", run.State, run.FailReason, calls)
	}

	calls, down = nil, true
	r.pushRunBranch(run)
	down = false
	run.Eval = true
	r.pushRunBranch(run)
	if len(calls) != 0 {
		t.Fatalf("pushed to a disconnected worker or an eval branch: %v", calls)
	}
}

// A run whose PR was merged or closed by hand is left to reconcile: no time-out and no push that would bring back a
// deleted branch. A budget stop past working fails the run without pushing onto the PR the gate and the judge read.
func TestStopSkipsSettledPRAndPastWorking(t *testing.T) {
	r, _ := testRunner(t, "")
	now := time.Now()
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
		Worktree: t.TempDir(), Branch: "factory/t-0001", PRURL: "https://github.com/o/r/pull/1",
		RoundStart: now.Add(-200 * time.Minute).Format(time.RFC3339)}
	alive := true
	calls := stopCalls(t, r, run.Agent, &alive)
	prState := "MERGED"
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, `{"state":"` + prState + `"}`, "" }
	if r.workingExpired(run, now) || run.State != Working || len(*calls) != 0 {
		t.Fatalf("timed out a merged PR's run: %s %v", run.State, *calls)
	}
	prState = "CLOSED"
	r.pushRunBranch(run)
	if len(*calls) != 0 {
		t.Fatalf("pushed the branch of a closed PR: %v", *calls)
	}
	// a PR state gh cannot read does not hold the stop: the read error is logged, the branch is not pushed (the PR
	// may be merged with its branch deleted) and the run fails as timed out
	ghErr := true
	gh := r.Tools.GH
	r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if ghErr {
			return 1, "", "HTTP 502"
		}
		return gh(dir, args...)
	}
	var out strings.Builder
	r.Out = &out
	_, _, deadline, _ := r.workDeadline(run)
	if !r.workingExpired(run, deadline.Add(3*time.Hour)) || run.State != Failed || len(*calls) == 0 ||
		strings.HasPrefix((*calls)[0], "push") || !strings.HasPrefix(run.FailReason, "timed out: ") {
		t.Fatalf("an unreadable PR past the deadline: %s %q %v", run.State, run.FailReason, *calls)
	}
	if !strings.Contains(out.String(), "cannot be read") {
		t.Fatalf("the read error is not logged: %q", out.String())
	}
	run.State, run.FailReason, *calls = Working, "", nil
	ghErr, prState = false, "OPEN"
	if !r.workingExpired(run, now) || run.State != Failed || len(*calls) == 0 || !strings.HasPrefix((*calls)[0], "push") {
		t.Fatalf("an open PR's run past its deadline: %s %v", run.State, *calls)
	}

	// an unrecorded PR at the head, merged by hand: reconcile cannot settle it, so the run still times out, but its
	// deleted branch is not pushed back; when gh cannot list its PRs the branch is pushed
	run.PRURL, run.State, run.FailReason = "", Working, ""
	*calls = nil
	listRC, listOut := 0, "MERGED "+strings.Repeat("a", 40)
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "list" {
			return listRC, listOut, ""
		}
		return 1, "", "no"
	}
	if !r.workingExpired(run, now) || run.State != Failed || len(*calls) == 0 || strings.HasPrefix((*calls)[0], "push") {
		t.Fatalf("an unrecorded merged PR's run: %s %v", run.State, *calls)
	}
	listRC, listOut, *calls = 1, "", nil
	r.pushRunBranch(run)
	if len(*calls) != 0 {
		t.Fatalf("pushed while gh could not list the branch's PRs: %v", *calls)
	}

	r2, s2, run2 := spentBeforeRetry(t)
	if err := s2.SetCfg("task_budget_usd", "0.01"); err != nil {
		t.Fatal(err)
	}
	run2.Agent, run2.Worktree, run2.Branch, run2.State = "zz-test-agent", t.TempDir(), "factory/t-0001", Judged
	calls2 := stopCalls(t, r2, run2.Agent, &alive)
	if !r2.overBudget(run2) || run2.State != Failed {
		t.Fatalf("budget past working: %s", run2.State)
	}
	for _, c := range *calls2 {
		if strings.HasPrefix(c, "push") {
			t.Fatalf("pushed a run past working: %v", *calls2)
		}
	}
}

// The stop's push runs with hooks off, over commits no gate passed: the public-text guard runs first, and a commit it
// does not pass stays unpushed.
func TestStopPushRunsPublicTextGuard(t *testing.T) {
	for _, c := range []struct {
		content string
		push    bool
	}{{"id " + ptKey, false}, {"clean", true}} {
		r, wt := publicTextCase(t, "", "cfg.txt", c.content)
		var pushes []string
		git := r.Tools.Git
		r.Tools.Git = func(repo string, args ...string) (int, string, string) {
			if args[0] == "push" {
				pushes = append(pushes, strings.Join(args, " "))
				return 0, "", ""
			}
			return git(repo, args...)
		}
		r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" } // the branch has no PR yet
		run := &Run{Task: "T-0001", Repo: "acme/app", Base: "main", Worktree: wt, Branch: "factory/t-0001"}
		r.pushRunBranch(run)
		if (len(pushes) == 1) != c.push {
			t.Fatalf("%q: pushes %v, want push %v", c.content, pushes, c.push)
		}
	}
}

// A session that commits while the stop checks and pushes its branch: the push sends the commit the public-text guard
// read, never a later HEAD, and a HEAD that moves during the guard fails the check.
func TestStopPushSendsTheCheckedCommit(t *testing.T) {
	for _, during := range []string{"guard", "pr"} {
		r, wt := publicTextCase(t, "", "cfg.txt", "clean")
		origin := filepath.Join(t.TempDir(), "origin.git")
		mustGit(t, wt, "init", "-q", "--bare", origin)
		mustGit(t, wt, "remote", "add", "origin", origin)
		checked := mustGit(t, wt, "rev-parse", "HEAD")
		commit := func() { // an unchecked commit the guard would refuse
			if err := os.WriteFile(filepath.Join(wt, "late.txt"), []byte("id "+ptKey+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			mustGit(t, wt, "add", "-A")
			mustGit(t, wt, "commit", "-q", "-m", "late")
		}
		heads := 0
		r.Tools.Git = func(dir string, args ...string) (int, string, string) {
			if args[0] == "rev-parse" && args[len(args)-1] == "HEAD^{commit}" {
				if heads++; heads == 2 && during == "guard" {
					commit()
				}
			}
			rc, out, errs := run(time.Minute, "", "", nil, append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
			return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
		}
		r.Tools.GH = func(string, ...string) (int, string, string) { // the branch has no PR yet
			if during == "pr" {
				commit()
			}
			return 0, "", ""
		}
		run := &Run{Task: "T-0001", Repo: "acme/app", Base: "main", Worktree: wt, Branch: "factory/t-0001"}
		note := r.pushRunBranch(run)
		rc, pushed, _ := runCmd(origin, "rev-parse", "-q", "--verify", "refs/heads/factory/t-0001")
		switch during {
		case "guard":
			if !strings.Contains(note, "HEAD moved") || rc == 0 {
				t.Fatalf("HEAD moved during the guard: note %q, pushed %q", note, pushed)
			}
		case "pr":
			if note != "" || pushed != checked {
				t.Fatalf("HEAD moved after the guard: note %q, pushed %q, want the checked %s", note, pushed, checked)
			}
		}
	}
}

// A worker's clone (T-2282 item 5): its head comes to the run's mirror on the coordinator, the public-text guard reads it
// there, and the mirror pushes it before the stop. A disconnected or unreachable worker, or commits the guard does not
// pass, are not pushed, and the fail reason says why.
func TestStopPushRemoteClone(t *testing.T) {
	setup := func(t *testing.T, content string) (*Runner, *Run, string, *string) {
		r, _ := publicTextCase(t, "", "cfg.txt", "clean") // the guard's terms on the coordinator
		r.Tools.Git = func(dir string, args ...string) (int, string, string) {
			rc, out, errs := run(time.Minute, "", "", nil, append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
			return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
		}
		r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" } // the branch has no PR yet
		state := "connected"
		r.Tools.HC = func(args ...string) (int, string, string) {
			if args[0] == "ls" {
				return 0, `{"machines": [{"name": "w1", "state": "` + state + `"}], "terminals": []}`, ""
			}
			return 0, "{}", ""
		}
		m := newFakeRemote(t, r)
		root := t.TempDir()
		origin, seed, mirror := filepath.Join(root, "origin.git"), filepath.Join(root, "seed"), filepath.Join(root, "mirror")
		mustGit(t, root, "init", "-q", "--bare", "-b", "main", origin)
		mustGit(t, root, "clone", "-q", origin, seed)
		mustGit(t, seed, "commit", "-q", "--allow-empty", "-m", "base")
		mustGit(t, seed, "push", "-q", "origin", "HEAD:main")
		mustGit(t, root, "clone", "-q", origin, mirror)
		wt := filepath.Join(m.home, "wt")
		mustGit(t, root, "clone", "-q", origin, wt)
		m.put("wt/cfg.txt", content+"\n", 0o644)
		mustGit(t, wt, "add", "-A")
		mustGit(t, wt, "commit", "-q", "-m", "change")
		run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
			Repo: "acme/app", Base: "main", Machine: "w1", Mirror: mirror, Worktree: wt, Branch: "factory/t-0001",
			RoundStart: time.Now().Add(-200 * time.Minute).Format(time.RFC3339)}
		return r, run, origin, &state
	}
	branch := func(t *testing.T, origin string) string {
		rc, out, _ := runCmd(origin, "rev-parse", "-q", "--verify", "refs/heads/factory/t-0001")
		if rc != 0 {
			return ""
		}
		return out
	}

	r, run, origin, _ := setup(t, "clean")
	head := mustGit(t, run.Worktree, "rev-parse", "HEAD")
	if !r.workingExpired(run, time.Now()) || run.State != Failed || !strings.HasPrefix(run.FailReason, "timed out: ") ||
		strings.Contains(run.FailReason, "not pushed") {
		t.Fatalf("a reachable worker's run: %s %q", run.State, run.FailReason)
	}
	if got := branch(t, origin); got != head {
		t.Fatalf("origin's branch is at %q, want the worker's head %s", got, head)
	}

	r, run, origin, _ = setup(t, "id "+ptKey)
	if !r.workingExpired(run, time.Now()) || run.State != Failed || !strings.HasPrefix(run.FailReason, "timed out: ") ||
		!strings.Contains(run.FailReason, "branch not pushed: public-text guard") || branch(t, origin) != "" {
		t.Fatalf("commits the guard does not pass: %s %q %q", run.State, run.FailReason, branch(t, origin))
	}

	r, run, origin, state := setup(t, "clean")
	*state = "disconnected"
	if note := r.pushRunBranch(run); !strings.Contains(note, "worker w1 is disconnected") || branch(t, origin) != "" {
		t.Fatalf("a disconnected worker: %q", note)
	}
	*state = "connected"
	run.Machine = "w2" // ssh to it fails
	if note := r.pushRunBranch(run); !strings.Contains(note, "cannot be copied from worker w2") || branch(t, origin) != "" {
		t.Fatalf("an unreachable worker: %q", note)
	}
	if got := stopReason("budget: over", "worker w1 is disconnected"); got != "budget: over; branch not pushed: worker w1 is disconnected" {
		t.Fatalf("stopReason: %q", got)
	}
}

// The branch's own PRs decide the push of a run with no recorded PR: an open one is not settled, a merged or closed one
// at the clone's head is. An older settled PR counts only when the branch is gone from origin and the head continues
// it (merged by hand, branch deleted, more commits); a branch still on origin is a retry in place. A fork's PR of the
// same branch name is filtered out by the query.
func TestPRSettledReadsEveryBranchPR(t *testing.T) {
	r, _ := testRunner(t, "")
	run := &Run{Task: "T-0001", Repo: "acme/app", Branch: "factory/t-0001", Worktree: t.TempDir()}
	head, old := strings.Repeat("a", 40), strings.Repeat("b", 40)
	lsRemote, ancestor := 2, 0
	var query string
	r.Tools.Git = func(_ string, args ...string) (int, string, string) {
		switch args[0] {
		case "rev-parse":
			return 0, head + "\n", ""
		case "ls-remote":
			return lsRemote, "", ""
		case "merge-base":
			return ancestor, "", ""
		}
		return 1, "", "no"
	}
	for _, c := range []struct {
		out            string
		ls, anc        int
		settled, known bool
	}{
		{"MERGED " + head, 0, 0, true, true},
		{"CLOSED " + head, 0, 0, true, true},
		{"CLOSED " + old + "\nOPEN " + head, 2, 0, false, true},
		{"", 2, 0, false, true},
		{"MERGED " + old, 2, 0, true, true},     // branch deleted, head continues the merged PR
		{"MERGED " + old, 2, 1, false, true},    // branch deleted, an unrelated head
		{"MERGED " + old, 2, 128, false, false}, // the old head is not in the clone
		{"CLOSED " + old, 0, 0, false, true},    // branch on origin: a retry in place
		{"MERGED " + old, 128, 0, false, false},
		{"CLOSED " + old, 2, 0, false, true}, // a closed, unmerged PR of a deleted branch: the retry is pushed
	} {
		lsRemote, ancestor = c.ls, c.anc
		r.Tools.GH = func(_ string, args ...string) (int, string, string) {
			query = strings.Join(args, " ")
			return 0, c.out + "\n", ""
		}
		if settled, err := r.prSettled(run, true, ""); settled != c.settled || (err == nil) != c.known {
			t.Errorf("%q ls-remote %d ancestor %d: settled %v err %v", c.out, c.ls, c.anc, settled, err)
		}
	}
	if !strings.Contains(query, "isCrossRepository|not") {
		t.Errorf("the lookup keeps fork PRs: %s", query)
	}
	// a given head (the checked commit a push sends) is matched as is: HEAD is not read again
	checked := strings.Repeat("c", 40)
	var calls []string
	r.Tools.Git = func(_ string, args ...string) (int, string, string) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "ls-remote":
			return 2, "", ""
		case "merge-base":
			return 0, "", ""
		}
		return 1, "", "no"
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "MERGED " + checked + "\n", "" }
	if settled, err := r.prSettled(run, true, checked); !settled || err != nil || len(calls) != 0 {
		t.Errorf("the checked head: settled %v err %v calls %q", settled, err, calls)
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "MERGED " + old + "\n", "" }
	if settled, err := r.prSettled(run, true, checked); !settled || err != nil ||
		calls[len(calls)-1] != "merge-base --is-ancestor "+old+" "+checked {
		t.Errorf("ancestry of the checked head: settled %v err %v calls %q", settled, err, calls)
	}
}

// runCmd runs git in dir and returns its exit code and trimmed output.
func runCmd(dir string, args ...string) (int, string, string) {
	rc, out, errs := run(time.Minute, "", "", nil, append([]string{"git", "-C", dir}, args...)...)
	return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
}

// A session whose gate is running when the deadline passes is not timed out while the gate can still finish
// (gateHookTimeout); a gate hook older than that holds nothing.
func TestTimeOutWaitsForRunningGate(t *testing.T) {
	r, _ := testRunner(t, "")
	now := time.Now()
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
		Worktree: t.TempDir(), Branch: "factory/t-0001", HookStarted: now.Add(-10 * time.Minute).Format(time.RFC3339),
		RoundStart: now.Add(-200 * time.Minute).Format(time.RFC3339)}
	alive := true
	calls := stopCalls(t, r, run.Agent, &alive)
	if r.workingExpired(run, now) || run.State != Working || len(*calls) != 0 {
		t.Fatalf("timed out a run whose gate is running: %s %q %v", run.State, run.FailReason, *calls)
	}
	if !r.workingExpired(run, now.Add(gateHookTimeout)) || run.State != Failed ||
		!strings.HasPrefix(run.FailReason, "timed out: ") {
		t.Fatalf("a gate hook past gateHookTimeout: %s %q", run.State, run.FailReason)
	}
}
