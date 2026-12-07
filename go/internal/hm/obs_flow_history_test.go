package hm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A real handler over synthetic events makes the HTML bound independent of fixture size.
func flowHistoryHandler(t *testing.T) http.Handler {
	t.Helper()
	r, _ := testRunner(t, "")
	emptyObsTranscripts(t, r)
	r.Log.Machine = "box-a"
	now := time.Now().UTC()
	var events []Event
	for i := 1; i <= 123; i++ {
		task := fmt.Sprintf("T-%03d", i)
		events = append(events,
			ev(now.Add(-time.Duration(i+1)*time.Minute).Format(time.RFC3339), "task.dispatched", task, "G-1", "demo-app", "", "", nil),
			ev(now.Add(-time.Minute).Format(time.RFC3339), "pr.merged", task, "G-1", "demo-app", "", "", nil))
	}
	for i := 1; i <= 12; i++ {
		events = append(events, ev(now.Add(-time.Duration(i+3)*time.Hour).Format(time.RFC3339), "task.dispatched", fmt.Sprintf("T-LIVE-%02d", i), "G-1", "demo-app", "", "", nil))
	}
	writeEvents(t, r.Log.Path, events...)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func timingRows(body string) []string {
	_, section, ok := strings.Cut(body, `aria-label="task timing history"`)
	if !ok {
		return nil
	}
	section, _, _ = strings.Cut(section, "</table>")
	return regexp.MustCompile(`<tr><td><a href="[^"]+">([^<]+)</a>`).FindAllString(section, -1)
}

func TestObsFlowCompactOverview(t *testing.T) {
	t.Parallel()
	h := flowHistoryHandler(t)
	code, body := obsGet(t, h, "/flow")
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	if len(timingRows(body)) != 0 || strings.Contains(body, `aria-label="time per stage"`) {
		t.Error("default Flow renders task timing history")
	}
	if n := strings.Count(body, `<tr><td><a href="/task?`); n != 5 {
		t.Errorf("compact exceptions: got %d task rows, want 5 of 12", n)
	}
	for _, want := range []string{"12 tasks past their stage limits", "View all 12 stuck tasks", "Stage time", "Task timing history", "How measured"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	// The public report keeps the full cohort: pagination is presentation only.
	_, raw := obsGet(t, h, "/api/obs/flow")
	var api struct{ Flow FlowPage }
	if err := json.Unmarshal([]byte(raw), &api); err != nil {
		t.Fatal(err)
	}
	if len(api.Flow.Tasks) != 135 || len(api.Flow.Stuck) != 12 || api.Flow.Merged != 123 {
		t.Errorf("report cohort was clipped: tasks %d stuck %d merges %d", len(api.Flow.Tasks), len(api.Flow.Stuck), api.Flow.Merged)
	}
}

func TestObsFlowTimingPagesAndSort(t *testing.T) {
	t.Parallel()
	h := flowHistoryHandler(t)
	for _, tc := range []struct {
		query       string
		n           int
		first, last string
	}{
		{"sort=task&dir=asc", 50, "T-001", "T-050"},
		{"sort=task&dir=asc&p=2", 50, "T-051", "T-100"},
		{"sort=task&dir=asc&p=3", 35, "T-101", "T-LIVE-12"},
		{"sort=total&dir=desc&status=merged", 50, "T-123", "T-074"},
		{"sort=total&dir=asc&status=merged", 50, "T-001", "T-050"},
		{"sort=task&dir=asc&status=stuck", 12, "T-LIVE-01", "T-LIVE-12"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			code, body := obsGet(t, h, "/flow?view=timing&"+tc.query)
			rows := timingRows(body)
			if code != 200 || len(rows) != tc.n {
				t.Fatalf("status %d, timing rows %d, want %d", code, len(rows), tc.n)
			}
			if !strings.Contains(rows[0], ">"+tc.first+"</a>") || !strings.Contains(rows[len(rows)-1], ">"+tc.last+"</a>") {
				t.Errorf("unexpected endpoints: %s ... %s", rows[0], rows[len(rows)-1])
			}
		})
	}
}

func TestObsBoardFoldsEmptyStages(t *testing.T) {
	t.Parallel()
	r, _ := testRunner(t, "")
	emptyObsTranscripts(t, r)
	r.Log.Machine = "box-a"
	writeEvents(t, r.Log.Path, ev(time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), "task.dispatched", "T-LIVE", "G-1", "demo-app", "", "", nil))
	body := pageBody(t, r, "/board")
	_, lanes, ok := strings.Cut(body, `aria-label="task board"`)
	if !ok {
		t.Fatal("missing task board")
	}
	lanes, _, _ = strings.Cut(lanes, `class="board-empty"`)
	if n := strings.Count(lanes, `<section class="col`); n != 1 {
		t.Errorf("sparse board reserves %d lanes; want the single occupied lane", n)
	}
	if !strings.Contains(body, `<details class="board-empty">`) || !strings.Contains(body, "5 empty stages") {
		t.Error("empty stages need one closed, named disclosure")
	}
	if !strings.Contains(body, `href="/board?view=all"`) {
		t.Error("full board comparison view is unreachable")
	}
	full := pageBody(t, r, "/board?view=all")
	if n := strings.Count(full, `<section class="col`); n != 6 {
		t.Errorf("all stages view: got %d, want 6", n)
	}
}

func TestObsFlowTimingBoundsFiltersAndLinks(t *testing.T) {
	t.Parallel()
	h := flowHistoryHandler(t)
	for _, page := range []string{"-1", "0", "invalid", "999999999999999999999999"} {
		_, body := obsGet(t, h, "/flow?view=timing&sort=task&dir=asc&p="+page)
		if rows := timingRows(body); len(rows) != 50 || !strings.Contains(rows[0], ">T-001</a>") {
			t.Errorf("invalid page %q should use first page", page)
		}
	}
	_, last := obsGet(t, h, "/flow?view=timing&sort=task&dir=asc&p=999")
	if len(timingRows(last)) != 35 || !strings.Contains(last, "Page 3 of 3") {
		t.Error("past-the-end page should clamp to the final page")
	}
	_, stage := obsGet(t, h, "/flow?view=timing&stage=dispatched&status=running&sort=task&dir=asc&project=demo-app&theme=dark&days=7")
	if len(timingRows(stage)) != 12 {
		t.Error("current-stage and outcome filters should keep only the 12 running tasks")
	}
	for _, want := range []string{
		`aria-sort="ascending"`,
		`href="/flow?days=7&amp;dir=desc&amp;project=demo-app&amp;sort=task&amp;stage=dispatched&amp;status=running&amp;theme=dark&amp;view=timing"`,
		`href="/flow?days=7&amp;dir=asc&amp;project=demo-app&amp;sort=task&amp;stage=dispatched&amp;status=running&amp;theme=light&amp;view=timing"`,
		`<input type="hidden" name="stage" value="dispatched">`,
	} {
		if !strings.Contains(stage, want) {
			t.Errorf("filter/sort context lost: %q", want)
		}
	}
	_, none := obsGet(t, h, "/flow?view=timing&stage=judge")
	if len(timingRows(none)) != 0 || !strings.Contains(none, "No tasks match these filters") {
		t.Error("empty filtered history needs recovery instead of an empty table")
	}
	_, narrow := obsGet(t, h, "/flow?view=timing&status=stuck&from=2000-01-01&to=2000-01-02")
	if len(timingRows(narrow)) != 12 || !strings.Contains(narrow, "Current exceptions, regardless of the date range.") {
		t.Error("live exceptions must remain visible and explicitly outside date scope")
	}
	_, project := obsGet(t, h, "/flow?view=timing&project=none")
	if len(timingRows(project)) != 0 {
		t.Error("project filter leaked tasks")
	}
}

func TestObsBoardComparisonKeepsViewWhenOpeningTask(t *testing.T) {
	r, _ := summaryRunner(t)
	body := pageBody(t, r, "/board?view=all&t=box-a%2FT-4&theme=dark")
	for _, want := range []string{`href="/board?t=box-a%2FT-4&amp;theme=dark&amp;view=all#c-box-a%2fT-4"`, `href="/board?theme=dark&amp;view=all#c-box-a%2fT-4"`} {
		if !strings.Contains(body, want) {
			t.Errorf("full board view lost when opening or closing a task: %q", want)
		}
	}
}
