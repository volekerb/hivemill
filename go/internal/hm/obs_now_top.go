package hm

import (
	"fmt"
	"strconv"
)

// The top of the Overview page: the factory in one sentence and a few numbers, then four tabs. What waits for the
// owner and what is worth a look come from the summary (/api/obs/v1/summary), so the page and the dashboards that
// read the API agree.

// NowTop is the Overview's status header and the rows of its first two tabs.
type NowTop struct {
	Lead       string        // one sentence: what waits for the owner and how much is in progress
	Needs      int           // what waits for the owner
	Counts     SummaryCounts // runs per stage
	Planner    string        // "on, woke 3m ago", "off" or "session lost"
	PlannerBad bool          // the planner is off or lost
	Spent      float64       // spend today, $
	Results    string        // merges today and the week's spend against its cap
	Acts       []Need        // questions and held runs: the owner acts
	Look       []Need        // failed, stuck and system rows: the owner may look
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
	Href string
}

// LookRows adds the task links, which keep the page's filters.
func (p *obsPage) LookRows(ns []Need) []LookRow {
	out := make([]LookRow, len(ns))
	for i, n := range ns {
		out[i].Need = n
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
	for _, l := range p.NowPg.Portfolio {
		if l.Project == "all" {
			merged = l.Merged
		}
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
	c := sum.Counts
	t := &NowTop{Counts: c, Spent: sum.Spend.TodayUSD}
	for _, n := range sum.NeedsYou {
		if project != "" && n.Project != "" && or(n.Project, NoProject) != project {
			continue
		}
		if n.Act {
			t.Acts = append(t.Acts, n)
		} else {
			t.Look = append(t.Look, n)
		}
	}
	t.Needs = len(t.Acts)
	if project == "" && sum.NeedsCount > t.Needs {
		t.Needs = sum.NeedsCount
	}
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
	t.Results = fmt.Sprintf("%d merged today, %d waiting to merge.", sum.Merged.Today, c.Merge)
	if cap := sum.Budget.WeeklyCapUSD; cap != nil && *cap > 0 {
		if sum.Spend.UsageRead.Pending() {
			t.Results += " Weekly spend is incomplete: " + sum.Spend.UsageRead.Waiting() + "."
		} else {
			t.Results += fmt.Sprintf(" $%.0f of $%.0f spent this week.", sum.Spend.WeekUSD, *cap)
		}
	}
	return t
}
