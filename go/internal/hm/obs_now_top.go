package hm

import (
	"fmt"
	"strings"
)

// The top of the Now page: what waits for the owner, the factory in one line, and what is worth a look. All of it
// comes from the summary (/api/obs/v1/summary), so the page and the dashboards that read the API agree.

// NowTop is the part of the Now page above its tables.
type NowTop struct {
	Lead   string
	Acts   []Need // questions and held runs: the owner acts
	Look   []Need // failed, stuck and system rows: the owner may look
	More   int    // look rows the summary did not list
	Health string
}

const nowLookShown = 8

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
	t := &NowTop{}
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
	n := len(t.Acts)
	if project == "" && sum.NeedsCount > n {
		n = sum.NeedsCount
	}
	switch n {
	case 0:
		t.Lead = "Nothing waits for you."
	case 1:
		t.Lead = "1 thing waits for you."
	default:
		t.Lead = fmt.Sprintf("%d things wait for you.", n)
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
	c := sum.Counts
	parts := []string{fmt.Sprintf("%d working, %d in CI, %d to merge, %d held.", c.Working, c.CI, c.Merge, c.Held)}
	switch p := sum.Planner; {
	case p.LostSince != "":
		parts = append(parts, "The planner session is lost.")
	case !p.On:
		parts = append(parts, "The planner is off.")
	default:
		woke := ""
		if at := parseTS(p.LastWake); !at.IsZero() && sum.Now.After(at) {
			woke = ", woke " + dur(int64(sum.Now.Sub(at).Seconds())) + " ago"
		}
		parts = append(parts, "Planner on"+woke+".")
	}
	spend := fmt.Sprintf("%d merged today, $%.0f spent today", sum.Merged.Today, sum.Spend.TodayUSD)
	if cap := sum.Budget.WeeklyCapUSD; cap != nil && *cap > 0 {
		spend += fmt.Sprintf(", $%.0f of $%.0f this week", sum.Spend.WeekUSD, *cap)
	}
	t.Health = strings.Join(append(parts, spend+"."), " ")
	return t
}
