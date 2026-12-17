package hm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// gatePassed is the record of a gate that reran criterion 1 of the fixture task (cmd:) on head.
func gatePassed(head string) *GateRecord {
	ok := true
	return &GateRecord{Head: head, Reruns: []Rerun{{ID: 1, Kind: "cmd", OK: &ok}}}
}

const twoCriteria = "1. x - cmd:true => 0\n2. builds - cmd:true => exit 0"

// gatedOn is a T3 run in state whose gate checked the fixture task as it is now.
func gatedOn(t *testing.T, state string) *t3Fixture {
	t.Helper()
	f := newT3(t, t3Clean)
	task, err := f.s.Task(f.run.Task)
	if err != nil {
		t.Fatal(err)
	}
	f.run.State, f.run.LastGate.TaskDigest = state, taskDigest(task)
	if state != Gated {
		f.run.JudgeHead = f.run.Head
	}
	putRuns(t, f.s, f.run)
	return f
}

func TestAcceptanceChangeInvalidatesGate(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ state, field, value string }{
		{Gated, "acceptance", twoCriteria},
		{Judging, "acceptance", twoCriteria},
		{Judged, "acceptance", twoCriteria},
		{Merging, "acceptance", twoCriteria},
		{Merging, "spec", "zz another spec"},
	} {
		t.Run(c.state+" "+c.field, func(t *testing.T) {
			f := gatedOn(t, c.state)
			if err := f.s.UpdateTask(f.run.Task, map[string]any{c.field: c.value}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.r.Advance(f.run.Task, nil, false); err != nil {
				t.Fatal(err)
			}
			var err error
			if f.run, err = f.s.Run(f.run.Task); err != nil {
				t.Fatal(err)
			}
			if f.run.State != Working || f.run.Round != 2 || f.run.LastGate != nil || f.run.JudgeHead != "" || len(f.merges) != 0 {
				t.Fatalf("state %s round %d (%s), gate %+v, judge head %q, merges %v",
					f.run.State, f.run.Round, f.run.FailReason, f.run.LastGate, f.run.JudgeHead, f.merges)
			}
		})
	}

	// a direct merge (hivemill merge) takes the same way back, and drops the owner's approval of the old text
	f := gatedOn(t, Merging)
	f.run.TierApproved = f.run.Head
	f.run.TierApproval = &HeldApproval{Head: f.run.Head, Hold: "tier T3 is above " + MaxMechTier + "; the owner merges", At: nowISO(), By: "owner"}
	if err := f.s.UpdateTask(f.run.Task, map[string]any{"acceptance": twoCriteria}); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if f.run.State != Working || f.run.TierApproved != "" || len(f.merges) != 0 {
		t.Fatalf("state %s (%s), approval %q, merges %v", f.run.State, f.run.MergeHold, f.run.TierApproved, f.merges)
	}

	// the next gate wants evidence for the new criterion and reruns it
	dir := filepath.Join(f.run.Worktree, ".hivemill")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	evidence := func(entries string) {
		if err := os.WriteFile(filepath.Join(dir, "evidence.json"), []byte(`{"criteria":[`+entries+`]}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	evidence(`{"id":1}`)
	if rec := f.r.Gate(f.run); !slices.ContainsFunc(rec.Problems, func(p string) bool {
		return strings.HasPrefix(p, "evidence:") && strings.HasSuffix(p, "criteria 2")
	}) {
		t.Fatalf("problems %q", rec.Problems)
	}
	evidence(`{"id":1},{"id":2}`)
	rec := f.r.Gate(f.run)
	if len(rec.Reruns) != 2 || rec.Reruns[1].ID != 2 || rec.Reruns[1].OK == nil {
		t.Fatalf("reruns %+v, problems %q", rec.Reruns, rec.Problems)
	}

	// an unchanged task keeps its gate
	f = gatedOn(t, Merging)
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 {
		t.Fatalf("unchanged task: state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
}

func TestJudgeBlocksUnrerunCriterion(t *testing.T) {
	t.Parallel()
	// A current task record is still insufficient when only criterion 1 was rerun.
	f := newT3(t, t3Clean)
	if err := f.s.UpdateTask(f.run.Task, map[string]any{"acceptance": twoCriteria}); err != nil {
		t.Fatal(err)
	}
	currentGateFixture(t, f.s, f.run)
	f.run.State, f.run.JudgeHead = Judging, f.run.Head
	packet, err := f.r.Packet(f.run)
	if err != nil {
		t.Fatal(err)
	}
	const mark = "UNPROVEN: no passing gate rerun record"
	first, second, ok := strings.Cut(packet, "2. builds")
	if !ok || strings.Contains(first, mark) || !strings.Contains(second, mark) {
		t.Fatalf("packet:\n%s", packet)
	}

	v := &Verdict{Verdict: VerdictMerge, CriteriaAssessed: []map[string]any{{"id": 1.0, "proven": true}, {"id": 2.0, "proven": true}}}
	if err := f.r.RecordVerdict(f.run, v, "zz-sid", "zz-judge"); err != nil {
		t.Fatal(err)
	}
	if v.CriteriaAssessed[0]["proven"] != true || v.CriteriaAssessed[1]["proven"] != false {
		t.Fatalf("assessed %v", v.CriteriaAssessed)
	}

	f.run.State = Merging
	f.r.Merge(f.run)
	if f.run.State != Working || !strings.Contains(f.run.MergeHold, "criteria 2:") || len(f.merges) != 0 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}

	// a T3 run is not held for an approval that could not supply the missing rerun
	in := MergeInput{Tier: "T3", T3Auto: true, PRState: "OPEN", LaneVerdict: "pass", Unrerun: []int{2}}
	if guarded, _, _, _ := f.r.t3Guard(f.run, in, MergeDecision{"resume", unrerunWhy(in.Unrerun)}); guarded {
		t.Error("an unrerun T3 run went to the owner")
	}

	// a record of another head, a failed rerun and a flow-style record with no result prove nothing
	crit := Criteria(twoCriteria)
	f = newT3(t, t3Clean)
	failed := false
	for name, g := range map[string]*GateRecord{
		"no record":    nil,
		"another head": gatePassed(strings.Repeat("c", 40)),
		"failed":       {Head: f.run.Head, Reruns: []Rerun{{ID: 1, Kind: "cmd", OK: &failed}}},
		"not rerun":    {Head: f.run.Head, Reruns: []Rerun{{ID: 1, Kind: "cmd"}}},
	} {
		f.run.LastGate = g
		if got, _ := f.r.unrerun(f.run, crit, f.run.Head); !slices.Equal(got, []int{1, 2}) {
			t.Errorf("%s: unrerun %v", name, got)
		}
	}
}

func TestUnprovenAroundTheGate(t *testing.T) {
	t.Parallel()
	// a head the gate record does not cover goes back to the session before the judge
	f := gatedOn(t, Gated)
	if !f.r.regateMovedHead(f.run, strings.Repeat("c", 40), time.Now()) || f.run.State != Working {
		t.Errorf("moved head: state %s (%s)", f.run.State, f.run.MergeHold)
	}
	f = gatedOn(t, Gated)
	if f.r.regateMovedHead(f.run, f.run.Head, time.Now()) || f.run.State != Gated {
		t.Errorf("gated head: state %s", f.run.State)
	}

	// A legacy record cannot establish which task text was checked.
	f = newT3(t, t3Clean)
	f.run.LastGate.TaskDigest = ""
	task, err := f.s.Task(f.run.Task)
	if err != nil {
		t.Fatal(err)
	}
	if !staleGate(f.run, task) {
		t.Error("legacy record accepted without a task digest")
	}
	task.Acceptance = twoCriteria
	if !staleGate(f.run, task) {
		t.Error("change after adoption not seen")
	}

	// the judge cannot slip a criterion past by the way it writes the id, or by leaving it out
	v := &Verdict{CriteriaAssessed: []map[string]any{{"id": "AC2", "proven": true}}}
	markUnproven(v, []int{2, 3})
	if len(v.CriteriaAssessed) != 2 || v.CriteriaAssessed[0]["proven"] != false || v.CriteriaAssessed[1]["id"] != 3 {
		t.Errorf("assessed %v", v.CriteriaAssessed)
	}

	// A rescued PR without proofs goes back through the gate before judging.
	r, _, run := landRunner(t, "OPEN", landHead)
	if err := r.Store.(*SQLite).UpdateTask(run.Task, map[string]any{"acceptance": twoCriteria}); err != nil {
		t.Fatal(err)
	}
	stall(r, run)
	if run.State != Gated || run.LastGate == nil || len(run.LastGate.Reruns) != 0 || run.LastGate.TaskDigest == "" {
		t.Errorf("rescued: state %s, gate %+v", run.State, run.LastGate)
	}

	// A rescue without a matching gate record never invents proof results.
	r, _, run = landRunner(t, "OPEN", landHead)
	if err := r.Store.(*SQLite).UpdateTask(run.Task, map[string]any{"acceptance": twoCriteria}); err != nil {
		t.Fatal(err)
	}
	git, looks := r.Tools.Git, 0
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "status" {
			if looks++; looks > 1 {
				return 0, " M index.html", ""
			}
		}
		return git(repo, args...)
	}
	if stall(r, run); run.State != Gated || run.LastGate == nil || run.LastGate.Reruns != nil || run.Proven != 0 {
		t.Errorf("edited during proofs: state %s, gate %+v", run.State, run.LastGate)
	}

	// the gate that just ran hands its re-runs to the rescue: they are not run twice
	r, _, run = landRunner(t, "OPEN", landHead)
	stored, err := r.Store.Task(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	ran := gatePassed(landHead)
	ran.TaskDigest, ran.Reruns[0].Note = taskDigest(stored), "from the gate"
	if !r.rescueOpenPR(run, "zz", ran) || len(run.LastGate.Reruns) != 1 || run.LastGate.Reruns[0].Note != "from the gate" {
		t.Errorf("reuse: state %s, gate %+v", run.State, run.LastGate)
	}
}

func TestRescueDefersMissingProofsBeforeJudge(t *testing.T) {
	t.Parallel()
	r, _, run := landRunner(t, "OPEN", landHead)
	if err := r.Store.(*SQLite).UpdateTask(run.Task, map[string]any{"acceptance": twoCriteria}); err != nil {
		t.Fatal(err)
	}
	sh := r.Tools.Sh
	proofs := 0
	r.Tools.Sh = func(dir string, limit time.Duration, env []string, args ...string) (int, string) {
		if len(args) == 3 && args[0] == "bash" && args[1] == "-c" && args[2] == "true" {
			proofs++
		}
		return sh(dir, limit, env, args...)
	}
	stall(r, run)
	if proofs != 0 {
		t.Fatalf("rescue ran %d acceptance proofs inside the runner pass", proofs)
	}
	if run.State != Gated || run.LastGate == nil {
		t.Fatalf("rescue state %s", run.State)
	}
	if !r.regateMovedHead(run, run.Head, time.Now()) || run.State != Working {
		t.Fatalf("missing proof reached judge path: %s", run.State)
	}
}

func TestLegacyGateCannotAdoptChangedAcceptance(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.run.LastGate.TaskDigest = ""
	if err := f.s.UpdateTask(f.run.Task, map[string]any{"acceptance": "1. changed check - cmd:false => exit 0"}); err != nil {
		t.Fatal(err)
	}
	task, err := f.s.Task(f.run.Task)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := f.r.unrerun(f.run, Criteria(task.Acceptance), f.run.Head)
	if err != nil {
		t.Fatal(err)
	}
	if !staleGate(f.run, task) || len(missing) == 0 {
		t.Fatal("legacy passing proof was adopted for a different acceptance command")
	}
}

// currentGateFixture binds synthetic passing evidence to the fixture's actual task text.
func currentGateFixture(t *testing.T, s *SQLite, run *Run) {
	t.Helper()
	task, err := s.Task(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	run.LastGate.TaskDigest = taskDigest(task)
}

func TestLegacyGateInvalidatesEveryEvaluatedState(t *testing.T) {
	t.Parallel()
	for _, state := range []string{Gated, Judging, Judged, Merging} {
		t.Run(state, func(t *testing.T) {
			f := gatedOn(t, state)
			f.run.LastGate.TaskDigest = ""
			f.run.TierApproved, f.run.Released = f.run.Head, f.run.Head
			if !f.r.invalidateStaleGate(f.run) || f.run.State != Working || f.run.LastGate != nil || f.run.TierApproved != "" || f.run.Released != "" || len(f.merges) != 0 {
				t.Fatalf("legacy evidence retained: state=%s gate=%+v approval=%q merges=%v", f.run.State, f.run.LastGate, f.run.TierApproved, f.merges)
			}
		})
	}
}

func TestGateInvalidationRevokesStoredVerdict(t *testing.T) {
	t.Parallel()
	f := gatedOn(t, Merging)
	if err := f.s.UpdateTask(f.run.Task, map[string]any{"spec": "changed task contract"}); err != nil {
		t.Fatal(err)
	}
	if !f.r.invalidateStaleGate(f.run) {
		t.Fatal("gate was not invalidated")
	}
	verdict, _, err := f.s.LaneVerdict(f.run.Task, f.run.Head)
	if err != nil {
		t.Fatal(err)
	}
	if verdict == "pass" {
		t.Fatal("old same-head judge approval survived gate invalidation")
	}
}
