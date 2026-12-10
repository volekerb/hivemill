package hm

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

// bigFile is a 40-line Go file; over replaces lines by number (1-based).
func bigFile(over map[int]string) string {
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		switch {
		case over[i] != "":
			b.WriteString(over[i] + "\n")
		case i == 1:
			b.WriteString("package shlex\n")
		default:
			fmt.Fprintf(&b, "// line %d\n", i)
		}
	}
	return b.String()
}

const sharedPath = "go/internal/shlex/big.go"

// newSharedCarry: the approved PR changes line 30 of a file that main can change too.
func newSharedCarry(t *testing.T) *carryFixture {
	t.Helper()
	base := maps.Clone(t3Base)
	base[sharedPath] = bigFile(nil)
	return newCarryOn(t, "owner", "approved", "T3 hard limits: guard path", base,
		map[string]string{sharedPath: bigFile(map[int]string{30: "// own change"})})
}

// 2026-12-10 (T-2407): main changed, far from the PR's hunk, a file the PR also changes. The refresh moved the blob ids
// in the PR's own diff and the hunk's start lines, not its text: the approval carries over.
func TestApprovalCarriesOverMainMergeOfSharedFile(t *testing.T) {
	t.Parallel()
	c := newSharedCarry(t)
	c.mainCommit(t, sharedPath, bigFile(map[int]string{3: "// main one\n// main two"}))
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	head := c.rejudged(t)
	c.r.approveHeld(c.run, head)
	if c.run.State != Merging || c.run.MergeHold != "" {
		t.Fatalf("run %s %q", c.run.State, c.run.MergeHold)
	}
	ev := c.events(t, "run.approved")
	if len(ev) != 1 || ev[0].Data["approved_head"] != c.approved || ev[0].Data["why"] != "carried over: main merge only" {
		t.Fatalf("run.approved %+v", ev)
	}
	if len(c.events(t, "ask.superseded")) != 0 {
		t.Fatal("superseded as well")
	}
}

// main changed a line inside the PR hunk's context and git merged it cleanly: main's content is main's, the PR's own
// lines are unchanged, so the approval carries.
func TestApprovalCarriesWhenMainChangesTheHunkContext(t *testing.T) {
	t.Parallel()
	c := newSharedCarry(t)
	c.mainCommit(t, sharedPath, bigFile(map[int]string{28: "// main next to it"}))
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	head := c.rejudged(t)
	c.r.approveHeld(c.run, head)
	if c.run.State != Merging {
		t.Fatalf("a clean main merge next to the hunk asked again: %s %q", c.run.State, c.run.MergeHold)
	}
}

// PR and main both add an Unreleased CHANGELOG entry, one line apart: git merges it cleanly and the approval carries.
func TestApprovalCarriesChangelogEntriesSideBySide(t *testing.T) {
	t.Parallel()
	base := maps.Clone(t3Base)
	cl := func(top, bottom string) string {
		return "# Changelog\n\n## [Unreleased]\n\n" + top + "- old one\n- old two\n" + bottom + "\n## [0.1.0]\n\n- x\n"
	}
	base["CHANGELOG.md"] = cl("", "")
	base[sharedPath] = bigFile(nil)
	c := newCarryOn(t, "owner", "approved", "T3 hard limits: guard path", base,
		map[string]string{sharedPath: bigFile(map[int]string{30: "// own change"}), "CHANGELOG.md": cl("", "- pr entry\n")})
	c.mainCommit(t, "CHANGELOG.md", cl("- main entry\n", ""))
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	head := c.rejudged(t)
	c.r.approveHeld(c.run, head)
	if c.run.State != Merging {
		t.Fatalf("a clean CHANGELOG merge asked again: %s %q", c.run.State, c.run.MergeHold)
	}
}

const authPath = "go/internal/shlex/auth.go"

// authFile: two handlers whose bodies match for 7 lines; guardIn names the one holding the admin check.
func authFile(guardIn string, mainLine bool) string {
	body := "\tx := load()\n\ty := parse(x)\n\tz := check(y)\n\tGUARD\tw := build(z)\n\tv := emit(w)\n\tu := send(v)\n\treturn u\n}\n\n"
	fn := func(name string) string {
		g := ""
		if name == guardIn {
			g = "if !isAdmin() { return deny }\n"
		}
		return "func " + name + "() error {\n" + strings.Replace(body, "GUARD", g+map[bool]string{true: "\t", false: ""}[g != ""], 1)
	}
	head := "package shlex\n\n"
	if mainLine {
		head = "package shlex\n\n// main added this\n\n"
	}
	return head + fn("Admin") + fn("Public")
}

// A merge commit that moves the approved change into another function, with identical context around it, is not a
// main merge: the owner is asked again (found in review of the first fix, 2026-12-10).
func TestApprovalAsksAgainWhenMergeMovesTheHunk(t *testing.T) {
	t.Parallel()
	base := maps.Clone(t3Base)
	base[authPath] = authFile("", false)
	c := newCarryOn(t, "owner", "approved", "T3 hard limits: guard path", base, map[string]string{authPath: authFile("Admin", false)})
	c.mainCommit(t, authPath, authFile("", true))
	sh(t, c.run.Worktree, "merge", "-q", "--no-commit", "origin/main")
	c.write(t, authPath, authFile("Public", true))
	sh(t, c.run.Worktree, "add", authPath)
	sh(t, c.run.Worktree, "commit", "-q", "--no-edit")
	c.superseded(t, c.rejudged(t))
}

// An own commit on the shared file after the approval still asks again (the key keeps every changed line).
func TestApprovalAsksAgainForOwnChangeOfSharedFile(t *testing.T) {
	t.Parallel()
	c := newSharedCarry(t)
	c.mainCommit(t, sharedPath, bigFile(map[int]string{3: "// main one"}))
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
	c.write(t, sharedPath, bigFile(map[int]string{3: "// main one", 30: "// own change", 31: "// one more"}))
	sh(t, c.run.Worktree, "commit", "-q", "-am", "own change")
	c.superseded(t, c.rejudged(t))
}
