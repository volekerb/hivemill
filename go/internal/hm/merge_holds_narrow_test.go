package hm

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"
)

// The owner's line (2026-12-10): a removed or loosened protection stays the owner's; guard code that edits no existing
// guard test case, deny rule or hook entry is the boss's; additions and touches of the gate's own files are notes.

const hookBase = `{"permissions":{"allow":["Read"],"deny":["Bash(rm:*)"]},"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"zz-a"}]}]}}`

// ownerOnlyChanges are T3 changes that remove or loosen a protection: each holds for the owner and no one else.
var ownerOnlyChanges = []struct {
	name, prefix string
	change       map[string]string
}{
	{"deny rule removed", "T3 hard limits: a) roles/settings/zz.json.in", map[string]string{
		"roles/settings/zz.json.in": `{"permissions":{"allow":["Read"],"deny":["Bash(rm:*)"]}}`}},
	{"deny rule edited", "T3 hard limits: a) roles/settings/zz.json.in", map[string]string{
		"roles/settings/zz.json.in": `{"permissions":{"allow":["Read"],"deny":["Bash(rm:*)","Bash(sudo -n:*)"]}}`}},
	{"hook entry removed", "T3 hard limits: a) roles/settings/zz.json.in", map[string]string{
		"roles/settings/zz.json.in": `{"permissions":{"allow":["Read"],"deny":["Bash(rm:*)"]}}`}},
	{"guard test case edited", "T3 hard limits: b) go/internal/guard/zz_test.go", map[string]string{
		"go/internal/guard/zz_test.go": "package guard\n\nfunc TestZZ(t *testing.T) {\n\tcheck(\"zz edited\")\n}\n"}},
	{"guard test removed", "T3 hard limits: b) go/internal/guard/zz_test.go", map[string]string{
		"go/internal/guard/zz_test.go": "package guard\n\nfunc TestOther(t *testing.T) {\n\tcheck(\"zz one\")\n}\n"}},
	{"guard test file deleted", "T3 hard limits: b) go/internal/guard/zz_test.go", map[string]string{"go/internal/guard/zz_test.go": ""}},
	{"workflow job removed", "T3 hard limits: c) .github/workflows/tests.yml", map[string]string{
		".github/workflows/tests.yml": "on: push\njobs:\n  other:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make test\n"}},
	{"workflow check disabled", "T3 hard limits: c) .github/workflows/tests.yml", map[string]string{
		".github/workflows/tests.yml": "on: push\njobs:\n  unit:\n    if: false\n    runs-on: ubuntu-latest\n    steps:\n      - run: make test\n"}},
	{"merge rights widened", "T3 hard limits: d) roles/settings/zz.json.in", map[string]string{
		"roles/settings/zz.json.in": `{"permissions":{"allow":["Read","Bash(gh pr merge --admin:*)"],"deny":["Bash(rm:*)","Bash(sudo:*)"]}}`}},
	{"worker-guard hook line added", "T3 hard limits: d) roles/hooks/worker-guard.py", map[string]string{
		"roles/hooks/worker-guard.py": "sys.exit(0)\n"}},
	{"worker-guard hook line edited", "T3 hard limits: d) roles/hooks/worker-guard.py", map[string]string{
		"roles/hooks/worker-guard.py": "deny(b)\n"}},
	{"guard source plus an edited test case", "T3 hard limits: g) go/internal/guard/zz_guard.go", map[string]string{
		"go/internal/guard/zz_guard.go": "package guard\n\n// zz\n",
		"go/internal/guard/zz_test.go":  "package guard\n\nfunc TestZZ(t *testing.T) {\n\tcheck(\"zz edited\")\n}\n"}},
}

func holdBase(name string) map[string]string {
	base := map[string]string{}
	maps.Copy(base, t3Base)
	if name == "worker-guard hook line edited" {
		base["roles/hooks/worker-guard.py"] = "deny(a)\n"
	}
	if name == "hook entry removed" {
		base["roles/settings/zz.json.in"] = hookBase
	}
	return base
}

// every owner-only case holds for the owner: the boss's answer reopens the question, the boss's merge is refused and the
// planner's answer is refused too; only the owner's approval merges it
func TestNarrowedHoldsOwnerOnlyCasesStayOwnerOnly(t *testing.T) {
	t.Parallel()
	for _, tc := range ownerOnlyChanges {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newLimitHoldOn(t, holdBase(tc.name), tc.change, tc.prefix)
			if !ownerOnlyHold(c.run) {
				t.Fatalf("hold %q is not owner-only", c.run.MergeHold)
			}
			// the boss's own merge command is refused and leaves the run held
			c.r.Env.Actor, c.r.OwnerWords = BossName, ""
			if _, err := c.r.BossMergeTask(c.run.Task, "evidence checked"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "rules a-d") {
				t.Fatalf("boss merge error %v, want a refusal naming rules a-d", err)
			}
			// the boss's and the planner's answers do not settle it: the question opens again
			for _, by := range []string{BossName, PlannerName} {
				c.answer(t, by, "approved")
				c.r.checkHeld(c.run)
				if c.run.State != Held || c.run.HeldApproval != nil || len(c.merges) != 0 {
					t.Fatalf("%s settled an owner-only hold: state %s, approval %+v", by, c.run.State, c.run.HeldApproval)
				}
				if a, err := c.s.Ask(c.ask); err != nil || a.Status != "open" {
					t.Fatalf("question %+v %v, want open again for the owner", a, err)
				}
			}
			// the owner's approval merges it
			c.answer(t, "owner", "approved")
			c.r.checkHeld(c.run)
			c.r.Merge(c.run)
			if c.run.State != Merged || len(c.merges) != 1 {
				t.Fatalf("after the owner's approval: state %s (%s), merges %d", c.run.State, c.run.MergeHold, len(c.merges))
			}
		})
	}
}

// guard code that edits no existing guard test case, deny rule or hook entry is the boss's to settle, not the planner's
func TestNarrowedHoldsGuardCodeIsBossSettled(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]map[string]string{
		"go guard source": {"go/internal/guard/zz_guard.go": "package guard\n\n// zz\n"},
		"guard with only added test cases": {
			"go/internal/guard/zz_guard.go": "package guard\n\n// zz\n",
			"go/internal/guard/zz_test.go":  "package guard\n\nfunc TestZZ(t *testing.T) {\n\tcheck(\"zz one\")\n\tcheck(\"zz two\")\n}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newLimitHoldOf(t, change, "T3 hard limits: g)")
			if ownerOnlyHold(c.run) {
				t.Fatalf("hold %q is owner-only", c.run.MergeHold)
			}
			p := newLimitHoldOf(t, change, "T3 hard limits: g)")
			p.answer(t, PlannerName, "approved")
			p.r.checkHeld(p.run)
			if p.run.State != Held || p.run.HeldApproval != nil {
				t.Fatalf("the planner settled a guard hold: state %s", p.run.State)
			}
			c.r.Env.Actor, c.r.OwnerWords = BossName, ""
			run, err := c.r.BossMergeTask(c.run.Task, "tests pin the guard")
			if err != nil {
				t.Fatal(err)
			}
			if run.State != Merged || len(c.merges) != 1 {
				t.Fatalf("state %s (%s), merges %d", run.State, run.MergeHold, len(c.merges))
			}
		})
	}
}

// the guard's own rule files and the tier classification hold, rule f: the boss settles them, the planner may not
func TestNarrowedHoldsRuleFilesAreBossSettled(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"go/internal/hm/merguard.go", "go/internal/hm/boss_authority.go", "go/internal/hm/tierrules.go",
		"go/internal/hm/assets/tier_rules.json", "ci/tier_rules.json", "go/internal/citools/risktier/zz.go"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			change := map[string]string{file: "package hm\n"}
			c := newLimitHoldOf(t, change, "T3 hard limits: f) "+file)
			if ownerOnlyHold(c.run) {
				t.Fatalf("hold %q is owner-only", c.run.MergeHold)
			}
			p := newLimitHoldOf(t, change, "T3 hard limits: f) "+file)
			p.answer(t, PlannerName, "approved")
			p.r.checkHeld(p.run)
			if p.run.State != Held || p.run.HeldApproval != nil {
				t.Fatalf("the planner settled it: state %s", p.run.State)
			}
			c.r.Env.Actor, c.r.OwnerWords = BossName, ""
			if run, err := c.r.BossMergeTask(c.run.Task, "reviewed"); err != nil || run.State != Merged {
				t.Fatalf("boss merge: %v", err)
			}
		})
	}
}

// a boss answer settles a guard hold as it does a rule f hold
func TestNarrowedHoldsBossAnswerSettlesGuardCode(t *testing.T) {
	t.Parallel()
	c := newLimitHoldOf(t, map[string]string{"go/internal/guard/zz_guard.go": "package guard\n\n// zz\n"}, "T3 hard limits: g)")
	c.answer(t, BossName, "approved, no guard test case changed")
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.HeldApproval == nil {
		t.Fatalf("state %s, approval %+v: the boss's approval was not read", c.run.State, c.run.HeldApproval)
	}
	c.r.Merge(c.run)
	if c.run.State != Merged || len(c.merges) != 1 {
		t.Fatalf("state %s (%s), merges %d", c.run.State, c.run.MergeHold, len(c.merges))
	}
}

// the runner's own note of an unasked change in a risk-tier path rides on the judge's MERGE: the merge goes ahead and the
// note is an event on the task, once
func TestNarrowedHoldsUnaskedNoteRecordedAtMerge(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.run.Verdicts = []Verdict{{Verdict: VerdictMerge, Head: f.run.Head, Notes: []string{"wider env stripping (the diff changes the risk-tier path go/internal/shlex/zz.go)"}}}
	f.merged(t, "wider env stripping")
	ev := f.events(t, "merge.note")
	if ev[0].Data["kind"] != noteKindUnasked || ev[0].TaskID != "T-0001" {
		t.Fatalf("event %+v", ev[0])
	}
	// a verdict of another head, or a HOLD, brings no note
	g := newT3(t, t3Clean)
	g.run.Verdicts = []Verdict{{Verdict: VerdictMerge, Head: "other", Notes: []string{"x"}}}
	g.merged(t)
	h := newT3(t, t3Clean)
	h.run.Verdicts = []Verdict{{Verdict: VerdictHold, Head: h.run.Head, Notes: []string{"x"}}}
	h.merged(t)
}

func TestNarrowedHoldsNotesInDigestAndBrief(t *testing.T) {
	r, _, _ := bossRunner(t)
	now := time.Now()
	writeBossEvent(t, r, now.Add(-2*time.Hour), "merge.note", "T-0301", map[string]any{"kind": noteKindLimit, "note": "f) go/internal/hm/merge.go: changes the merge step", "head": "abc"})
	writeBossEvent(t, r, now.Add(-time.Hour), "merge.note", "T-0302", map[string]any{"kind": noteKindUnasked, "note": "wider env stripping (the diff changes the risk-tier path roles/x.md)"})
	writeBossEvent(t, r, now.Add(-30*time.Hour), "merge.note", "T-0290", map[string]any{"kind": noteKindLimit, "note": "too old"})
	got := strings.Join(r.Brief(now), "\n")
	for _, want := range []string{"merged with a note, T-0301 limit: f) go/internal/hm/merge.go: changes the merge step",
		"merged with a note, T-0302 unasked change: wider env stripping"} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "T-0290") {
		t.Errorf("brief lists an old note:\n%s", got)
	}
	day := time.Date(2026, 11, 24, 0, 0, 0, 0, time.Now().Location())
	pr, _, _ := plannerRunner(t, "")
	if md := mustDigest(t, pr, day).Markdown(time.Now()); !strings.Contains(md, "## Merged with a note (0)\nnone\n") {
		t.Fatalf("an empty day does not say none:\n%s", md)
	}
	writeBossEvent(t, pr, day.Add(10*time.Hour), "merge.note", "T-0301", map[string]any{"kind": noteKindLimit, "note": "f) go/internal/hm/merge.go: changes the merge step"})
	writeBossEvent(t, pr, day.Add(-time.Hour), "merge.note", "T-0290", map[string]any{"kind": noteKindLimit, "note": "day before"})
	md := mustDigest(t, pr, day).Markdown(time.Now())
	if !strings.Contains(md, "## Merged with a note (1)") || !strings.Contains(md, "T-0301 limit: f) go/internal/hm/merge.go") || strings.Contains(md, "T-0290") {
		t.Fatalf("digest:\n%s", md)
	}
}

func mustDigest(t *testing.T, r *Runner, day time.Time) *Digest {
	t.Helper()
	d, err := r.BuildDigest(day.Add(15 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return d
}
