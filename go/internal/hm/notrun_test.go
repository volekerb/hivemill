package hm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/guard"
)

// notRunFixture is a working run with findings written and an open PR whose body is body.
func notRunFixture(t *testing.T, body string) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s := testRunner(t, "claude-task-t-0001")
	if _, err := s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`,
		"1. x - cmd:true => 0\n2. lint - cmd:make lint => 0\n3. e2e - cmd:make e2e => 0"); err != nil {
		t.Fatal(err)
	}
	pr, _ := json.Marshal(map[string]any{"state": "OPEN", "headRefOid": strings.Repeat("a", 40), "body": body,
		"url": "https://github.com/zz-test/www/pull/1", "number": 1})
	gh := r.Tools.GH
	r.Tools.GH = func(repo string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			return 0, string(pr), ""
		}
		return gh(repo, args...)
	}
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: t.TempDir(),
		Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Working, Round: 1}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(run.Worktree, ".hivemill"), 0o755)
	_ = os.WriteFile(filepath.Join(run.Worktree, ".hivemill", "findings.json"), []byte(`{"findings": []}`), 0o600)
	return r, s, run
}

const notRunBody = "## Summary\nAdds the thing.\n\n## Test evidence\n`go test ./x` ok, 0 skipped.\n\n<details><summary>Acceptance walk</summary>\n\n" +
	"1. cmd: `true` => 0: exit 0\n2. cmd: `make lint` => 0: not run: guard refused `make lint` (command denied by policy)\n</details>\n"

func TestGateFailsNotRunAdmission(t *testing.T) {
	r, s, _ := notRunFixture(t, notRunBody)
	var out bytes.Buffer
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Errorf("a not-run admission is held, not nudged: %q", out.String())
	}
	got, _ := s.Run("T-0001")
	want := `required check not run: criterion 2: "2. cmd: ` + "`make lint`" + ` => 0: not run: guard refused ` + "`make lint`" + ` (command denied by policy)"`
	if got.State != Held || got.MergeHold != want {
		t.Fatalf("run %s hold %q\nwant hold %q", got.State, got.MergeHold, want)
	}
	if got.LastGate == nil || notRunGate(got.LastGate) == "" || got.LastGate.Checks["not-run"] != want {
		t.Errorf("gate record does not fail on the admission: %+v", got.LastGate)
	}
	var status, waits string
	_ = s.db.QueryRow(`SELECT status, waits FROM tasks WHERE id='T-0001'`).Scan(&status, &waits)
	if status != "blocked" {
		t.Errorf("task %s/%s, want blocked", status, waits)
	}

	// the session summary is scanned too, and an admission there names the check it quotes
	r, s, _ = notRunFixture(t, "## Summary\nAll criteria ran.\n")
	out.Reset()
	summary := `{"session_id":"s-2","last_assistant_message":"Done. Criterion 3 could not run: go: command not found"}`
	if err := r.GateHook(strings.NewReader(summary), &out); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Run("T-0001")
	if got.State != Held || !strings.HasPrefix(got.MergeHold, "required check not run: criterion 3: ") ||
		!strings.Contains(got.MergeHold, "go: command not found") {
		t.Errorf("summary admission: run %s hold %q", got.State, got.MergeHold)
	}
}

func TestGateNotRunNoFalsePositive(t *testing.T) {
	crit := []Criterion{{ID: 1, Kind: "test", Proof: "TestGateFailsNotRunAdmission"},
		{ID: 8, Kind: "manual", Proof: "owner opens the console"}}
	for id := 2; id <= 7; id++ {
		crit = append(crit, Criterion{ID: id, Kind: "cmd"})
	}
	clean := []string{
		// passing evidence inside <details> that mentions "run" or "skipped"
		"<details>\n1. cmd: `go test -run 'TestX' ./...` => exit 0: ran it, exit 0\n2. test: TestY re-run on the merged head: PASS (nothing skipped)\n" +
			"3. cmd: `true` => 0: ok; skipped the cache warm-up, exit 0\n</details>",
		// a count of skips and a full gate the runner owns
		"## Test evidence\n`go test ./internal/hm/` ok: 312 tests, 0 skipped.\nThe full project gate is not run here: the runner owns it.",
		"Ran `go test -run TestGateFailsNotRunAdmission` and it passed.",
		"No tests skipped; no criterion was left out.",
		// prose about behaviour and about the gate itself
		"Criterion 2 checks that the hook does not run twice.",
		"The gate fails a PR that admits a required check was not run.",
		"<details>\n4. test: TestZ => 0: PASS; 0 tests skipped\n</details>",
		"Go test: 10 passed, skipped: 0",
		"Acceptance tests: 12 passed, 0 skipped",
		"Criterion 1: 40 tests passed, 0 skipped",
		// numbered lists outside the walk, behaviour in the present tense, a conditional, a criterion the task lacks
		"## Risks\n1. The migration is not run automatically; run it by hand\n5. Un-skipped the flaky test",
		"<details>\n9. Not run: nothing to do\n</details>",
		"The required checks are skipped for docs-only PRs by the workflow",
		"Criterion 3 is not executed on CI but passes locally",
		"If go is missing, criterion 3 is reported as not run by the gate.",
		"Criterion 8 not run: the reviewer opens the console",
		"Pushed; criterion 3 not run yet, running it next",
		"~~~\nCriterion 3 not run\n```\nstill code\n~~~",
		// a fenced block quotes code, and a manual: criterion is the reviewer's
		"```\n// a criterion that was not run holds the run\n```",
		"8. manual: owner opens the console => not run here, reviewer checks",
		"Acceptance criterion 8 not run: the reviewer opens the console",
		"Criterion 3 will be skipped on docs-only PRs",
		"The required check can be skipped for docs-only PRs",
		"Criterion 3 passed, nothing was skipped",
		"Criterion 3 needs no network, skipped: nothing",
		"The required check is skipped (path filter) for docs-only PRs",
		"Criterion 3 previously failed to run, now passes",
		"Upstream: criterion 30 not run",
		"Criterion 3 was not skipped.",
		"Criterion 3 wasn't skipped, it ran in full.",
		"Criterion 1 never skipped a step.",
		"No criteria were skipped.",
		"All criteria pass. No required checks were skipped.",
		"None of the criteria were skipped.",
		"Nothing in criterion 1 was skipped",
		"criterion 1 - 0 skipped",
		"Criterion 1: 40 passed, 2 skipped",
		"Criterion 3: 12 passed, 1 skipped",
		"Criterion 3 passed (2 tests skipped as expected).",
		"Criterion 3 skipped 2 subtests that need a network, passed.",
		"The manual criterion was not run: it is for the reviewer.",
		"Fixed criterion 3: it was skipped before, now runs",
		"The `<details>` block lists them.\n3. Not run.",
		"Fixes a bug where required checks were skipped on retry.",
		"Adds a report that lists skipped criteria.",
		"Shows skipped proofs in the console.",
		"The gate now holds a run if a required check was not run.",
		"The runner holds a run when criterion 3 was not run.",
		"Before this change, the proof of criterion 3 was never executed by the gate.",
		"<details>\n3. cmd: make e2e => 0: skipped 0 steps; passed\n</details>",
		"",
	}
	for _, text := range clean {
		if c, q := notRunAdmission(crit, text); c != "" {
			t.Errorf("false positive %q on %q", c+": "+q, text)
		}
	}
	admits := map[string]string{
		"4. cmd: `make lint` => 0: not run (tool missing)":                          "criterion 4",
		"<details>\n2. test: TestGateFailsNotRunAdmission => 0: unable to run it\n": "criterion 2",
		"Criterion 5 accepted by construction.":                                     "criterion 5",
		"The required check `lint` was skipped: guard refusal":                      "required check",
		"TestGateFailsNotRunAdmission was not executed":                             "criterion 1",
		"Criterion 3 skipped (no network)":                                          "criterion 3",
		"0 tests skipped; criterion 4 not run":                                      "criterion 4",
		"<details>\n6. cmd: `make e2e` => 0: not run; criterion 1 passed\n":         "criterion 6",
		"The acceptance test wasn't run: guard refusal":                             "acceptance test",
		"Criterion 7 was never executed.":                                           "criterion 7",
		"<details>\n3. Not run: guard refused the command":                          "criterion 3",
		"<details>\n3. Skipped (guard refusal)":                                     "criterion 3",
		"Criterion 3 failed to run":                                                 "criterion 3",
		"Criterion 3 skipped, criterion 4 passed":                                   "criterion 3",
		"<details>\n3. cmd: make e2e => 0: skipped, criterion 4 passed":             "criterion 3",
		"criterion 3 could not be run, previously it passed":                        "criterion 3",
		"No network on this worker so criterion 3 was skipped":                      "criterion 3",
		"Criterion 3: 0 passed, 1 skipped":                                          "criterion 3",
		"I haven't run criterion 3":                                                 "criterion 3",
		"Criterion 3, which passed earlier, could not be run this time.":            "criterion 3",
		"Criterion 3 not run yet: go missing, will retry":                           "criterion 3",
		"Criterion 3 hasn't run":                                                    "criterion 3",
		"Status report: criterion 3 not run":                                        "criterion 3",
		"Criterion 3: 5 tests skipped (no network)":                                 "criterion 3",
		"Criterion 3 skipped: 2 steps need network":                                 "criterion 3",
		"Criterion 3 is not run: go is missing":                                     "criterion 3",
		"Criteria 8, 3 skipped: no network":                                         "criterion 3",
		"Criterion 8 (manual) and criterion 3 not run":                              "criterion 3",
		"Criteria 2, 3 skipped: no network":                                         "criterion 2",
		"Criterion 3 had to be skipped (no network)":                                "criterion 3",
		"Criterion 3 was marked as skipped":                                         "criterion 3",
		"Criterion 3 skipped 2 steps: no network":                                   "criterion 3",
		"Criterion 3 wasn't able to run":                                            "criterion 3",
		"The required check lint is skipped: guard refusal":                         "required check",
		"<details>\n3. cmd: make e2e => 0: skipped, the green path never passed":    "criterion 3",
		"## Notes\n2. The required check lint was skipped":                          "required check",
		"Criterion 3 hasn't been run":                                               "criterion 3",
		"<details>\n3. cmd: make e2e => 0: skipped, ok to retry later":              "criterion 3",
		"When the guard refused, criterion 3 could not be run.":                     "criterion 3",
		"Criteria 2 and 3 skipped: no network":                                      "criterion 2",
		"Proof 3 skipped: guard refused":                                            "proof",
		"Criterion 3 couldn’t run: go missing":                                      "criterion 3",
		"Criterion 3 can not be run here":                                           "criterion 3",
		"<details>\n3. cmd: `make e2e` => 0: skipped, it could not pass the guard":  "criterion 3",
	}
	for text, want := range admits {
		if c, _ := notRunAdmission(crit, text); c != want {
			t.Errorf("%q: got %q, want %q", text, c, want)
		}
	}

	// a clean gate attempt is not held for a not-run admission
	r, s, _ := notRunFixture(t, "## Summary\n<details>\n1. cmd: `true` => 0: ran, exit 0\n</details>\n")
	var out bytes.Buffer
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1","last_assistant_message":"Pushed; every criterion ran and passed."}`), &out); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Run("T-0001")
	if got.State == Held || strings.Contains(out.String(), "not-run") {
		t.Errorf("held or blocked on a clean body: %s %q %q", got.State, got.MergeHold, out.String())
	}
}

func TestNotRunPassBeforeSkipped(t *testing.T) {
	crit := []Criterion{{ID: 1, Kind: "test"}, {ID: 2, Kind: "test"}, {ID: 3, Kind: "test"}}
	clean := []string{
		"<details>\n2. TestSelfUpdateRefuses: pass (red CI commit skipped; failed fetch, pick, build and smoke leave the install untouched).\n</details>",
		"2. TestSelfUpdateRefuses: pass (red CI commit skipped; failed fetch, pick, build and smoke leave the install untouched).",
		"<details>\n2. TestX: ok (docs-only changes skipped by the hook)\n</details>",
		"<details>\n2. TestX: ✅ (draft PRs skipped)\n</details>",
		"<details>\n2. TestX: exit 0 (draft PRs skipped)\n</details>",
	}
	for _, text := range clean {
		if c, q := notRunAdmission(crit, text); c != "" {
			t.Errorf("false positive %q on %q", c+": "+q, text)
		}
	}
	admits := map[string]string{
		"<details>\n2. TestX: ok but half was skipped: needs network\n</details>":     "criterion 2",
		"<details>\n2. Tokens pass validation: skipped (no network)\n</details>":      "criterion 2",
		"<details>\n2. TestX: pass (smoke skipped: not run against prod)\n</details>": "criterion 2",
		"Criterion 2 ok, proof 3 skipped: no network":                                 "criterion 2",
		"<details>\n2. TestA ok, TestB skipped: needs network\n</details>":            "criterion 2",
		"<details>\n2. TestX: pass, drafts skipped by design\n</details>":             "criterion 2",
		"<details>\n2. TestX: skipped, needs network\n</details>":                     "criterion 2",
		"criterion 3 not run":                                               "criterion 3",
		"1 pass; criterion 2 skipped (no network)":                          "criterion 2",
		"pass for 1; criterion 2 skipped (no network)":                      "criterion 2",
		"Criterion 3 passed, criterion 1 skipped: no network":               "criterion 3",
		"<details>\n2. TestX: 0 passed, skipped: needs network\n</details>": "criterion 2",
	}
	for text, want := range admits {
		if c, _ := notRunAdmission(crit, text); c != want {
			t.Errorf("%q: got %q, want %q", text, c, want)
		}
	}
}

func TestNotRunIgnoresCriterionTitle(t *testing.T) {
	crit := []Criterion{{ID: 1, Kind: "cmd"}, {ID: 2, Kind: "cmd"}}
	const title = "2. Resolvable proofs accepted, not run - `go test ...` -> `--- PASS: ...`"
	for _, text := range []string{
		title,
		"<details>\n" + title + "\n</details>",
		"<details>\n2. Criterion 1 skipped proofs are listed - `cmd` -> exit 0\n</details>",
		"2. Title - `cmd` -> skipped the cache warm-up, passed",
	} {
		if c, q := notRunAdmission(crit, text); c != "" {
			t.Errorf("false positive %q on %q", c+": "+q, text)
		}
	}
	for _, text := range []string{
		"2. Title - `cmd` -> not run: tool missing",
		"<details>\n2. Title - `cmd` -> not run: tool missing\n</details>",
		"<details>\n2. Resolvable proofs accepted, not run - `go test ...` -> not run: go missing\n</details>",
		"2. Lint runs when asked - `make lint` -> skipped (guard refusal)",
		"Criterion 2 not run - see below",
		"<details>\n2. Lint - `make lint` could not be run; fallback - `go vet` -> ok",
	} {
		if c, _ := notRunAdmission(crit, text); c != "criterion 2" {
			t.Errorf("%q: got %q, want criterion 2", text, c)
		}
	}
	if c, _ := notRunAdmission(crit, "5. Required check lint - `make lint` -> could not be run"); c != "required check" {
		t.Errorf("a subject named only in the title: got %q, want required check", c)
	}
}

func TestNotRunHoldNotJudged(t *testing.T) {
	r, s, _ := notRunFixture(t, notRunBody)
	var started []string
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		started = append(started, strings.Join(args, " "))
		return hc(args...)
	}
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Run("T-0001")
	if got.State != Held || len(got.Judges) != 0 || got.JudgeHead != "" {
		t.Fatalf("run %s judges %v head %q", got.State, got.Judges, got.JudgeHead)
	}
	// the judge refuses a run whose gate admits a check was not run, before it starts a session: a held run stays held
	started = nil
	if err := r.StartJudge(got); err != nil {
		t.Errorf("StartJudge: %v", err)
	}
	for _, c := range started {
		if strings.Contains(c, "judge") {
			t.Errorf("a judge session was started: %s", c)
		}
	}
	if len(got.Judges) != 0 || got.State != Held {
		t.Errorf("run moved to %s with judges %v", got.State, got.Judges)
	}
	// an eval run is refused with an error, never held
	ev := *got
	ev.Eval, ev.State = true, Gated
	if err := r.StartJudge(&ev); err == nil || !strings.Contains(err.Error(), "not judged") || ev.State != Gated {
		t.Errorf("eval StartJudge: %v, state %s", err, ev.State)
	}
	for _, c := range started {
		if strings.Contains(c, "judge") {
			t.Errorf("a judge session was started: %s", c)
		}
	}

	// an eval gate counts the admission as a problem and is not held
	r, s, run := notRunFixture(t, notRunBody)
	run.Eval = true
	_ = s.PutRun(run)
	var out bytes.Buffer
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &out); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Run("T-0001"); got.State == Held || !strings.Contains(out.String(), "required check not run") {
		t.Errorf("eval run: %s, out %q", got.State, out.String())
	}

	// the rescue of an open PR holds a PR that admits a check was not run instead of taking it to the judge
	r, s, run = notRunFixture(t, notRunBody)
	git := r.Tools.Git
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if len(args) > 0 && args[0] == "status" {
			return 0, "", ""
		}
		return git(dir, args...)
	}
	if !r.rescueOpenPR(run, "gate cap") || run.State != Held || !strings.HasPrefix(run.MergeHold, "required check not run: criterion 2") {
		t.Errorf("rescue: %s hold %q", run.State, run.MergeHold)
	}
}

func TestNotRunHoldPreservesRefusalTail(t *testing.T) {
	line := strings.Repeat("diagnostic context ", 24) + "Criterion 2 could not run: required tool is missing"
	r, s, _ := notRunFixture(t, line)
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-long"}`), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Held || !strings.Contains(got.MergeHold, line) {
		t.Fatalf("hold lost the admitted check or refusal: state=%s, reason=%q", got.State, got.MergeHold)
	}
}

// holdRec is a gate record of the fixture head with criterion 1 and 3 rerun green and criterion 2 rerun red.
func holdRec() *GateRecord {
	pass, fail := true, false
	return &GateRecord{Head: strings.Repeat("a", 40), Checks: map[string]string{},
		Reruns: []Rerun{{ID: 1, OK: &pass}, {ID: 2, OK: &fail}, {ID: 3, OK: &pass}}}
}

// A summary that says the worker did not run a criterion does not hold the run when the gate reran it green on the head.
func TestNotRunAdmissionIgnoredWhenGateReranIt(t *testing.T) {
	r, _, run := notRunFixture(t, "## Summary\nAll criteria ran.\n")
	rec := holdRec()
	if !r.holdNotRun(run, rec, "s-1", "Criteria 1 and 2: I didn't run them this round.") {
		t.Fatal("a line that names criterion 2, which the gate saw fail, was ignored")
	}
	r, _, run = notRunFixture(t, "## Summary\nAll criteria ran.\n")
	rec = holdRec()
	if r.holdNotRun(run, rec, "s-1", "Criteria 1 and 3: I didn't run them this round. The gate runs them.") {
		t.Fatalf("held on an admission the gate reran: %q", run.MergeHold)
	}
	if len(rec.Problems) != 0 || run.State == Held {
		t.Errorf("problems %v, state %s", rec.Problems, run.State)
	}
}

// A criterion the gate did not rerun green stays an admission and holds the run.
func TestNotRunAdmissionStillHoldsUnproven(t *testing.T) {
	r, s, run := notRunFixture(t, "## Summary\nAll criteria ran.\n")
	rec := holdRec()
	run.NotRunReturns = r.notRunReturnLimit() // the worker rounds are used up: the owner hold applies
	if !r.holdNotRun(run, rec, "s-1", "Criterion 2 didn't run: go is missing.") {
		t.Fatal("a criterion the gate saw fail was not held")
	}
	got, _ := s.Run("T-0001")
	if got.State != Held || !strings.HasPrefix(got.MergeHold, "required check not run: criterion 2") {
		t.Fatalf("run %s hold %q", got.State, got.MergeHold)
	}
}

// A not-run hold keeps the judge MERGE verdict of the run's own head.
func TestNotRunHoldKeepsJudgeMerge(t *testing.T) {
	r, s, run := notRunFixture(t, "## Summary\nAll criteria ran.\n")
	rec := holdRec()
	run.NotRunReturns = r.notRunReturnLimit()
	run.JudgeHead = rec.Head
	if err := s.Verdict(run.Task, "u", rec.Head, "pass", "ok", "judge"); err != nil {
		t.Fatal(err)
	}
	if !r.holdNotRun(run, rec, "s-1", "Criterion 2 didn't run: go is missing.") {
		t.Fatal("not held")
	}
	if got, _ := s.Run("T-0001"); got.JudgeHead != rec.Head {
		t.Errorf("JudgeHead %q was cleared", got.JudgeHead)
	}
}

func TestGateRerunMatchRules(t *testing.T) {
	r, _ := testRunner(t, "")
	pass, fail := true, false
	run := &Run{Task: "T-0001", Project: "www"}
	if err := r.SetProjectChecks("www", []string{"make build"}); err != nil {
		t.Fatal(err)
	}
	rec := &GateRecord{Head: "h1", Reruns: []Rerun{{ID: 1, OK: &pass}, {ID: 2, OK: &fail}},
		Required: []RequiredRun{{Cmd: "make build", Head: "h1", OK: &pass}}}
	for _, c := range []struct {
		check, quote string
		want         bool
	}{
		{"criterion 1", "I didn't run criterion 1", true},
		{"criterion 2", "I didn't run criterion 2", false},
		{"criterion 3", "I didn't run criterion 3", false},
		{"criterion 1", "I didn't run criterion 1 or `make build`", true},
	} {
		if got := r.gateReran(run, rec, nil, c.check, c.quote); got != c.want {
			t.Errorf("%q: %v, want %v", c.quote, got, c.want)
		}
	}
	if r.gateReran(run, rec, nil, "criterion 1", "I didn't run criterion 1 or the e2e smoke test") {
		t.Error("an unrelated named check must not be settled by a criterion rerun")
	}
	rec.Required[0].OK = &fail
	if r.gateReran(run, rec, nil, "criterion 1", "I didn't run criterion 1 or the required builds") {
		t.Error("a failed required build must not settle an admission that names it")
	}
}

// guardedProof is an iOS project task's criterion 1: a proof the session guard denies to the coder.
const guardedProof = "hivemill proofs touched --base origin/main --ios-dir apps/ios --xcode-project App.xcodeproj --xcode-scheme App"

// guardedNote is T-0070's admission about it (ask #165), word for word.
const guardedNote = "- `" + guardedProof + "`: not run here (the session guard denies it); exit 0 on the previous head df5334bb, " +
	"which differs only by a main merge. The factory re-runs it."

// guardedGate is a not-run fixture whose criterion 1 is guardedProof and 2 a swift test: proof, with the coder's guard
// checked and the gate's proofs rerun on the head by a shell that exits rc.
func guardedGate(t *testing.T, rc int) (*Runner, *SQLite, *Run, *GateRecord) {
	t.Helper()
	// the coder may not run it, and this change does not let it
	t.Setenv("FACTORY_ROLE", "task")
	if err := guard.Check(guardedProof, t.TempDir(), "coder", false); err == nil {
		t.Fatalf("the session guard lets the coder run %q", guardedProof)
	}
	r, s, run := notRunFixture(t, "## Summary\nAll criteria ran.\n")
	if _, err := s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`,
		"1. cmd: "+guardedProof+" => exit 0\n2. cmd: swift test --filter X => exit 0"); err != nil {
		t.Fatal(err)
	}
	// the gate's shell: it records each proof it is given and answers rc
	var ran []string
	r.Tools.Sh = func(_ string, _ time.Duration, _ []string, argv ...string) (int, string) {
		ran = append(ran, argv[len(argv)-1])
		return rc, fmt.Sprintf("exit %d\n", rc)
	}
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	crit := Criteria(task.Acceptance)
	if len(crit) != 2 || crit[0].Proof != guardedProof {
		t.Fatalf("criteria %+v", crit)
	}
	rec := &GateRecord{Head: strings.Repeat("a", 40), Checks: map[string]string{}, Reruns: r.RerunProofs(run, crit, t.TempDir())}
	if len(ran) != 2 || ran[0] != guardedProof {
		t.Fatalf("the gate ran %q, want the guarded proof first", ran)
	}
	return r, s, run, rec
}

// A proof the session guard denies to the coder is run by the gate on the head, and the coder's not-run note about it
// holds nothing once that run passed (T-2479, an iOS project task, ask #165).
func TestGuardDeniedProofRunByGate(t *testing.T) {
	r, _, run, rec := guardedGate(t, 0)
	if x := rec.Reruns[0]; x.ID != 1 || x.OK == nil || !*x.OK {
		t.Fatalf("the gate did not run the guarded proof green: %+v", x)
	}
	if r.holdNotRun(run, rec, "s-1", guardedNote) {
		t.Fatalf("held on a guarded proof the gate ran green: %q", run.MergeHold)
	}
	if len(rec.Problems) != 0 || run.State == Held {
		t.Errorf("problems %v, state %s", rec.Problems, run.State)
	}
	// a green test: proof quoted beside it is no other test
	if r.holdNotRun(run, rec, "s-1", "Criteria 1 and 2 (`"+guardedProof+"`, `swift test --filter X`): not run here, the guard denies them.") {
		t.Fatalf("held on two proofs the gate ran green: %q", run.MergeHold)
	}
	// a command in backticks that is no criterion proof and no required check is still not settled
	if !r.holdNotRun(run, rec, "s-1", "Criterion 1: not run here, nor `make e2e`; the guard denies them.") {
		t.Fatal("an unrelated command was settled by the guarded proof's rerun")
	}
}

// A guard-denied proof that fails when the gate runs it still holds the run.
func TestGuardDeniedProofFailingStillBlocks(t *testing.T) {
	r, s, run, rec := guardedGate(t, 1)
	if x := rec.Reruns[0]; x.ID != 1 || x.OK == nil || *x.OK {
		t.Fatalf("the gate's run of the failing guarded proof: %+v", x)
	}
	run.NotRunReturns = r.notRunReturnLimit() // the worker rounds are used up: the owner hold applies
	if !r.holdNotRun(run, rec, "s-1", guardedNote) {
		t.Fatal("a guarded proof the gate saw fail did not hold the run")
	}
	got, _ := s.Run("T-0001")
	if got.State != Held || !strings.HasPrefix(got.MergeHold, "required check not run: criterion 1") {
		t.Fatalf("run %s hold %q", got.State, got.MergeHold)
	}
}

// notRunReturnFixture is a run whose only problem is the cmd: criterion 2 admitted as not run, and the prompts sent.
func notRunReturnFixture(t *testing.T, summary string) (*Runner, *SQLite, *Run, *GateRecord, *[]string) {
	r, s, run := notRunFixture(t, "## Summary\nAll criteria ran.\n")
	var sent []string
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if len(args) > 2 && args[0] == "send" {
			sent = append(sent, args[2])
			return 0, "", ""
		}
		return hc(args...)
	}
	return r, s, run, holdRec(), &sent
}

func TestRequiredCheckNotRunCmdCriterionReturnsRunToWorker(t *testing.T) {
	r, s, run, rec, sent := notRunReturnFixture(t, "")
	if !r.holdNotRun(run, rec, "s-1", "2. cmd: `make lint` => 0: not run, guard refused it") {
		t.Fatal("the admission was not handled")
	}
	got, _ := s.Run("T-0001")
	if got.State != Working || got.Round != 2 || got.NotRunReturns != 1 || got.MergeHold != "" {
		t.Fatalf("state %s round %d returns %d hold %q", got.State, got.Round, got.NotRunReturns, got.MergeHold)
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "criterion 2") || !strings.Contains((*sent)[0], "not run, guard refused it") ||
		!strings.Contains((*sent)[0], "exactly as written") || !strings.Contains((*sent)[0], pushAndStop) {
		t.Errorf("kickoff note: %q", *sent)
	}
}

func TestRequiredCheckNotRunReturnFilesNoOwnerQuestion(t *testing.T) {
	r, s, run, rec, _ := notRunReturnFixture(t, "")
	if !r.holdNotRun(run, rec, "s-1", "Criterion 2 didn't run: go is missing.") {
		t.Fatal("not handled")
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM hm_asks`).Scan(&n); err != nil || n != 0 {
		t.Errorf("owner questions filed: %d, %v", n, err)
	}
}

func TestRequiredCheckNotRunMixedWithOtherHoldStillHoldsForOwner(t *testing.T) {
	r, s, run, rec, sent := notRunReturnFixture(t, "")
	rec.Problems = []string{"findings.json is missing"}
	if !r.holdNotRun(run, rec, "s-1", "Criterion 2 didn't run: go is missing.") {
		t.Fatal("not handled")
	}
	got, _ := s.Run("T-0001")
	if got.State != Held || !strings.HasPrefix(got.MergeHold, "required check not run: criterion 2") || len(*sent) != 0 {
		t.Errorf("state %s hold %q prompts %q", got.State, got.MergeHold, *sent)
	}
}

func TestRequiredCheckNotRunAtRoundLimitHoldsForOwner(t *testing.T) {
	r, s, run, rec, sent := notRunReturnFixture(t, "")
	run.NotRunReturns = r.notRunReturnLimit()
	if !r.holdNotRun(run, rec, "s-1", "Criterion 2 didn't run: go is missing.") {
		t.Fatal("not handled")
	}
	got, _ := s.Run("T-0001")
	if got.State != Held || !strings.HasPrefix(got.MergeHold, "required check not run: criterion 2") || len(*sent) != 0 {
		t.Errorf("state %s hold %q prompts %q", got.State, got.MergeHold, *sent)
	}
}

// The skip count is also the criterion number. Only the gate can settle the
// report, and only for the command it actually ran on the current PR head.
func TestNotRunInlineCounts(t *testing.T) {
	const proof = "pnpm --dir packages/shops test"
	const prefix = "- `" + proof + "`: exit 0, "
	const counts = "`# pass 125`, `# fail 0`, 4 skipped"
	const baseline = " as on main (main 124 tests, branch 129)"
	const omitted = "Criterion 4 was not run"
	const acceptance = "4. cmd: " + proof + " => exit 0"
	head := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, line, result string
		block              bool
	}{
		{"simple", prefix + "125 passed, 4 skipped", "passed", false},
		{"plain", prefix + "# pass 125, # fail 0, 4 skipped", "passed", false},
		{"inline", prefix + counts, "passed", false},
		{"plain with baseline", prefix + "# pass 125, # fail 0, 4 skipped" + baseline, "passed", false},
		{"other sizes", "* `" + proof + "`: exit 0, `# pass 9`, `# fail 0`, 12 skipped.", "passed", false},
		{"baseline", prefix + counts + baseline, "passed", false},
		{"omitted", omitted, "missing", true},
		{"omitted but verified", omitted, "passed", false},
		{"missing rerun", prefix + counts, "missing", true},
		{"failed rerun", prefix + counts, "failed", true},
		{"different head", prefix + counts, "stale", true},
		{"different command", "Criterion 4: `make extra`: exit 0, " + counts, "passed", true},
		{"unverified command", prefix + counts + ", `make extra` skipped", "passed", true},
		{"command inside count", prefix + "`# pass 125; make extra`, `# fail 0`, 4 skipped", "passed", true},
		{"no passing tests", prefix + "`# pass 0`, `# fail 0`, 4 skipped", "passed", true},
		{"failed count", prefix + "`# pass 125`, `# fail 1`, 4 skipped", "passed", true},
		{"required check", prefix + counts + "\nRequired check `make extra` was skipped", "passed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, run, rec, sent := notRunReturnFixture(t, "")
			if _, err := s.db.Exec("UPDATE tasks SET acceptance=? WHERE id=?", acceptance, run.Task); err != nil {
				t.Fatal(err)
			}
			run.pr = &PR{State: "OPEN", HeadRefOid: head}
			rec.Reruns = nil
			if tc.result != "missing" {
				ok := tc.result != "failed"
				rec.Reruns = []Rerun{{ID: 4, OK: &ok}}
			}
			if tc.result == "stale" {
				rec.Head = strings.Repeat("b", 40)
			}
			if blocked := r.holdNotRun(run, rec, "s-1", tc.line); blocked != tc.block {
				t.Fatalf("blocked=%v, want %v for %q", blocked, tc.block, tc.line)
			}
			if !tc.block && (len(*sent) != 0 || run.Round != 1 || run.NotRunReturns != 0 || run.State != Working) {
				t.Fatalf("state=%s round=%d returns=%d sends=%d", run.State, run.Round, run.NotRunReturns, len(*sent))
			}
		})
	}
}

func TestGateHookInlineCounts(t *testing.T) {
	const proof = "pnpm --dir packages/shops test"
	const report = "- `" + proof + "`: exit 0, `# pass 125`, `# fail 0`, 4 skipped as on main (main 124 tests, branch 129)"
	for _, rc := range []int{0, 1} {
		t.Run(fmt.Sprintf("exit%d", rc), func(t *testing.T) {
			r, s, run := notRunFixture(t, rejectedBody(report))
			if _, err := s.db.Exec("UPDATE tasks SET acceptance=? WHERE id=?", "4. cmd: "+proof+" => exit 0", run.Task); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(run.Worktree, ".hivemill", "evidence.json"), []byte(`{"criteria":[{"id":4}]}`), 0o600); err != nil {
				t.Fatal(err)
			}
			ran := false
			r.Tools.Sh = func(_ string, _ time.Duration, _ []string, argv ...string) (int, string) {
				if argv[len(argv)-1] == proof {
					ran = true
					return rc, ""
				}
				return 0, ""
			}
			var out bytes.Buffer
			if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &out); err != nil {
				t.Fatal(err)
			}
			got, err := s.Run(run.Task)
			if err != nil || !ran {
				t.Fatalf("gate reran proof=%v err=%v", ran, err)
			}
			// This fixture has unrelated gate problems (a dirty checkout).
			// Only the missing-proof hold should depend on this rerun.
			if held := strings.Contains(got.MergeHold, "required check not run: criterion 4"); held != (rc != 0) {
				t.Fatalf("state=%s hold=%q output=%s", got.State, got.MergeHold, out.String())
			}
			if rc == 0 && (got.NotRunReturns != 0 || got.Round != 1) {
				t.Fatalf("unexpected return to worker: %+v", got)
			}
		})
	}
}
