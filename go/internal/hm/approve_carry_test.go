package hm

import (
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// carryFixture is a T3 run held on a hard limit on real git, its owner question answered at the judged head.
type carryFixture struct {
	*t3Fixture
	approved string
	ask      int64
}

func newCarry(t *testing.T, by, answer string) *carryFixture {
	t.Helper()
	return newCarryHold(t, by, answer, "T3 hard limits: guard path")
}

func newCarryHold(t *testing.T, by, answer, hold string) *carryFixture {
	t.Helper()
	return newCarryOn(t, by, answer, hold, t3Base, t3Clean)
}

// newCarryOn is newCarryHold for a PR making change on base.
func newCarryOn(t *testing.T, by, answer, hold string, base, change map[string]string) *carryFixture {
	t.Helper()
	f := newT3On(t, base, change)
	run := f.run
	run.State, run.JudgeHead, run.MergeHold = Held, run.Head, hold
	run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	putRuns(t, f.s, run)
	if err := f.s.Verdict(run.Task, run.PRURL, run.Head, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	f.r.fileHeldAsk(f.s, run, run.MergeHold)
	a := openAsk(t, f.s)
	f.r.Env.Actor = "" // the owner answers
	if err := f.r.AskClose(a.ID, true, answer); err != nil {
		t.Fatal(err)
	}
	if by != "owner" {
		if _, err := f.s.db.Exec(`UPDATE hm_asks SET answered_by=? WHERE id=?`, by, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := f.s.Ask(a.ID); got.ApprovedHead != run.Head {
		t.Fatalf("approval recorded at %q, want %q", got.ApprovedHead, run.Head)
	}
	return &carryFixture{t3Fixture: f, approved: run.Head, ask: a.ID}
}

func (c *carryFixture) write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.run.Worktree, p), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mainCommit lands a commit on origin/main and returns to the task branch.
func (c *carryFixture) mainCommit(t *testing.T, p, content string) {
	t.Helper()
	wt := c.run.Worktree
	sh(t, wt, "checkout", "-q", "main")
	sh(t, wt, "pull", "-q", "--ff-only", "origin", "main")
	c.write(t, p, content)
	sh(t, wt, "add", "-A")
	sh(t, wt, "commit", "-q", "-m", "main moves")
	sh(t, wt, "push", "-q", "origin", "main")
	sh(t, wt, "checkout", "-q", c.run.Branch)
	sh(t, wt, "fetch", "-q", "origin")
}

// rejudged pushes the branch and records its new head as judged (the judge held it again), as the runner would.
func (c *carryFixture) rejudged(t *testing.T) string {
	t.Helper()
	sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
	head := sh(t, c.run.Worktree, "rev-parse", "HEAD")
	c.run.Head, c.run.JudgeHead = head, head
	putRuns(t, c.s, c.run)
	if err := c.s.Verdict(c.run.Task, c.run.PRURL, head, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	return head
}

func (c *carryFixture) superseded(t *testing.T, head string) {
	t.Helper()
	c.r.approveHeld(c.run, head)
	if c.run.State != Held {
		t.Fatalf("the approval at %.12s merged %.12s: %s", c.approved, head, c.run.State)
	}
	if old, _ := c.s.Ask(c.ask); !strings.HasPrefix(old.Ref, "superseded:") {
		t.Fatalf("the approval was not superseded: %+v", old)
	}
	if fresh := openAsk(t, c.s); fresh.Ref != heldRef(c.run) {
		t.Fatalf("no new question: %+v", fresh)
	}
	if len(c.events(t, "ask.superseded")) != 1 || len(c.events(t, "run.approved")) != 0 {
		t.Fatal("events: want one ask.superseded and no run.approved")
	}
}

// Criterion 1: a new head that only merged origin/main, with the same own diff, keeps the owner's approval.
func TestApprovalCarriesOverMainMerge(t *testing.T) {
	t.Parallel()
	c := newCarry(t, "owner", "approved")
	c.mainCommit(t, "go/internal/guard/zz_guard.go", "package guard\n\n// main\n")
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	c.mainCommit(t, "roles/settings/zz.json.in", `{"permissions":{"allow":["Read","Grep"],"deny":["Bash(rm:*)","Bash(sudo:*)"]}}`)
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main") // two main merges in a row
	head := c.rejudged(t)
	c.r.approveHeld(c.run, head)
	if c.run.State != Merging || c.run.MergeHold != "" {
		t.Fatalf("run %s %q", c.run.State, c.run.MergeHold)
	}
	if open, _ := c.s.Asks("open"); len(open) != 0 {
		t.Fatalf("the owner was asked again: %+v", open)
	}
	ev := c.events(t, "run.approved")
	if len(ev) != 1 || ev[0].Data["head"] != head || ev[0].Data["approved_head"] != c.approved || ev[0].Data["why"] != "carried over: main merge only" {
		t.Fatalf("run.approved %+v", ev)
	}
	if v, _, err := c.s.LaneVerdict(c.run.Task, head); err != nil || v != "pass" {
		t.Fatalf("verdict at the new head %q %v", v, err)
	}
	if len(c.events(t, "ask.superseded")) != 0 {
		t.Fatal("superseded as well")
	}
	// the task page shows the carried approval as the one the merge runs on
	a, _ := c.s.Ask(c.ask)
	if title, _ := taskDecisionOutcome(*a, c.run); title != "Accepted — merge in progress" {
		t.Fatalf("task page: %q", title)
	}
}

// mainMerged merges one new main commit into the branch and returns the re-judged head.
func (c *carryFixture) mainMerged(t *testing.T) string {
	t.Helper()
	c.mainCommit(t, "go/internal/guard/zz_guard.go", "package guard\n\n// main\n")
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	return c.rejudged(t)
}

// A new head held for another kind of hold than the one the owner approved asks again.
func TestApprovalSupersededByAnotherHold(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "judge HOLD: missing test for x")
	head := c.mainMerged(t)
	c.run.MergeHold = "T3 hard limits: guard path"
	c.superseded(t, head)
}

// A judge HOLD carries only word for word: a judge that words it otherwise asks again (the planner may answer it).
func TestApprovalSupersededByRewordedJudgeHold(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "judge HOLD: missing test for x")
	head := c.mainMerged(t)
	c.run.MergeHold = "judge HOLD: no test covers x"
	c.superseded(t, head)
}

// A main merge that brings a new T3 limit asks the owner again: the approval did not cover it.
func TestApprovalSupersededByNewT3Limit(t *testing.T) {
	t.Parallel()
	c := newCarry(t, "owner", "approved")
	head := c.mainMerged(t)
	c.run.MergeHold = "T3 hard limits: guard path; removes the required check name X"
	c.superseded(t, head)
}

// A shorter hold that the approved question only starts with is another hold.
func TestApprovalSupersededByPrefixHold(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "judge HOLD: missing test for x. Also y conflicts")
	head := c.mainMerged(t)
	c.run.MergeHold = "judge HOLD: missing test for x"
	c.superseded(t, head)
}

// A hold that went on with ". PR ..." is not the shorter hold that remains of it.
func TestApprovalSupersededByPrefixHoldBeforePR(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "judge HOLD: missing test for x. PR description claims y is covered")
	head := c.mainMerged(t)
	c.run.MergeHold = "judge HOLD: missing test for x"
	c.superseded(t, head)
}

// A long hold the question shows cut (syncHeldAsks cuts it at 300) is asked again: the owner did not see all of it.
func TestApprovalSupersededByCutHold(t *testing.T) {
	t.Parallel()
	hold := "judge HOLD: missing test for x; " + strings.Repeat("more reasons ", 200)
	c := newCarryHold(t, "owner", "approved", hold)
	if _, err := c.s.db.Exec(`UPDATE hm_asks SET question=replace(question, ?, ?) WHERE id=?`, hold, truncate(hold, 300), c.ask); err != nil {
		t.Fatal(err)
	}
	head := c.mainMerged(t)
	c.superseded(t, head)
}

// A git failure while comparing the heads does not carry the approval: the owner is asked again.
func TestApprovalCarryAsksAgainOnGitFailure(t *testing.T) {
	t.Parallel()
	c := newCarry(t, "owner", "approved")
	head := c.mainMerged(t)
	git := c.r.Tools.Git
	c.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "fetch" {
			return 128, "", "fatal: unable to access"
		}
		return git(repo, args...)
	}
	c.superseded(t, head)
}

// A tier hold's question is bound to its judged head: its approval never carries over to a main merge.
func TestApprovalOfTierHoldDoesNotCarry(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "tier T3 is above "+MaxMechTier+"; the owner merges")
	head := c.mainMerged(t)
	c.r.approveHeld(c.run, head)
	if c.run.State != Held || len(c.events(t, "run.approved")) != 0 {
		t.Fatalf("a tier approval carried over: run %s", c.run.State)
	}
	if a, _ := c.s.Ask(c.ask); a.Ref == heldRef(c.run) {
		t.Fatalf("the tier question is not bound to its head: %s", a.Ref)
	}
}

// A planner approval of a judge HOLD (not owner-only) carries over like the owner's: who may approve is unchanged.
func TestApprovalCarriesOverPlannerJudgeHold(t *testing.T) {
	c := newCarryHold(t, PlannerName, "approved", "judge HOLD: missing test for x")
	c.followOrigin(t) // the PR reports the pushed head
	head := c.mainMerged(t)
	c.r.checkHeld(c.run) // reopenOwnerOnly leaves a judge HOLD alone
	c.r.approveHeld(c.run, head)
	if c.run.State != Merging || len(c.events(t, "run.approved")) != 1 {
		t.Fatalf("run %s", c.run.State)
	}
}

// Criterion 2: any own commit after the approved head supersedes it, also behind a later main merge.
func supersededByOwnCommit(t *testing.T) {
	c := newCarry(t, "owner", "approved")
	c.write(t, "go/internal/shlex/zz.go", "package shlex\n\n// zz\n// more\n")
	sh(t, c.run.Worktree, "commit", "-q", "-am", "own change")
	c.mainCommit(t, "go/internal/guard/zz_guard.go", "package guard\n\n// main\n")
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	c.superseded(t, c.rejudged(t))
}

// An own commit that leaves the diff as it was is still an own commit.
func supersededByEmptyOwnCommit(t *testing.T) {
	c := newCarry(t, "owner", "approved")
	sh(t, c.run.Worktree, "commit", "-q", "--allow-empty", "-m", "nothing")
	c.superseded(t, c.rejudged(t))
}

// Criterion 2: a main merge whose conflict resolution changed the PR's own diff supersedes the approval.
func supersededByConflictResolution(t *testing.T) {
	c := newCarry(t, "owner", "approved")
	c.mainCommit(t, "go/internal/shlex/zz.go", "package shlex\n\n// main\n")
	wt := c.run.Worktree
	c2 := gitRC(t, wt, "merge", "-q", "--no-edit", "origin/main")
	if c2 == 0 {
		t.Fatal("the merge was expected to conflict")
	}
	c.write(t, "go/internal/shlex/zz.go", "package shlex\n\n// zz\n// main\n")
	sh(t, wt, "add", "-A")
	sh(t, wt, "commit", "-q", "--no-edit")
	c.superseded(t, c.rejudged(t))
}

// Criterion 2: a clean main merge that slips in a change of its own (an evil merge) supersedes the approval.
func supersededByChangedMerge(t *testing.T) {
	c := newCarry(t, "owner", "approved")
	c.mainCommit(t, "go/internal/guard/zz_guard.go", "package guard\n\n// main\n")
	wt := c.run.Worktree
	sh(t, wt, "merge", "-q", "--no-commit", "--no-ff", "origin/main")
	c.write(t, "go/internal/guard/zz.go", "package guard\n\n// slipped in\n")
	sh(t, wt, "add", "-A")
	sh(t, wt, "commit", "-q", "--no-edit")
	c.superseded(t, c.rejudged(t))
}

// A merge of a branch that is not on origin/main is not a main merge.
func supersededByOtherBranchMerge(t *testing.T) {
	c := newCarry(t, "owner", "approved")
	wt := c.run.Worktree
	sh(t, wt, "checkout", "-q", "-b", "side", "main")
	c.write(t, "go/internal/guard/zz_guard.go", "package guard\n\n// side\n")
	sh(t, wt, "commit", "-q", "-am", "side")
	sh(t, wt, "checkout", "-q", c.run.Branch)
	sh(t, wt, "merge", "-q", "--no-edit", "side")
	c.superseded(t, c.rejudged(t))
}

// Criterion 3: on a main-merge-only head the owner-only rules hold as before: a planner's or a boss's answer without
// the owner's approving words neither merges nor carries over.
func TestApprovalOwnerOnlyRulesUnchanged(t *testing.T) {
	for _, x := range []struct{ by, answer string }{
		{PlannerName, "approved"},
		{BossName, "approved, small and tested"},
		{"owner", OwnerViaBoss("not yet", "approved, the owner said so")},
	} {
		c := newCarry(t, x.by, x.answer)
		c.mainCommit(t, "go/internal/guard/zz_guard.go", "package guard\n\n// main\n")
		sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
		head := c.rejudged(t)
		c.r.checkHeld(c.run) // the pass: reopens what is owner-only, then looks at approvals
		c.r.approveHeld(c.run, head)
		if c.run.State != Held || len(c.events(t, "run.approved")) != 0 {
			t.Fatalf("%s %q: run %s", x.by, x.answer, c.run.State)
		}
		if a, _ := c.s.Ask(c.ask); a.Status != "open" {
			t.Fatalf("%s %q: the answer was not put back for the owner: %+v", x.by, x.answer, a)
		}
	}
	// a release still needs "release build N" in the owner's own words
	if ReleaseAllowed([]Ask{{Status: "answered", AnsweredBy: "owner", Answer: OwnerViaBoss("ok", "release build 7")}}, "7") {
		t.Fatal("a release was allowed without the owner's words")
	}
}

// Criterion 2: any own change after the approved head (an own commit, or a merge that changed the own diff) supersedes
// the approval and asks the owner again.
func TestApprovalSupersededOnOwnChange(t *testing.T) {
	t.Parallel()
	t.Run("OwnCommit", supersededByOwnCommit)
	t.Run("EmptyOwnCommit", supersededByEmptyOwnCommit)
	t.Run("ConflictResolution", supersededByConflictResolution)
	t.Run("ChangedMerge", supersededByChangedMerge)
	t.Run("OtherBranchMerge", supersededByOtherBranchMerge)
}

// gitRC runs git and returns its exit code, for steps expected to fail.
func gitRC(t *testing.T, dir string, args ...string) int {
	t.Helper()
	c := osexec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=1+t@users.noreply.github.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=1+t@users.noreply.github.com", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if err := c.Run(); err != nil {
		if x, ok := err.(*osexec.ExitError); ok {
			return x.ExitCode()
		}
		t.Fatal(err)
	}
	return 0
}

// An approval of an earlier head that the runner did not carry is not shown as the one being merged.
func TestApprovalNotCarriedIsNotShownAsMerging(t *testing.T) {
	run := &Run{Task: "T-1", Round: 1, State: Merging, JudgeHead: "bbb"}
	a := Ask{Ref: heldRef(run), Answer: "approved", ApprovedHead: "aaa"}
	if title, _ := taskDecisionOutcome(a, run); title != "Answer saved — review current state" {
		t.Fatalf("task page: %q", title)
	}
}

// followOrigin makes the fake PR report the branch head in the origin, as GitHub would after a push.
func (c *carryFixture) followOrigin(t *testing.T) {
	t.Helper()
	bare := filepath.Join(filepath.Dir(c.run.Worktree), "origin.git")
	gh := c.r.Tools.GH
	c.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := gh(dir, args...)
		if rc != 0 || len(args) < 2 || args[0] != "pr" || args[1] != "view" {
			return rc, out, errs
		}
		var pr map[string]any
		if err := json.Unmarshal([]byte(out), &pr); err != nil {
			t.Fatal(err)
		}
		pr["headRefOid"] = sh(t, bare, "rev-parse", c.run.Branch)
		b, _ := json.Marshal(pr)
		return 0, string(b), ""
	}
}

// A held judge-HOLD run whose PR head another hand moved is gated and judged again, its approval at the old head
// retired and no session started; a head that only merged the base in keeps today's behaviour.
func TestCheckHeldOutsidePushRejudges(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "judge HOLD: reasons")
	c.followOrigin(t)
	sh(t, c.run.Worktree, "commit", "-q", "--allow-empty", "-m", "a push by another hand")
	sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
	moved := sh(t, c.run.Worktree, "rev-parse", "HEAD")
	c.r.checkHeld(c.run)
	if c.run.State != Gated || c.run.Head != moved || c.run.HeldApproval != nil || c.run.Agent != "" || len(c.merges) != 0 {
		t.Fatalf("state %s, head %s, approval %+v, agent %q", c.run.State, c.run.Head, c.run.HeldApproval, c.run.Agent)
	}
	if a, _ := c.s.Ask(c.ask); !strings.HasPrefix(a.Ref, "superseded:") {
		t.Fatalf("the approval at the old head still stands: %+v", a)
	}
	if len(c.events(t, "run.rejudge")) != 1 || len(c.events(t, "ask.superseded")) != 1 {
		t.Fatal("want one run.rejudge and one ask.superseded event")
	}

	// a head that only merged main in keeps today's behaviour: not rejudged, the approval stays
	m := newCarryHold(t, "owner", "approved", "judge HOLD: reasons")
	m.followOrigin(t)
	m.mainCommit(t, "go/internal/guard/zz_guard.go", "package guard\n\n// main\n")
	sh(t, m.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	sh(t, m.run.Worktree, "push", "-q", "origin", "HEAD:"+m.run.Branch)
	m.r.checkHeld(m.run)
	if m.run.State != Held {
		t.Fatalf("a main merge rejudged the run: %s", m.run.State)
	}
	if a, _ := m.s.Ask(m.ask); strings.HasPrefix(a.Ref, "superseded:") || len(m.events(t, "run.rejudge")) != 0 {
		t.Fatalf("a main merge retired the approval: %+v", a)
	}
}

// An answer that is not an approval keeps its ref when the head moves: it is words for the session, not an approval.
func TestCheckHeldOutsidePushKeepsNonApproval(t *testing.T) {
	t.Parallel()
	c := newCarryHold(t, "owner", "approved", "judge HOLD: reasons")
	if _, err := c.s.db.Exec(`UPDATE hm_asks SET answer='change the retry logic' WHERE id=?`, c.ask); err != nil {
		t.Fatal(err)
	}
	c.followOrigin(t)
	sh(t, c.run.Worktree, "commit", "-q", "--allow-empty", "-m", "a push by another hand")
	sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
	c.r.checkHeld(c.run)
	if a, _ := c.s.Ask(c.ask); strings.HasPrefix(a.Ref, "superseded:") {
		t.Fatalf("a non-approval answer was retired: %+v", a)
	}
}
