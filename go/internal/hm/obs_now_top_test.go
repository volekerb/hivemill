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
	if top.Lead != "2 things wait for you." || len(top.Acts) != 2 || len(top.Look) != 2 || top.More != 11 {
		t.Fatalf("all projects: %+v", top)
	}
	if want := "3 working, 2 in CI, 1 to merge, 1 held. Planner on, woke 3m ago. 7 merged today, $42 spent today, $120 of $500 this week."; top.Health != want {
		t.Errorf("health: %q", top.Health)
	}
	one := nowTop(sum, "www")
	if one.Lead != "1 thing waits for you." || len(one.Look) != 1 || one.More != 0 {
		t.Errorf("one project: %+v", one)
	}
	sum.Planner = SummaryPlanner{}
	if h := nowTop(&Summary{Now: now}, "").Health; !strings.Contains(h, "The planner is off.") {
		t.Errorf("planner off: %q", h)
	}
	if nowTop(&Summary{}, "").Lead != "Nothing waits for you." || nowTop(nil, "") != nil {
		t.Error("an empty summary says so; no summary gives no top")
	}
}

func TestNowPageLeadsWithWhatWaitsForTheOwner(t *testing.T) {
	r, s := summaryRunner(t)
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-3','G-001','Runner channel per project','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	body := pageBody(t, r, "/")
	lead := strings.Index(body, `<p class="lead">`)
	running := strings.Index(body, "<h2>Running</h2>")
	if lead < 0 || running < lead {
		t.Fatalf("the lead comes before the tables: lead %d, running %d", lead, running)
	}
	for _, want := range []string{`<p class="health">`, " working, ", `<th>title</th>`} {
		if !strings.Contains(body, want) {
			t.Errorf("now page lacks %q", want)
		}
	}
	if strings.Contains(body, "<h2>Held for the owner</h2>") {
		t.Error("held runs are in the list at the top, not in a second table")
	}
	if filtered := pageBody(t, r, "/?machine=box-a"); strings.Contains(filtered, `<p class="lead">`) || !strings.Contains(filtered, "<h2>Held for the owner</h2>") {
		t.Error("with a machine filter the page keeps its own tables: the summary is the whole factory")
	}
}
