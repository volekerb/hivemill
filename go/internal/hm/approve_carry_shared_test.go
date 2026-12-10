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

// main changed a line inside the PR hunk's context: what surrounds the change differs, so the owner is asked again.
func TestApprovalAsksAgainWhenMainChangesTheHunkContext(t *testing.T) {
	t.Parallel()
	c := newSharedCarry(t)
	c.mainCommit(t, sharedPath, bigFile(map[int]string{28: "// main next to it"}))
	sh(t, c.run.Worktree, "merge", "-q", "--no-edit", "origin/main")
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

func TestOwnDiffKey(t *testing.T) {
	t.Parallel()
	a := "diff --git a/x b/x\nindex 1111111..2222222 100644\n--- a/x\n+++ b/x\n@@ -10,7 +10,8 @@ func f() {\n ctx\n+add\n-del\n"
	b := "diff --git a/x b/x\nindex 3333333..4444444 100644\n--- a/x\n+++ b/x\n@@ -12,7 +12,8 @@ func g() {\n ctx\n+add\n-del\n"
	if ownDiffKey(a) != ownDiffKey(b) {
		t.Fatalf("blob ids and hunk starts differ only:\n%q\n%q", ownDiffKey(a), ownDiffKey(b))
	}
	for name, other := range map[string]string{
		"an added line":           strings.Replace(b, "+add", "+added", 1),
		"a context line":          strings.Replace(b, " ctx", " ctx2", 1),
		"a hunk length":           strings.Replace(b, "+12,8", "+12,9", 1),
		"a mode":                  strings.Replace(b, "100644", "100755", 1) + "",
		"another file":            strings.Replace(b, "a/x b/x", "a/y b/y", 1),
		"an index lookalike line": strings.Replace(b, " ctx", "+index 1..2", 1),
	} {
		if name == "a mode" { // the mode sits on the index line; a changed mode also shows as old/new mode lines
			other = strings.Replace(b, "index 3333333..4444444 100644\n", "old mode 100644\nnew mode 100755\nindex 3333333..4444444\n", 1)
		}
		if ownDiffKey(a) == ownDiffKey(other) {
			t.Errorf("%s is ignored", name)
		}
	}
	// a binary patch is kept whole: its delta is against main's blob
	bin := func(id string) string {
		return "diff --git a/p.png b/p.png\nindex " + id + "..5555555 100644\nGIT binary patch\ndelta 12\nzcmV\n\n"
	}
	if ownDiffKey(a+bin("1111111")) == ownDiffKey(a+bin("6666666")) {
		t.Error("a binary patch's index line is ignored")
	}
}
