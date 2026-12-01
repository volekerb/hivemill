package hm

import (
	"os"
	"reflect"
	"testing"
)

func TestLessonsReadHistoricalRecords(t *testing.T) {
	_, s := testRunner(t, "")
	sql, err := os.ReadFile("testdata/lessons.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(string(sql)); err != nil {
		t.Fatal(err)
	}
	var before, after int
	if err = s.db.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		status, role string
		ids          []string
	}{
		{"", "", []string{"L-001", "L-002"}}, {"verified", "coder", []string{"L-001"}},
		{"", "planner", []string{"L-002"}}, {"open", "qa", []string{"L-002"}}, {"applied", "all", []string{}},
	}
	for _, c := range cases {
		rows, err := s.Lessons(c.status, c.role)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, l := range rows {
			ids = append(ids, l.ID)
		}
		if !reflect.DeepEqual(ids, c.ids) {
			t.Fatalf("filter %+v got %v", c, ids)
		}
	}
	d, err := s.Lesson("L-001")
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Keep failures visible" || d.Recurrences != 2 || d.Status != "verified" || d.VerifiedBy != "owner" || d.Evidence != "Observed one successful recovery" || d.Sources != "T-0001,M7" || d.Rule != "Preserve failure evidence" {
		t.Fatalf("lost fields %+v", d)
	}
	if d.LinkCount != 1 || len(d.Links) != 1 || d.Links[0].Task != "T-0001" || d.Links[0].MergedAt != "2026-10-02" || len(d.History) != 2 || d.History[1].Action != "verified" {
		t.Fatalf("lost links/history %+v", d)
	}
	empty, err := s.Lesson("L-002")
	if err != nil || empty.What != "" || empty.Evidence != "" || len(empty.Links) != 0 || len(empty.History) != 0 {
		t.Fatalf("null/empty %+v %v", empty, err)
	}
	if _, err = s.Lesson("L-001' OR 1=1 --"); err == nil {
		t.Fatal("SQL-shaped id accepted")
	}
	for _, filter := range [][2]string{{"bogus", ""}, {"", "bogus"}, {"", "coder,qa"}} {
		if _, err = s.Lessons(filter[0], filter[1]); err == nil {
			t.Fatal("invalid filter accepted", filter)
		}
	}
	if err = s.db.QueryRow("SELECT total_changes()").Scan(&after); err != nil || before != after {
		t.Fatalf("reads mutated state: %d -> %d %v", before, after, err)
	}
}
func TestLessonsFreshAndMalformedSchema(t *testing.T) {
	_, s := testRunner(t, "")
	rows, err := s.Lessons("", "")
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("fresh: %v %v", rows, err)
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='lessons'").Scan(&n); err != nil || n != 0 {
		t.Fatal("legacy schema created", err)
	}
	if _, err = s.Lesson("L-001"); err == nil {
		t.Fatal("missing lesson accepted")
	}
	if _, err = s.db.Exec("CREATE TABLE lessons(id TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Lessons("", ""); err == nil {
		t.Fatal("malformed schema silently hidden")
	}
}
func TestPlannerLessonsReadOnly(t *testing.T) {
	for _, cmd := range []string{"hivemill lesson list --json", "hivemill lesson show L-001"} {
		if why := PlannerBash(cmd); why != "" {
			t.Fatalf("read blocked: %s", why)
		}
	}
	for _, cmd := range []string{"hivemill lesson add --title x", "hivemill lesson verify L-001", "hivemill lesson reopen L-001"} {
		if why := PlannerBash(cmd); why == "" {
			t.Fatal("write allowed", cmd)
		}
	}
}
