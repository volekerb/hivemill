package hm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDigestLessonsDayAndBacklog(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("digest-zone", 3600))
	stamp := func(delta time.Duration) string { return day.Add(delta).UTC().Format(time.RFC3339) }
	for _, title := range []string{"new one", "applied one", "verified one", "old one", "next day"} {
		if _, err := r.ChangeLesson(LessonChange{Action: "add", Title: lessonPtr(title), Roles: lessonPtr("lead,director"), Rule: lessonPtr("rule")}); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE lessons SET created=?", stamp(-time.Hour))
	exec("UPDATE lessons SET created=? WHERE id='L-001'", stamp(0))
	exec("UPDATE lessons SET status='applied',applied_at=? WHERE id='L-002'", stamp(23*time.Hour))
	exec("UPDATE lessons SET status='verified',verified_at=?,evidence='saw it\nwork' WHERE id='L-003'", stamp(12*time.Hour))
	exec("UPDATE lessons SET created=? WHERE id='L-005'", stamp(24*time.Hour))
	exec("INSERT INTO lesson_links(lesson_id,pr_url,created) VALUES('L-002',?,'t')", lessonFixturePR)
	var before, after int
	if err := s.db.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	d, err := r.BuildDigest(day)
	if err != nil {
		t.Fatal(err)
	}
	l := d.Lessons
	if l == nil || len(l.New) != 1 || l.New[0].ID != "L-001" || len(l.Applied) != 1 || len(l.Verified) != 1 || l.Open != 3 || l.AwaitingVerification != 1 {
		t.Fatalf("lessons: %+v", l)
	}
	md := d.Markdown(day)
	for _, want := range []string{"## Lessons", "L-001 [lead,director] new one (open)", "L-002 applied one — " + lessonFixturePR, "L-003 verified one — saw it work", "Open: 3 · applied, awaiting verification: 1 (current totals)"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in %s", want, md)
		}
	}
	if strings.Contains(md, "old one") || strings.Contains(md, "next day") {
		t.Fatal("outside-day records listed", md)
	}
	raw, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(raw), `"awaiting_verification":1`) {
		t.Fatal(string(raw), err)
	}
	if err := s.db.QueryRow("SELECT total_changes()").Scan(&after); err != nil || before != after {
		t.Fatal("digest mutated DB", before, after, err)
	}
}

func TestDigestLessonsAbsentEmptyAndMalformed(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	day := time.Now()
	check := func() {
		t.Helper()
		d, err := r.BuildDigest(day)
		if err != nil || d.Lessons != nil {
			t.Fatal(d, err)
		}
		if strings.Contains(d.Markdown(day), "## Lessons") {
			t.Fatal("empty section")
		}
	}
	check()
	if exists, err := s.hasLessons(); err != nil || exists {
		t.Fatal("digest created schema")
	}
	if _, err := s.db.Exec(lessonSchema); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := s.db.Exec("DROP TABLE lessons; CREATE TABLE lessons(id TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.BuildDigest(day); err == nil {
		t.Fatal("malformed lesson storage silently omitted")
	}
}
