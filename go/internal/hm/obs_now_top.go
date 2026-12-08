package hm

import (
	"fmt"
	"strconv"
	"strings"
)

// The top of the Overview page: the factory in one sentence and a few numbers, then four tabs. What waits for the
// owner and what is worth a look come from the summary (/api/obs/v1/summary), so the page and the dashboards that
// read the API agree.

// NowTop is the Overview's status header and the rows of its first two tabs.
type NowTop struct {
	Lead       string        // one sentence: what waits for the owner and how much is in progress
	Needs      int           // what waits for the owner, before any cut (ownerWaiting)
	Counts     SummaryCounts // runs per stage
	Planner    string        // "on, woke 3m ago", "off" or "session lost"
	PlannerBad bool          // the planner is off or lost
	Spent      float64       // spend today, $
	Results    string        // merges today and the week's spend against its cap
	Acts       []Need        // questions and held runs: the owner acts
	Look       []Need        // failed, stuck and system rows: the owner may look
	Project    string        // the project the figures are narrowed to ("" = all); the planner stays factory-wide
	More       int           // look rows the summary did not list
}

const (
	nowLookShown = 8
	nowLookTop   = 3
)

// LookTop is the few look rows the first tab shows when little waits for the owner, so the page is not blank.
func (t *NowTop) LookTop() []Need {
	if len(t.Acts) > 1 {
		return nil
	}
	return t.Look[:min(len(t.Look), nowLookTop)]
}

// LookRow is a look row with the link to its task's page ("" for a system row).
type LookRow struct {
	Need
	Href        string
	AllProjects bool // a system line on a page narrowed to a project: it is about the whole factory
}

// LookRows adds the task links, which keep the page's filters.
func (p *obsPage) LookRows(ns []Need) []LookRow {
	out := make([]LookRow, len(ns))
	for i, n := range ns {
		out[i].Need = n
		out[i].AllProjects = p.PFilter != "" && n.Kind == "system"
		if n.Key != "" {
			out[i].Href = p.Q("/task", "k", n.Key)
		}
	}
	return out
}

// LookN is every look row, listed or not.
func (t *NowTop) LookN() int { return len(t.Look) + t.More }

// OvTab is one sub-tab of the Overview: its query value, its name, its count ("" when there is none), the colour
// of a count that is not zero, and what the count counts.
type OvTab struct{ Key, Label, N, Tone, Hint string }

// overviewTab is the tab a query value names; anything unknown is the first tab.
func overviewTab(v string) string {
	switch v {
	case "activity", "results":
		return v
	}
	return "look" // the questions and held runs are Home's inbox, above the tabs
}

// TabQ is the Overview with one tab open, keeping the filters. The first tab is the page's plain address.
func (p *obsPage) TabQ(key string) string {
	if key == "look" {
		return p.Q("/")
	}
	return p.Q("/", "tab", key)
}

// Tabs are the Overview's four tabs with their counts. Without the summary (a machine or harness filter) the first
// tab counts the page's own held runs and open questions, and "Worth a look" has no count.
func (p *obsPage) Tabs() []OvTab {
	needs, look := 0, ""
	if p.Head != nil {
		needs, look = p.Head.Needs, strconv.Itoa(p.Head.LookN())
	} else {
		needs = len(p.NowPg.Held)
		for _, a := range p.NowPg.Asks {
			needs += a.Open
		}
	}
	merged := 0
	if l := portfolioLine(p.NowPg, p.PFilter); l != nil {
		merged = l.Merged
	}
	tone := func(n, tone string) string {
		if n == "" || n == "0" {
			return ""
		}
		return tone
	}
	n := strconv.Itoa(needs)
	_ = n // the count of what waits is the inbox's own, above the tabs
	return []OvTab{{"look", "Worth a look", look, tone(look, "bad"), "failed and stuck runs, and system notes"},
		{"activity", "Activity", strconv.Itoa(len(p.NowPg.Running)), "", "runs in progress"},
		{"results", "Results", strconv.Itoa(merged), "", fmt.Sprintf("merged in the last %d days", p.Days)}}
}

// portfolioLine is the page's own line of the projects table: "all", or the project's under a filter (BuildNow keeps
// only that project's line then). nil when there is none.
func portfolioLine(np *NowPage, project string) *ProjectLine {
	if np == nil {
		return nil
	}
	want := "all"
	if project != "" {
		want = projectKeyLabel(projectKey(project))
	}
	for i := range np.Portfolio {
		if np.Portfolio[i].Project == want {
			return &np.Portfolio[i]
		}
	}
	return nil
}

func needWord(kind string) string {
	switch kind {
	case "held":
		return "held"
	case "question":
		return "asked"
	case "stuck":
		return "in this stage"
	case "failed":
		return "failed"
	}
	return ""
}

// nowTop builds the top for one project ("" = all). A row without a project (a system line) always shows.
func nowTop(sum *Summary, project string) *NowTop {
	if sum == nil {
		return nil
	}
	c, spent, mergedToday := sum.Counts, sum.Spend.TodayUSD, sum.Merged.Today
	if project != "" { // the project's own figures: a narrowed page never shows the factory's as its own
		sc := sum.scope(project)
		c, spent, mergedToday = sc.Counts, sc.TodayUSD, sc.Merged.Today
	}
	t := &NowTop{Counts: c, Spent: spent, Project: project}
	for _, n := range sum.waitingRows() { // cut after the project filter, so a narrowed page still lists its own
		if n.Act && needInProject(n, project) && len(t.Acts) < maxNeeds {
			t.Acts = append(t.Acts, n)
		}
	}
	for _, n := range sum.NeedsYou {
		if !n.Act && needInProject(n, project) {
			t.Look = append(t.Look, n)
		}
	}
	t.Needs = sum.waiting(project)
	switch t.Needs {
	case 0:
		t.Lead = "Nothing waits for you"
	case 1:
		t.Lead = "1 thing waits for you"
	default:
		t.Lead = fmt.Sprintf("%d things wait for you", t.Needs)
	}
	switch busy := c.Working + c.CI + c.Merge; busy {
	case 0:
		t.Lead += ", and nothing is in progress."
	case 1:
		t.Lead += ", and 1 run is in progress."
	default:
		t.Lead += fmt.Sprintf(", and %d runs are in progress.", busy)
	}
	if project != "" {
		t.Lead = "In " + project + ": " + strings.ToLower(t.Lead[:1]) + t.Lead[1:]
	}
	if project == "" {
		all := 0
		for k, c := range sum.NeedKinds {
			if k == "failed" || k == "stuck" || k == "system" {
				all += c
			}
		}
		t.More = max(0, all-len(t.Look))
	}
	if len(t.Look) > nowLookShown {
		t.More += len(t.Look) - nowLookShown
		t.Look = t.Look[:nowLookShown]
	}
	switch p := sum.Planner; {
	case p.LostSince != "":
		t.Planner, t.PlannerBad = "session lost", true
	case !p.On:
		t.Planner, t.PlannerBad = "off", true
	default:
		t.Planner = "on"
		if at := parseTS(p.LastWake); !at.IsZero() && sum.Now.After(at) {
			t.Planner += ", woke " + dur(int64(sum.Now.Sub(at).Seconds())) + " ago"
		}
	}
	t.Results = fmt.Sprintf("%d merged today, %d waiting to merge.", mergedToday, c.Merge)
	if project != "" {
		t.Results = "In " + project + ": " + t.Results
	}
	if cap := sum.Budget.WeeklyCapUSD; cap != nil && *cap > 0 { // the weekly cap is the factory's: all projects
		all := ""
		if project != "" {
			all = " All projects:"
		}
		if sum.Spend.UsageRead.Pending() {
			t.Results += all + " Weekly spend is incomplete: " + sum.Spend.UsageRead.Waiting() + "."
		} else {
			t.Results += fmt.Sprintf("%s $%.0f of $%.0f spent this week.", all, sum.Spend.WeekUSD, *cap)
		}
	}
	return t
}
