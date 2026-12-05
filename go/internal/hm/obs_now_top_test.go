package hm

import (
	"strings"
	"testing"
	"time"
)

func TestNowTopSplitsWhatWaitsFromWhatIsWorthALook(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	cap := 500.0
	sum := &Summary{Now: now, NeedsCount: 2, NeedKinds: map[string]int{"held": 1, "question": 1, "failed": 12, "stuck": 1},
		Counts:  SummaryCounts{Working: 3, CI: 2, Merge: 1, Held: 1},
		Planner: SummaryPlanner{On: true, LastWake: "2026-11-27T09:57:00Z"},
		Merged:  SummaryMerged{Today: 7}, Spend: SummarySpend{TodayUSD: 41.6, WeekUSD: 120}, Budget: SummaryBudget{WeeklyCapUSD: &cap},
		NeedsYou: []Need{
			{Kind: "held", Act: true, Task: "T-1", Key: "box-a/T-1", Title: "Runner channel", Project: "www", Text: "tier T3 is above T2"},
			{Kind: "question", Act: true, Project: "app", Text: "Which region?"},
			{Kind: "failed", Task: "T-2", Key: "box-a/T-2", Project: "www", Text: "over budget"},
			{Kind: "stuck", Task: "T-3", Key: "box-a/T-3", Project: "app", Text: "ci for 2h 00m, limit 45m"},
		}}
	top := nowTop(sum, "")
	if top.Lead != "2 things wait for you, and 6 runs are in progress." || top.Needs != 2 || len(top.Acts) != 2 || len(top.Look) != 2 || top.More != 11 || top.LookN() != 13 {
		t.Fatalf("all projects: %+v", top)
	}
	if top.Planner != "on, woke 3m ago" || top.PlannerBad || top.Spent != 41.6 || top.Counts.CI != 2 {
		t.Errorf("header numbers: %+v", top)
	}
	if want := "7 merged today, 1 waiting to merge. $120 of $500 spent this week."; top.Results != want {
		t.Errorf("results: %q", top.Results)
	}
	if len(top.LookTop()) != 0 {
		t.Error("with two things waiting the first tab does not preview the look rows")
	}
	one := nowTop(sum, "www")
	if one.Needs != 1 || len(one.Look) != 1 || one.More != 0 || len(one.LookTop()) != 1 {
		t.Errorf("one project: %+v", one)
	}
	if off := nowTop(&Summary{Now: now}, ""); off.Planner != "off" || !off.PlannerBad {
		t.Errorf("planner off: %+v", off)
	}
	if nowTop(&Summary{}, "").Lead != "Nothing waits for you, and nothing is in progress." || nowTop(nil, "") != nil {
		t.Error("an empty summary says so; no summary gives no top")
	}
}

// Home keeps the Overview's lead sentence and its record tabs, below the inbox. The "Needs you" tab is gone: the
// questions and held runs are Home's inbox now (obs_home.go), so the first tab is "Worth a look".
func TestOverviewTabs(t *testing.T) {
	r, s := summaryRunner(t)
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-3','G-001','Runner channel per project','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	body := pageBody(t, r, "/?theme=dark&days=7")
	lead, inbox, tabs := strings.Index(body, `<p class="lead homelead">`), strings.Index(body, `id="inbox"`), strings.Index(body, `<nav class="tabs"`)
	if lead < 0 || inbox < lead || tabs < inbox || strings.Count(body, `aria-current="true"`) != 1 {
		t.Fatalf("the lead, then the inbox, then the tabs, and one tab is current: lead %d, inbox %d, tabs %d", lead, inbox, tabs)
	}
	for _, want := range []string{`<dt>Working</dt>`, `<dt>In CI</dt>`, `<dt>Held</dt>`, `<dt>Needs you</dt>`, `<dt>Spent today</dt>`,
		`<a href="/?days=7&amp;theme=dark" aria-current="true">Worth a look <span class="n`,
		`<a href="/?days=7&amp;tab=activity&amp;theme=dark">Activity <span class="n" title="runs in progress">`, `<a href="/?days=7&amp;tab=results&amp;theme=dark">Results <span class="n" title="merged in the last 7 days">`} {
		if !strings.Contains(body, want) {
			t.Errorf("home lacks %q", want)
		}
	}
	for _, not := range []string{"<h2>Running</h2>", "<h2>Projects</h2>", "<h2>Held for the owner</h2>", `tab=needs`} {
		if strings.Contains(body, not) {
			t.Errorf("the first tab shows %q", not)
		}
	}
	act := pageBody(t, r, "/?tab=activity&theme=dark")
	for _, want := range []string{`tab=activity&amp;theme=dark" aria-current="true">Activity`, "<h2>Running</h2>", `<th>title</th>`, `id="machines"`,
		`href="/?tab=activity&amp;theme=light"`, `<input type="hidden" name="tab" value="activity">`} {
		if !strings.Contains(act, want) {
			t.Errorf("activity tab lacks %q", want)
		}
	}
	if res := pageBody(t, r, "/?tab=results"); !strings.Contains(res, "<h2>Projects</h2>") || !strings.Contains(res, "merged today") || strings.Contains(res, "<h2>Running</h2>") {
		t.Error("the results tab has the projects and today's merges only")
	}
	for _, odd := range []string{"/?tab=nope", "/?tab=needs"} {
		if b := pageBody(t, r, odd); !strings.Contains(b, `<a href="/" aria-current="true">Worth a look`) {
			t.Errorf("%s is the first tab", odd)
		}
	}
	filtered := pageBody(t, r, "/?machine=box-a")
	if strings.Contains(filtered, `<p class="lead`) || !strings.Contains(filtered, "factory summary is hidden") || !strings.Contains(filtered, `id="ask-`) {
		t.Error("with a machine filter the page hides the summary's lead but keeps the inbox, which is the whole factory's")
	}
	if look := pageBody(t, r, "/?machine=box-a&tab=look"); !strings.Contains(look, "Clear the filter to see it.") {
		t.Error("with a machine filter the look tab says why it is empty")
	}
}

func TestOverviewEmptyTabsSayWhatIsEmpty(t *testing.T) {
	r, _ := testRunner(t, "")
	for tab, want := range map[string]string{"": "aria-current=\"true\">Worth a look", "activity": "Nothing is running.", "results": "<h2>Projects</h2>"} {
		if body := pageBody(t, r, "/?tab="+tab); !strings.Contains(body, want) || !strings.Contains(body, "Nothing needs you. A question or a held run shows here.") {
			t.Errorf("empty %q tab lacks %q, or the empty inbox's sentence", tab, want)
		}
	}
}
