package hm

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func mergedLessonRun(task, pr string) *Run {
	return &Run{Task: task, State: Merged, PRURL: pr, Merged: lessonFixtureMerged}
}
func TestLessonMergeAllLinksAndReplay(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := s.db.Exec("INSERT INTO tasks(id,goal_id,title) VALUES('T-0002','G-001','second')"); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"T-0001", "T-0002"} {
		if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: task}); err != nil {
			t.Fatal(err)
		}
	}
	first := mergedLessonRun("T-0001", lessonFixturePR)
	second := mergedLessonRun("T-0002", lessonFixturePR+"3")
	if ids, err := s.recordLessonMerge(first); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" || d.Links[0].MergedAt == "" || d.Links[1].MergedAt != "" {
		t.Fatal(d, err)
	}
	if ids, err := s.recordLessonMerge(second); err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatal(ids, err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "verify", ID: id, Evidence: "observed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "reopen", ID: id, Reason: "recurrence"}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*Run{first, second} {
		if ids, err := s.recordLessonMerge(run); err != nil || len(ids) != 0 {
			t.Fatal("replay reapplied lesson", ids, err)
		}
	}
	d, err = s.Lesson(id)
	if err != nil || d.Status != "open" || d.Recurrences != 1 {
		t.Fatal(d, err)
	}
	count := 0
	for _, e := range d.History {
		if e.Action == "applied" {
			count++
		}
	}
	if count != 1 {
		t.Fatal("duplicate audit", count)
	}
}
func TestLessonMergeFailureReconcilesWithoutUnmerging(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: "T-0001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("CREATE TRIGGER reject_auto BEFORE INSERT ON events WHEN NEW.entity='lesson' AND NEW.action='applied' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	run := &Run{Task: "T-0001", State: Merging, PRURL: lessonFixturePR}
	r.finish(run, &PR{State: "MERGED", MergedAt: lessonFixtureMerged, URL: lessonFixturePR})
	if run.State != Merged || run.Outcome != "merged" {
		t.Fatal("confirmed merge lost", run)
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" || d.Links[0].MergedAt != "" {
		t.Fatal("partial followup committed", d, err)
	}
	raw, err := os.ReadFile(r.Log.Path)
	if err != nil || !strings.Contains(string(raw), "lesson.merge_failed") {
		t.Fatal("failure not observable", string(raw), err)
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_auto"); err != nil {
		t.Fatal(err)
	}
	// A new Runner, as after a restart, discovers retry work from persisted state.
	fresh := &Runner{Env: r.Env, Store: s, Tools: r.Tools, Log: r.Log, Out: r.Out}
	fresh.Tools.GH = func(string, ...string) (int, string, string) {
		t.Fatal("lesson retry queried GitHub")
		return 1, "", ""
	}
	runs, err := s.Runs()
	if err != nil {
		t.Fatal(err)
	}
	fresh.reconcileLessonMerges(runs)
	d, err = s.Lesson(id)
	if err != nil || d.Status != "applied" {
		t.Fatal("retry failed", d, err)
	}
	fresh.reconcileLessonMerges(runs)
	d, err = s.Lesson(id)
	if err != nil || len(d.History) != 3 {
		t.Fatal("retry duplicated audit", d, err)
	}
}
func TestLessonMergeRejectsWrongEvidence(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := s.db.Exec("INSERT INTO lesson_links(lesson_id,task_id,pr_url,created) VALUES(?,'T-0001',?,'t')", id, lessonFixturePR); err != nil {
		t.Fatal(err)
	}
	wrong := mergedLessonRun("T-0001", lessonFixturePR+"3")
	if ids, err := s.recordLessonMerge(wrong); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	for _, run := range []*Run{{Task: "T-0001", State: Failed, PRURL: lessonFixturePR, Merged: lessonFixtureMerged}, {Task: "T-0001", State: Merged, Eval: true, PRURL: lessonFixturePR, Merged: lessonFixtureMerged}, {Task: "T-0001", State: Merged, PRURL: lessonFixturePR}} {
		if _, err := s.recordLessonMerge(run); err == nil {
			t.Fatal("bad evidence accepted", run)
		}
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" || d.Links[0].MergedAt != "" {
		t.Fatal(d, err)
	}
}
func TestLessonMergePRLinksAndFreshDB(t *testing.T) {
	r, s := testRunner(t, "")
	run := mergedLessonRun("T-0001", lessonFixturePR)
	if _, err := s.recordLessonMerge(run); err != nil {
		t.Fatal(err)
	}
	if exists, err := s.hasLessons(); err != nil || exists {
		t.Fatal("fresh DB gained legacy tables")
	}
	id := newLesson(t, r)
	if _, err := s.db.Exec("INSERT INTO lesson_links(lesson_id,pr_url,created) VALUES(?,?,'t')", id, lessonFixturePR); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.recordLessonMerge(run); err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
}

func TestRunnerPassReconcilesPendingLessonMerge(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: "T-0001"}); err != nil {
		t.Fatal(err)
	}
	run := mergedLessonRun("T-0001", lessonFixturePR)
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	lock := r.lock(run.Task, false)
	if lock == nil {
		t.Fatal("fixture lock")
	}
	r.reconcileLessonMerges([]Run{*run})
	lock.Close()
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" {
		t.Fatal("reconciled locked task", d, err)
	}
	if err := r.Pass(false); err != nil {
		t.Fatal(err)
	}
	d, err = s.Lesson(id)
	if err != nil || d.Status != "applied" {
		t.Fatal("pass did not recover lesson", d, err)
	}
	persisted, err := s.Run(run.Task)
	if err != nil || persisted.State != Merged {
		t.Fatal("pass changed merge result", persisted, err)
	}
}

func TestLessonUnrelatedMergeAndOutput(t *testing.T) {
	var plain, linked bytes.Buffer
	r, _ := testRunner(t, "")
	r.Out = &plain
	run := &Run{Task: "T-0001", State: Merging, PRURL: lessonFixturePR}
	pr := &PR{State: "MERGED", URL: lessonFixturePR, MergedAt: lessonFixtureMerged}
	r.finish(run, pr)
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := s.db.Exec("INSERT INTO lesson_links(lesson_id,task_id,pr_url,merged_at,created) VALUES(?,'T-0002',?,?,'t')", id, lessonFixturePR+"3", lessonFixtureMerged); err != nil {
		t.Fatal(err)
	}
	r.Out = &linked
	run = &Run{Task: "T-0001", State: Merging, PRURL: lessonFixturePR}
	r.finish(run, pr)
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" {
		t.Fatal("unrelated merge applied lesson", d, err)
	}
	if plain.String() != linked.String() {
		t.Fatal("lesson altered successful merge output", plain.String(), linked.String())
	}
	if run.State != Merged || run.Outcome != "merged" {
		t.Fatal(run)
	}
}
