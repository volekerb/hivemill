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
)

const keepSpec = "zz change\nkeep-draft: yes\n"

// holdDraft makes the fixture's task keep-draft with one external criterion, and its PR a draft that `gh pr ready` and
// `--undo` flip. It returns the `gh pr ready` calls so far.
func holdDraft(t *testing.T, f *t3Fixture, draft bool) *[]string {
	t.Helper()
	if _, err := f.s.db.Exec(`UPDATE tasks SET spec=?, acceptance=? WHERE id='T-0001'`, keepSpec,
		"1. manual: [external] the reviewer ran QA on the final head"); err != nil {
		t.Fatal(err)
	}
	task, err := f.s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	f.run.LastGate.TaskDigest = taskDigest(task)
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	var calls []string
	body := "## Summary\nzz\n## Why\nzz\n## Changes\nzz\n## Test evidence\n`go test ./zz` -> OK\n## Risk / rollback\nzz\n" +
		"<details>\n\n## Acceptance walk\n- 1: pending\n\n</details>\n"
	gh := f.r.Tools.GH
	f.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "ready" {
			calls = append(calls, strings.Join(args, " "))
			draft = slices.Contains(args, "--undo")
			return 0, "", ""
		}
		rc, out, errs := gh(dir, args...)
		if rc == 0 && len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			var m map[string]any
			if err := json.Unmarshal([]byte(out), &m); err != nil {
				t.Fatal(err)
			}
			m["isDraft"], m["headRefName"], m["isCrossRepository"], m["body"] = draft, "factory/t-0001", false, body
			b, _ := json.Marshal(m)
			out = string(b)
		}
		return rc, out, errs
	}
	return &calls
}

// parkedRun is a run held for handoff at the fixture's head.
func parkedRun(t *testing.T, f *t3Fixture) {
	t.Helper()
	f.run.State, f.run.Verdicts = Working, nil
	f.r.parkHandoff(f.run, f.run.Head)
	if f.run.State != Held || f.run.Handoff != f.run.Head {
		t.Fatalf("not parked: %s %q (%s)", f.run.State, f.run.Handoff, f.run.MergeHold)
	}
}

// proof: pr_ready_skipped_for_hold_draft_task
func TestPRReadySkippedForHoldDraftTask(t *testing.T) {
	// the wrapper opens a draft and never marks it ready
	r, s, _, _ := prContractRunner(t)
	if _, err := s.db.Exec(`UPDATE tasks SET spec=? WHERE id='T-0001'`, keepSpec); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		calls = append(calls, slices.Clone(args))
		return 0, "https://github.com/zz-test/www/pull/7\n", ""
	}
	if _, err := r.PR("create", "T-0001: change", goodBody, "/wt"); err != nil || len(calls) != 1 || !slices.Contains(calls[0], "--draft") {
		t.Fatalf("create: %v %v", err, calls)
	}
	out, err := r.PR("ready", "", "", "/wt")
	if err != nil || len(calls) != 1 || !strings.Contains(out, "stays a draft") {
		t.Fatalf("ready: %q %v %v", out, err, calls)
	}

	// the passing Stop check parks the run instead of gating it
	f := newT3(t, t3Clean)
	readies := holdDraft(t, f, true)
	for _, q := range []string{
		`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 60`,
		`UPDATE projects SET gate_cmd='true' WHERE id='www'`,
	} {
		if _, err := f.s.db.Exec(q); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			t.Fatal(err)
		}
	}
	const agent = "claude-task-t-0001"
	f.r.Env.Actor = agent
	f.r.Tools.Sh = RealTools(f.r.Env).Sh
	f.run.State, f.run.Agent, f.run.LastGate, f.run.Verdicts = Working, agent, nil, nil
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.s.TaskPR("T-0001", f.run.PRURL, ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.run.Worktree, ".hivemill")
	review := filepath.Join(f.r.Env.UserHome, ".claude", "projects", "x", "s-1", "subagents")
	for _, d := range []string{dir, review} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for p, text := range map[string]string{
		filepath.Join(dir, "findings.json"):          fmt.Sprintf(`{"head": %q, "findings": []}`, f.run.Head),
		filepath.Join(dir, "evidence.json"):          `{"criteria": [{"id": 1, "command": null, "status": "pending external reviewer"}]}`,
		filepath.Join(review, "a.forked-skill.json"): `{"skillName": "code-review"}`,
	} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var hook bytes.Buffer
	if err := f.r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &hook); err != nil || hook.Len() != 0 {
		t.Fatalf("stop: %q %v", hook.String(), err)
	}
	got, _ := f.s.Run("T-0001")
	if got.State != Held || got.Outcome != "waiting for handoff" || got.Handoff != f.run.Head {
		t.Fatalf("run %s %q %q (%s)", got.State, got.Outcome, got.Handoff, got.MergeHold)
	}
	if len(*readies) != 0 {
		t.Errorf("the PR left draft or was touched: %v", *readies)
	}
	if asks, _ := f.s.Asks("open"); len(asks) != 1 || !strings.Contains(asks[0].Question, "run handoff T-0001") {
		t.Errorf("asks %+v", asks)
	}
}

// proof: merge_holds_draft_for_hold_task
func TestMergeHoldsDraftForHoldTask(t *testing.T) {
	d := Decide(MergeInput{PRState: "OPEN", Draft: true, Unreleased: true})
	if d.Action != "hold" || !strings.Contains(d.Why, "draft") {
		t.Errorf("decide: %+v", d)
	}
	f := newT3(t, t3Clean)
	readies := holdDraft(t, f, true)
	factoryOpened(t, f) // without the setting this draft would be marked ready
	f.r.Merge(f.run)
	if f.run.State != Held || len(f.merges) != 0 || len(*readies) != 0 || f.run.Handoff != f.run.Head {
		t.Fatalf("state %s (%s), merges %v, ready calls %v", f.run.State, f.run.MergeHold, f.merges, *readies)
	}

	// a PR someone marked ready without a handoff is turned back to a draft and not merged
	f = newT3(t, t3Clean)
	readies = holdDraft(t, f, false)
	f.r.Merge(f.run)
	if f.run.State != Held || len(f.merges) != 0 || len(*readies) != 1 || !strings.Contains((*readies)[0], "--undo") {
		t.Fatalf("ready PR: state %s (%s), merges %v, ready calls %v", f.run.State, f.run.MergeHold, f.merges, *readies)
	}
}

// proof: handoff_release_starts_gate
func TestHandoffReleaseStartsGate(t *testing.T) {
	f := newT3(t, t3Clean)
	readies := holdDraft(t, f, true)
	parkedRun(t, f)
	other := *f.run
	other.Task = "T-0002"
	if err := f.s.PutRun(&other); err != nil {
		t.Fatal(err)
	}

	f.r.Env.Actor = "claude-task-t-0001"
	if err := f.r.Handoff("T-0001"); err == nil {
		t.Fatal("a worker must not release its own run")
	}
	f.r.Env.Actor = PlannerName
	if err := f.r.Handoff("T-0001"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.Run("T-0001")
	if got.State != Gated || got.Released != f.run.Head || got.Handoff != "" || got.Outcome != "" {
		t.Fatalf("released run: %s released %q handoff %q outcome %q", got.State, got.Released, got.Handoff, got.Outcome)
	}
	if len(*readies) != 1 || strings.Contains((*readies)[0], "--undo") {
		t.Errorf("ready calls %v", *readies)
	}
	if o, _ := f.s.Run("T-0002"); o.State != Held || o.Released != "" {
		t.Errorf("another run moved: %s %q", o.State, o.Released)
	}
	if err := f.r.Handoff("T-0001"); err == nil {
		t.Error("a released run is not waiting for a handoff")
	}

	// the merge path no longer asks for a handoff: the usual rules apply (here, T3 with a manual criterion)
	got.State = Merging
	f.r.Merge(got)
	if got.Handoff != "" || !strings.Contains(got.MergeHold, "tier T3") {
		t.Errorf("after release: %s (%s), handoff %q", got.State, got.MergeHold, got.Handoff)
	}

	// a task text changed since the gate pass is not released, and the PR is not marked ready
	f = newT3(t, t3Clean)
	readies = holdDraft(t, f, true)
	parkedRun(t, f)
	f.run.LastGate.TaskDigest = "of another text"
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Handoff("T-0001"); err == nil || !strings.Contains(err.Error(), "task text changed") || len(*readies) != 0 {
		t.Errorf("stale text: %v, ready calls %v", err, *readies)
	}

	// a cancelled task is not revived
	f = newT3(t, t3Clean)
	holdDraft(t, f, true)
	parkedRun(t, f)
	if err := f.s.TaskStatus("T-0001", "cancelled", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Handoff("T-0001"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("cancelled task: %v", err)
	}

	// a head that moved after the park is not released
	f = newT3(t, t3Clean)
	holdDraft(t, f, true)
	parkedRun(t, f)
	f.run.Handoff = strings.Repeat("b", 40)
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Handoff("T-0001"); err == nil || !strings.Contains(err.Error(), "parked head") {
		t.Errorf("moved head: %v", err)
	}
}

// proof: gate_accepts_pending_external_evidence
func TestGateAcceptsPendingExternalEvidence(t *testing.T) {
	crit := Criteria("1. manual: [external] the reviewer ran QA\n2. manual: the docs say so")
	ok := `{"criteria": [{"id": 1, "command": null, "status": "Pending external reviewer"}, {"id": 2, "note": "done"}]}`
	if probs := parseEvidence([]byte(ok), nil, crit); len(probs) != 0 {
		t.Errorf("pending external entry refused: %v", probs)
	}
	bad := `{"criteria": [{"id": 1}, {"id": 2, "status": "pending external reviewer"}]}`
	if probs := parseEvidence([]byte(bad), nil, crit); len(probs) != 1 || !strings.Contains(probs[0], "criteria 2") {
		t.Errorf("pending on an ordinary criterion: %v", probs)
	}

	f := newT3(t, t3Clean)
	holdDraft(t, f, true)
	packet, err := f.r.Packet(f.run)
	if err != nil || !strings.Contains(packet, "PENDING external reviewer: not met") {
		t.Fatalf("packet does not show the criterion as pending: %v\n%s", err, packet)
	}
	f.run.JudgeHead = f.run.Head
	v := &Verdict{Verdict: VerdictMerge, CriteriaAssessed: []map[string]any{{"id": 1, "proven": true}}}
	if err := f.r.RecordVerdict(f.run, v, "s-judge", "zz-judge"); err != nil {
		t.Fatal(err)
	}
	if v.Verdict != VerdictHold || v.JudgeVerdict != VerdictMerge || v.CriteriaAssessed[0]["proven"] != false {
		t.Errorf("a pending criterion passed: %+v", v)
	}

	// after the handoff of this head it is no longer pending
	f.run.Released = f.run.Head
	task, err := f.s.Task(f.run.Task)
	if err != nil {
		t.Fatal(err)
	}
	f.run.ReleasedTaskDigest = taskDigest(task)
	if packet, err = f.r.Packet(f.run); err != nil || strings.Contains(packet, "PENDING external") {
		t.Errorf("still pending after the release: %v", err)
	}
}

// A head the handoff does not cover is parked before CI, an approval releases nothing and is asked again, and a PR
// marked ready during the wait goes back to draft.
func TestHandoffWaitEdges(t *testing.T) {
	f := newT3(t, t3Clean)
	readies := holdDraft(t, f, false)
	f.run.State, f.run.Verdicts, f.run.Released = Gated, nil, strings.Repeat("b", 40)
	f.r.gated(f.run)
	if f.run.State != Held || f.run.Handoff != f.run.Head || f.run.Released != "" || len(f.merges) != 0 {
		t.Fatalf("moved head: %s handoff %q (%s)", f.run.State, f.run.Handoff, f.run.MergeHold)
	}
	if ok, why := (&obsServer{r: f.r}).heldApproval(f.run); ok || !strings.Contains(why, "run handoff T-0001") {
		t.Errorf("console: %v %q", ok, why)
	}

	asks, err := f.s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %+v %v", asks, err)
	}
	if _, err := f.s.db.Exec(`UPDATE hm_asks SET status='answered', answer='approved', answered=asked WHERE id=?`, asks[0].ID); err != nil {
		t.Fatal(err)
	}
	f.r.checkHeld(f.run)
	again, err := f.s.Asks("open")
	if err != nil || len(again) != 1 || again[0].ID == asks[0].ID || f.run.State != Held {
		t.Fatalf("not asked again: %+v %v (%s)", again, err, f.run.State)
	}

	*readies = nil
	f.r.Tools.GH("", "pr", "ready", f.run.PRURL) // someone marks it ready by hand
	f.r.checkHeld(f.run)
	if got := *readies; len(got) != 2 || !strings.Contains(got[1], "--undo") {
		t.Errorf("ready calls %v", got)
	}
}

func TestKeepsDraft(t *testing.T) {
	for _, spec := range []string{"keep-draft: yes", "- keep-draft: yes", "`keep-draft: true`", "x\r\nKeep-Draft: yes.\r\n",
		"1. keep-draft: yes", "**keep-draft: yes**", "`keep-draft: yes.`", "keep-draft: yes (security review)",
		"**keep-draft:** yes", "keep-draft: `yes`", "keep-draft: yes, for the security review"} {
		if !KeepDraft(spec) {
			t.Errorf("not set by %q", spec)
		}
	}
	if KeepDraft("a spec line `keep-draft: yes` keeps the PR a draft") || KeepDraft("keep-draft: no") {
		t.Error("set by prose or by no")
	}
	if !keepsDraft(&Task{Acceptance: "1. manual: [external] QA"}) || keepsDraft(&Task{Acceptance: "1. manual: QA"}) {
		t.Error("an external criterion, and only that, needs a handoff by itself")
	}
}
