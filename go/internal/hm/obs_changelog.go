package hm

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Changelog page (/changelog): what shipped? Merged PRs in the range, newest first, grouped by day (default) or by
// goal (?group=goal), and narrowed to one goal with ?goal=. Each entry: the task, its title, the PR, the goal, the
// project, when it merged and what it cost. A sparkline of merges per day sits on top. docs/design/obs-ui.md, "Changelog".

// changelogPage is how many entries one page shows; "Show 50 more" raises ?limit= by as many.
const changelogPage = 50

// ChangeEntry is one merged PR.
type ChangeEntry struct {
	Key       string  `json:"key"`
	Task      string  `json:"task"`
	Title     string  `json:"title,omitempty"`
	PR        string  `json:"pr,omitempty"`
	Goal      string  `json:"goal,omitempty"`
	GoalTitle string  `json:"goal_title,omitempty"`
	Project   string  `json:"project"`
	Merged    string  `json:"merged"` // RFC 3339
	USD       float64 `json:"usd"`
	Machine   string  `json:"machine"` // the machine whose log (and DB) the task is in
	Clock     string  `json:"-"`       // the merge time of day, UTC
	When      string  `json:"-"`       // the merge day and time, UTC
	Foreign   bool    `json:"-"`       // logged on another machine: its title is in that machine's DB, not here
	origin    string
	at        time.Time
}

// ChangeGroup is one day or one goal of entries.
type ChangeGroup struct {
	ID      string        `json:"id"` // the day (2006-01-02) or the goal
	Head    string        `json:"head"`
	Sub     string        `json:"sub,omitempty"` // a goal's title
	USD     float64       `json:"usd"`
	Entries []ChangeEntry `json:"entries"`
}

// ChangeGoal is a goal chip of the filter bar.
type ChangeGoal struct {
	ID string `json:"id"`
	N  int    `json:"n"`
}

// ChangelogPage is the page model.
type ChangelogPage struct {
	Days      int           `json:"days"`
	Project   string        `json:"project,omitempty"`
	By        string        `json:"group"`          // date or goal
	Goal      string        `json:"goal,omitempty"` // the goal filter
	BadGoal   string        `json:"-"`              // a ?goal= with no merged work in the range
	Goals     []ChangeGoal  `json:"goals"`
	Total     int           `json:"total"`
	USD       float64       `json:"usd"`
	Groups    []ChangeGroup `json:"groups"`
	Shown     int           `json:"shown"`
	Limit     int           `json:"-"`
	More      int           `json:"-"` // entries past the limit
	Wider     int           `json:"-"`
	Spark     template.HTML `json:"-"`
	PerDay    []DayCount    `json:"per_day"`
	PeakDay   DayCount      `json:"-"`
	Trend     string        `json:"-"` // rising, falling or steady
	Today     string        `json:"-"`
	entries   []ChangeEntry
	now       time.Time
	goalTitle map[string]string
}

// BuildChangelog is the Changelog page over the last days days and one project (empty = all); sel is the request's
// query (group, goal, limit).
func (o *Obs) BuildChangelog(days int, project string, sel url.Values) *ChangelogPage {
	p := &ChangelogPage{Days: days, Project: project, By: "date", Wider: widerRange(days), now: o.Now, Limit: changelogPage}
	if sel.Get("group") == "goal" {
		p.By = "goal"
	}
	if n, err := strconv.Atoi(sel.Get("limit")); err == nil && n > changelogPage {
		p.Limit = min(n, 5000)
	}

	perDay := map[string]int{}
	goals := map[string]int{}
	var all []ChangeEntry
	for _, t := range o.Tasks {
		at := mergedAt(t)
		if t.Row.Eval || at.IsZero() || !o.inRange(at, days) || !projectMatches(project, t.Project) {
			continue
		}
		goals[t.Goal]++
		all = append(all, ChangeEntry{Key: t.Key, Task: t.Task, PR: t.PR, Goal: t.Goal, Project: or(t.Project, NoProject),
			Merged: at.UTC().Format(time.RFC3339), USD: t.Row.USD, Machine: t.Origin, origin: t.Origin, at: at,
			Clock: at.UTC().Format("15:04"), When: at.UTC().Format("2 Jan 15:04")})
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].at.Equal(all[j].at) {
			return all[i].at.After(all[j].at)
		}
		return all[i].Key > all[j].Key
	})
	for id, n := range goals {
		if id != "" {
			p.Goals = append(p.Goals, ChangeGoal{id, n})
		}
	}
	sort.Slice(p.Goals, func(i, j int) bool { return p.Goals[i].ID < p.Goals[j].ID })
	if g := sel.Get("goal"); g != "" {
		if goals[g] == 0 {
			p.BadGoal = g
			all = nil
		} else {
			p.Goal = g
			kept := all[:0]
			for _, e := range all {
				if e.Goal == g {
					kept = append(kept, e)
				}
			}
			all = kept
		}
	}
	p.Total = len(all)
	for _, e := range all { // the sparkline counts what the page lists: the goal filter applies
		perDay[e.at.UTC().Format("2006-01-02")]++
	}
	for _, e := range all {
		p.USD += e.USD
	}
	p.USD = round2(p.USD)
	if len(all) > p.Limit {
		p.More = len(all) - p.Limit
		all = all[:p.Limit]
	}
	p.entries, p.Shown = all, len(all)
	list := dayList(o.rangeDay(), days)
	p.Today = o.Now.UTC().Format("2006-01-02")
	vals := make([]float64, len(list))
	for i, d := range list {
		p.PerDay = append(p.PerDay, DayCount{d, perDay[d]})
		vals[i] = float64(perDay[d])
		if perDay[d] >= p.PeakDay.N && perDay[d] > 0 {
			p.PeakDay = DayCount{d, perDay[d]}
		}
	}
	p.Trend = clTrend(vals)
	label := fmt.Sprintf("Merged PRs per day, last %d days, %s", days, p.Trend)
	if o.dateRange.Custom() {
		label = fmt.Sprintf("Merged PRs per day, %s to %s UTC, %s", list[0], list[len(list)-1], p.Trend)
	}
	p.Spark = clSpark(vals, label)
	return p
}

// group puts the entries under their day or their goal, newest first: a goal sorts by its newest merge.
func (p *ChangelogPage) group() {
	idx := map[string]int{}
	for _, e := range p.entries {
		id := e.at.UTC().Format("2006-01-02")
		if p.By == "goal" {
			id = e.Goal
		}
		i, ok := idx[id]
		if !ok {
			i = len(p.Groups)
			idx[id] = i
			g := ChangeGroup{ID: id, Head: p.dayHead(id)}
			if p.By == "goal" {
				g.Head, g.Sub = or(id, "No goal"), p.goalTitle[id]
			}
			p.Groups = append(p.Groups, g)
		}
		p.Groups[i].Entries = append(p.Groups[i].Entries, e)
		p.Groups[i].USD = round2(p.Groups[i].USD + e.USD)
	}
}

// dayHead names a UTC day: Today, Yesterday, else "Mon 30 Nov".
func (p *ChangelogPage) dayHead(day string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	switch day {
	case p.Today:
		return "Today"
	case p.now.UTC().AddDate(0, 0, -1).Format("2006-01-02"):
		return "Yesterday"
	}
	return t.Format("Mon 2 Jan")
}

// MoreN is how many entries "Show more" adds.
func (p *ChangelogPage) MoreN() int { return min(p.More, changelogPage) }

// NextLimit is the ?limit= of "Show more".
func (p *ChangelogPage) NextLimit() string { return strconv.Itoa(p.Limit + changelogPage) }

// trendWord compares the second half of a series with the first: rising, falling or steady.
func clTrend(vals []float64) string {
	h := len(vals) / 2
	var a, b float64
	for i, v := range vals {
		if i < h {
			a += v
		} else if i >= len(vals)-h {
			b += v
		}
	}
	switch {
	case b > a*1.2 && b-a >= 1:
		return "rising"
	case a > b*1.2 && a-b >= 1:
		return "falling"
	}
	return "steady"
}

// sparkline draws a series as a 160 by 24 polyline with a light area under it and a dot on the newest value. It repeats
// numbers the page states in words and in a table; label says the trend for a screen reader.
func clSpark(vals []float64, label string) template.HTML {
	if len(vals) < 2 {
		return ""
	}
	const w, h, pad = 160.0, 24.0, 2.0
	top := 0.0
	for _, v := range vals {
		top = math.Max(top, v)
	}
	if top == 0 {
		top = 1
	}
	step := w / float64(len(vals)-1)
	pts := make([]string, len(vals))
	var x, y float64
	for i, v := range vals {
		x, y = step*float64(i), h-pad-(h-2*pad)*v/top
		pts[i] = fmt.Sprintf("%.1f,%.1f", x, y)
	}
	esc := template.HTMLEscapeString
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg class="spark" viewBox="0 0 %.0f %.0f" width="%.0f" height="%.0f" preserveAspectRatio="none" role="img" aria-label="%s">`, w, h, w, h, esc(label))
	fmt.Fprintf(&sb, `<polygon class="area" points="0,%.0f %s %.0f,%.0f"/>`, h, strings.Join(pts, " "), w, h)
	fmt.Fprintf(&sb, `<polyline points="%s"/>`, strings.Join(pts, " "))
	fmt.Fprintf(&sb, `<circle cx="%.1f" cy="%.1f" r="2"/></svg>`, x, y)
	return template.HTML(sb.String())
}

// changelogTitles gives this factory's entries their task and goal titles with one query each. Task and goal ids are per
// factory DB, so an entry logged on another machine keeps only its id.
func (s *obsServer) changelogTitles(p *ChangelogPage) {
	me := s.r.Machine()
	p.goalTitle = map[string]string{}
	sq, err := s.r.sq()
	if err != nil {
		return
	}
	rd := s.redactor()
	tasks, _ := sq.Tasks("", "")
	titles := map[string]string{}
	for _, t := range tasks {
		titles[t.ID] = t.Title
	}
	goals, _ := sq.Goals("")
	gt := map[string]string{}
	for _, g := range goals {
		gt[g.ID] = g.Title
	}
	for i, e := range p.entries {
		if e.origin != me {
			p.entries[i].Foreign = true
			continue
		}
		p.entries[i].Title = rd.title(titles[e.Task])
		p.entries[i].GoalTitle = rd.title(gt[e.Goal])
		if e.Goal != "" && p.entries[i].GoalTitle != "" {
			p.goalTitle[e.Goal] = p.entries[i].GoalTitle
		}
	}
}

// InsQ is Q without the pairs whose value is empty, so a link drops a filter instead of setting it to nothing.
func (p *obsPage) InsQ(path string, kv ...string) string {
	keep := make([]string, 0, len(kv))
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			keep = append(keep, kv[i], kv[i+1])
		}
	}
	return p.Q(path, keep...)
}

func init() {
	obsFuncs["clGroupQ"] = func(by string) string { // the ?group= value of a grouping: none for the default (date)
		if by == "goal" {
			return by
		}
		return ""
	}
	obsFuncs["clPerPR"] = func(usd float64, n int) float64 {
		if n == 0 {
			return 0
		}
		return usd / float64(n)
	}
}
