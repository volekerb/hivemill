package hm

import (
	"os"
	"strings"
	"testing"
)

func lessonPtr(s string) *string { return &s }
func TestLessonChangesAndAudit(t *testing.T) {
	r, s := testRunner(t, "")
	id, err := r.ChangeLesson(LessonChange{Action: "add", Title: lessonPtr(" first "), Roles: lessonPtr("coder,qa,coder"), Rule: lessonPtr(" Read evidence "), Source: lessonPtr("T-0001,M1,T-0001")})
	if err != nil || id != "L-001" {
		t.Fatal(id, err)
	}
	d, err := s.Lesson(id)
	if err != nil || d.Status != "open" || d.Title != "first" || d.Roles != "coder,qa" || d.Sources != "T-0001,M1" || len(d.History) != 1 {
		t.Fatal(d, err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "verify", ID: id, Evidence: "seen"}); err == nil {
		t.Fatal("verified open lesson")
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "edit", ID: id, What: lessonPtr("observed"), Source: lessonPtr("M2")}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "edit", ID: id, What: lessonPtr("")}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "edit", ID: id, Title: lessonPtr("first")}); err == nil {
		t.Fatal("no-op accepted")
	}
	// Only the future merged-link path may apply. Seed its state to test the
	// verification/reopening transitions independently; no apply command exists yet.
	if _, err = s.db.Exec("UPDATE lessons SET status='applied',applied_at='2026-12-01' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "verify", ID: id, Evidence: " successful recovery "}); err != nil {
		t.Fatal(err)
	}
	d, err = s.Lesson(id)
	if err != nil || d.Status != "verified" || d.Evidence != "successful recovery" || d.VerifiedBy != "owner" {
		t.Fatal(d, err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "reopen", ID: id, Reason: "happened again", Source: lessonPtr("M2,M3")}); err != nil {
		t.Fatal(err)
	}
	d, err = s.Lesson(id)
	if err != nil || d.Status != "open" || d.Recurrences != 1 || d.VerifiedAt != "" || d.VerifiedBy != "" || d.Evidence != "" || d.Sources != "T-0001,M1,M2,M3" || d.AppliedAt != "2026-12-01" || d.History[len(d.History)-1].Action != "recurrence" {
		t.Fatal(d, err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "reopen", ID: id, Reason: "again"}); err == nil {
		t.Fatal("reopened open lesson")
	}
}
func TestLessonChangeValidationAndPermissions(t *testing.T) {
	r, s := testRunner(t, "")
	valid := LessonChange{Action: "add", Title: lessonPtr("t"), Roles: lessonPtr("all"), Rule: lessonPtr("r")}
	for _, change := range []LessonChange{{Action: "apply", ID: "L-001"}, {Action: "add"}, {Action: "add", Title: lessonPtr("t"), Roles: lessonPtr("bogus"), Rule: lessonPtr("r")}, {Action: "add", Title: lessonPtr("t"), Roles: lessonPtr("all"), Rule: lessonPtr("r"), Source: lessonPtr("bad")}} {
		if _, err := r.ChangeLesson(change); err == nil {
			t.Fatal("invalid change accepted", change)
		}
	}
	exists, err := s.hasLessons()
	if err != nil || exists {
		t.Fatal("invalid request created tables")
	}
	for _, role := range []string{"coder", "planner", "lead", "director", "boss"} {
		if _, err = s.db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		r.Env.Actor = role
		_, err = r.ChangeLesson(valid)
		allowed := role == "lead" || role == "director" || role == "boss"
		if (err == nil) != allowed {
			t.Fatalf("role %s err %v", role, err)
		}
	}
	r.Env.Actor = "owner"
	r.Env.AgentSession = true
	if _, err = r.ChangeLesson(valid); err == nil {
		t.Fatal("session claimed owner")
	}
	r.Env.Actor = ""
	if _, err = r.ChangeLesson(valid); err == nil {
		t.Fatal("unknown session became owner")
	}
}
func TestLessonMutationRollbackPreservesLegacy(t *testing.T) {
	r, s := testRunner(t, "")
	raw, err := os.ReadFile("testdata/lessons.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TRIGGER reject_lesson_audit BEFORE INSERT ON events WHEN NEW.entity='lesson' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "reopen", ID: "L-001", Reason: "recurrence"}); err == nil {
		t.Fatal("audit failure ignored")
	}
	d, err := s.Lesson("L-001")
	if err != nil || d.Status != "verified" || d.Recurrences != 2 || d.Evidence != "Observed one successful recovery" {
		t.Fatal("rollback lost legacy fields", d, err)
	}
	if _, err = r.ChangeLesson(LessonChange{Action: "add", Title: lessonPtr("new"), Roles: lessonPtr("all"), Rule: lessonPtr("r")}); err == nil {
		t.Fatal("add audit failure ignored")
	}
	rows, err := s.Lessons("", "")
	if err != nil || len(rows) != 2 {
		t.Fatal("failed add left row", rows, err)
	}
	if _, err = s.db.Exec("DROP TRIGGER reject_lesson_audit"); err != nil {
		t.Fatal(err)
	}
	id, err := r.ChangeLesson(LessonChange{Action: "add", Title: lessonPtr("new"), Roles: lessonPtr("all"), Rule: lessonPtr("r")})
	if err != nil || id != "L-003" {
		t.Fatal("existing IDs not preserved", id, err)
	}
}

func TestLessonWorkersCannotMutateAnyAction(t *testing.T) {
	r, s := testRunner(t, "")
	id := newLesson(t, r)
	changes := []LessonChange{
		{Action: "add", Title: lessonPtr("new"), Roles: lessonPtr("all"), Rule: lessonPtr("rule")},
		{Action: "edit", ID: id, Title: lessonPtr("changed")},
		{Action: "link", ID: id, Task: "T-0001"},
		{Action: "apply", ID: id},
		{Action: "verify", ID: id, Evidence: "seen"},
		{Action: "reopen", ID: id, Reason: "again"},
	}
	r.Tools.GH = func(string, ...string) (int, string, string) {
		t.Fatal("unauthorized action called GitHub")
		return 1, "", ""
	}
	for _, role := range []string{"pm", "coder", "qa", "reviewer", "judge", "cleaner", "staff-engineer", "researcher", "scout", "retro", "evaluator", "task", "planner"} {
		if _, err := s.db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		r.Env.Actor = role
		var before, after int
		if err := s.db.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			if _, err := r.ChangeLesson(c); err == nil || !strings.Contains(err.Error(), "not permitted") {
				t.Fatalf("%s %s: %v", role, c.Action, err)
			}
		}
		if err := s.db.QueryRow("SELECT total_changes()").Scan(&after); err != nil || before != after {
			t.Fatal("unauthorized mutation", role, before, after, err)
		}
	}
}
