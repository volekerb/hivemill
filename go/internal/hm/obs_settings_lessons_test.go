package hm

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

const lessonsPage = "/settings/review"

func TestObsSettingsReviewShowsJudgeLessons(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	schema, err := os.ReadFile("testdata/lessons.sql")
	if err != nil {
		t.Fatal(err)
	}
	// The historical rows serve coder, qa and (L-002) every role; keep both away from the judge.
	for _, q := range []string{string(schema),
		`UPDATE lessons SET roles='planner' WHERE id='L-002'`,
		`INSERT INTO lessons(id,title,roles,rule,status,created,updated) VALUES
		('L-101','Judge the merged head','judge','r','open','2026-11-03','2026-11-03'),
		('L-102','Rerun every proof','judge','r','verified','2026-11-04','2026-11-04')`,
	} {
		if _, err := c.sq.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	w := c.do(http.MethodGet, lessonsPage, nil, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d", lessonsPage, w.Code)
	}
	body := w.Body.String()
	// Other rows on the page have counts too; read the one in the lessons row.
	_, row, _ := strings.Cut(body, "Lessons for the judge</span>")
	row, _, _ = strings.Cut(row, "<details")
	if !strings.Contains(row, `<span class="val">2</span>`) {
		t.Errorf("%s: the judge lessons count is not 2: %q", lessonsPage, row)
	}
	for _, want := range []string{
		"Show 2 lessons",
		`<code>L-102</code> Rerun every proof <span class="chip ok">verified</span>`,
		`<code>L-101</code> Judge the merged head <span class="chip">open</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s lacks %q", lessonsPage, want)
		}
	}
	if strings.Index(body, "<code>L-102</code>") > strings.Index(body, "<code>L-101</code>") {
		t.Errorf("%s does not list the verified lesson first", lessonsPage)
	}
	for _, bad := range []string{"L-001", "L-002", "Keep failures visible", "Read before retry"} {
		if strings.Contains(body, bad) {
			t.Errorf("%s shows another role's lesson: %q", lessonsPage, bad)
		}
	}
}

func TestObsSettingsReviewNoJudgeLessons(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	w := c.do(http.MethodGet, lessonsPage, nil, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d", lessonsPage, w.Code)
	}
	if !strings.Contains(w.Body.String(), "No lesson is recorded for the judge role") {
		t.Errorf("%s lacks the empty line", lessonsPage)
	}
}
