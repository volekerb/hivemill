package hm

import (
	"encoding/json"
	"fmt"
	"testing"
)

const lessonFixturePR = "https://github.com/example/project/pull/12"
const lessonFixtureMerged = "2026-12-01T10:00:00Z"

func newLesson(t *testing.T, r *Runner) string {
	t.Helper()
	id, err := r.ChangeLesson(LessonChange{Action: "add", Title: lessonPtr("lesson"), Roles: lessonPtr("all"), Rule: lessonPtr("rule")})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func TestLessonTaskMergeEvidence(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := s.db.Exec("UPDATE tasks SET status='done' WHERE id='T-0001'"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: "T-0001", Via: "cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("done flag accepted as merge proof")
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: "T-0001"}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := s.db.Exec("INSERT INTO verdicts(task_id,pr_url,role,verdict,created) VALUES('T-0001',?,'judge','merge',?)", lessonFixturePR, lessonFixtureMerged); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*Run{{Task: "T-0001", State: Failed, PRURL: lessonFixturePR, Merged: lessonFixtureMerged}, {Task: "T-0001", State: Merged, PRURL: lessonFixturePR, Merged: lessonFixtureMerged, Eval: true}, {Task: "T-0001", State: Merged, PRURL: lessonFixturePR, Merged: ""}} {
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
			t.Fatal("invalid native proof accepted", run)
		}
	}
	if err := s.PutRun(&Run{Task: "T-0001", State: Merged, PRURL: lessonFixturePR, Merged: lessonFixtureMerged}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id, Note: "confirmed"}); err != nil {
		t.Fatal(err)
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "applied" || d.Links[0].MergedAt != lessonFixtureMerged || d.Links[0].PR != lessonFixturePR || d.History[len(d.History)-1].Detail != "confirmed" {
		t.Fatal(d, err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("double apply accepted")
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: "T-0001"}); err == nil {
		t.Fatal("applied lesson accepts new work without reopen")
	}
}
func TestLessonPRChecksAndAtomicApply(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	state := "OPEN"
	url := lessonFixturePR
	stamp := lessonFixtureMerged
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		b, _ := json.Marshal(PR{State: state, URL: url, MergedAt: stamp})
		return 0, string(b), ""
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, PR: lessonFixturePR}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("open PR applied")
	}
	state = "MERGED"
	url = lessonFixturePR + "3"
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("wrong PR response accepted")
	}
	url = lessonFixturePR
	stamp = ""
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("missing merge timestamp accepted")
	}
	stamp = lessonFixtureMerged
	if _, err := s.db.Exec("CREATE TRIGGER reject_apply BEFORE INSERT ON events WHEN NEW.action='applied' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("audit failure ignored")
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" || d.Links[0].MergedAt != "" {
		t.Fatal("partial apply committed", d, err)
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_apply"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err != nil {
		t.Fatal(err)
	}
}
func TestLessonLegacyVerdictAndAllLinks(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	if _, err := s.db.Exec("INSERT INTO verdicts(task_id,pr_url,role,verdict,created) VALUES('T-0001',?,'judge','merge',?)", lessonFixturePR, lessonFixtureMerged); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, Task: "T-0001"}); err != nil {
		t.Fatal(err)
	}
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		return 0, fmt.Sprintf(`{"state":"OPEN","url":%q}`, lessonFixturePR+"3"), ""
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, PR: lessonFixturePR + "3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
		t.Fatal("one of two links unmerged but applied")
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" || d.Links[0].MergedAt != lessonFixtureMerged {
		t.Fatal(d, err)
	}
}
func TestLessonConcurrentEditsRefuseApply(t *testing.T) {
	for _, change := range []string{"rule", "link"} {
		t.Run(change, func(t *testing.T) {
			r, s := testRunner(t, "")
			id := newLesson(t, r)
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				return 0, fmt.Sprintf(`{"state":"OPEN","url":%q}`, lessonFixturePR), ""
			}
			if _, err := r.ChangeLesson(LessonChange{Action: "link", ID: id, PR: lessonFixturePR}); err != nil {
				t.Fatal(err)
			}
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				var err error
				if change == "rule" {
					_, err = s.db.Exec("UPDATE lessons SET rule='changed' WHERE id=?", id)
				} else {
					_, err = s.db.Exec("UPDATE lesson_links SET pr_url=? WHERE lesson_id=?", lessonFixturePR+"4", id)
				}
				if err != nil {
					t.Fatal(err)
				}
				return 0, fmt.Sprintf(`{"state":"MERGED","url":%q,"mergedAt":%q}`, lessonFixturePR, lessonFixtureMerged), ""
			}
			if _, err := r.ChangeLesson(LessonChange{Action: "apply", ID: id}); err == nil {
				t.Fatal("concurrent change accepted")
			}
			d, err := s.Lesson(id)
			if err != nil || d.Status != "open" {
				t.Fatal(d, err)
			}
		})
	}
}
func TestLessonLinkValidation(t *testing.T) {
	r, _ := testRunner(t, "")
	id := newLesson(t, r)
	for _, c := range []LessonChange{{Action: "link", ID: id}, {Action: "link", ID: id, Task: "T-0001", PR: lessonFixturePR}, {Action: "link", ID: id, Task: "T-9999"}, {Action: "link", ID: id, PR: "--help"}, {Action: "link", ID: id, Task: "T-0001", Via: "invalid"}, {Action: "apply", ID: id}} {
		if _, err := r.ChangeLesson(c); err == nil {
			t.Fatal("invalid link/apply accepted", c)
		}
	}
}
