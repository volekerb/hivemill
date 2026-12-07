package hm

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

// The Quality page (/quality): is the work getting better? Four headline numbers against the previous range, the runs
// that bounce now, rejections by source and per week, a per-project table, and the churn findings of the last waste
// report. Everything comes from the event logs (and waste.json); docs/design/obs-ui.md, "Quality".

// Rejection sources, in the page's fixed order. Each is one kind of event of a task:
//   - gate: gate.blocked, the Stop gate sent the session back;
//   - ci: ci.red, the PR's checks went red;
//   - judge: judge.verdict with REJECT (HOLD waits for the owner and is not a rejection);
//   - review: review.findings with one or more findings, the review pass sent findings back.
var qualitySources = []struct{ Key, Name, What, Waste string }{
	{"gate", "Gate", "the Stop gate blocked the session (gate.blocked)", WasteGateChurn},
	{"ci", "CI", "the PR's checks went red (ci.red)", WasteCIChurn},
	{"judge", "Judge", "the judge answered REJECT (judge.verdict)", WasteReviewChurn},
	{"review", "Review", "the review pass raised findings (review.findings)", ""},
}

// rejectionOf names the source of a rejection event; "" when the event is not one.
func rejectionOf(e Event) string {
	switch e.Event {
	case "gate.blocked":
		return "gate"
	case "ci.red":
		return "ci"
	case "judge.verdict":
		if v, _ := e.Data["verdict"].(string); strings.EqualFold(v, "reject") {
			return "judge"
		}
	case "review.findings":
		if num(e.Data["count"]) > 0 {
			return "review"
		}
	}
	return ""
}

// QualityTile is one headline number: its value (or the gauge), what it counts, and its change against the previous range.
type QualityTile struct {
	Label string        `json:"label"`
	Value string        `json:"value"`
	Gauge template.HTML `json:"-"`
	Sub   string        `json:"sub,omitempty"`   // what the value is made of
	Delta string        `json:"delta,omitempty"` // "down 0.25 vs the previous 30 days, better"
	Class string        `json:"-"`               // "ok" when the change is for the better
}

// QualityBounce is an open run that failed the same check more than once.
type QualityBounce struct {
	Key      string         `json:"key"`
	Task     string         `json:"task"`
	Project  string         `json:"project"`
	Machine  string         `json:"machine"`
	By       map[string]int `json:"by_source"`
	Total    int            `json:"total"`
	Attempts int            `json:"attempts"`
	Last     string         `json:"last"` // the newest rejection
	Waste    []WasteFinding `json:"waste,omitempty"`
}

// QualitySource is one row of "Rejections by source".
type QualitySource struct {
	Key   string  `json:"key"`
	Name  string  `json:"name"`
	What  string  `json:"what"`
	N     int     `json:"n"`
	Share float64 `json:"share_pct"`
	Waste string  `json:"waste_kind,omitempty"` // the waste finding kind that explains churn of this source
	Churn int     `json:"churn_findings"`       // findings of that kind in the last waste report
	USD   float64 `json:"churn_usd"`
}

// QualityProject is one row of the per-project table.
type QualityProject struct {
	Project    string   `json:"project"`
	Merged     int      `json:"merged"`
	FirstTry   int      `json:"first_try"`
	FirstPct   *float64 `json:"first_try_pct"`
	Rejections int      `json:"rejections"` // gate and judge, in the range
	PerMerged  *float64 `json:"rejections_per_merged"`
	CIPer      *float64 `json:"ci_rounds_per_pr"`
	MedianSec  *int64   `json:"median_to_merge_sec"`
	ci         int
	hours      []float64
}

// QualityPage is the page model.
type QualityPage struct {
	Days       int              `json:"days"`
	Project    string           `json:"project,omitempty"`
	Wider      int              `json:"-"`
	Merged     int              `json:"merged"`
	Tiles      []QualityTile    `json:"tiles"`
	Bouncing   []QualityBounce  `json:"bouncing"`
	Sources    []QualitySource  `json:"sources"`
	Rejections int              `json:"rejections"`
	Weeks      []DayCount       `json:"weeks"` // Monday (UTC) and the rejections of its week, oldest first
	WeekPeak   DayCount         `json:"-"`
	WeekTotal  int              `json:"-"`
	Chart      template.HTML    `json:"-"`
	Projects   []QualityProject `json:"projects"`
	Sort, Dir  string           `json:"-"`
	Churn      []WasteFinding   `json:"churn"`
	NoPrev     bool             `json:"-"`                  // nothing merged in the previous range: the tiles show no change
	WasteAt    string           `json:"waste_at,omitempty"` // when the last waste report was written; "" without one
	WasteAge   string           `json:"-"`
	WasteStale bool             `json:"-"`
	byTask     map[string][]WasteFinding
	sel        url.Values
}

// qualityWindow is the numbers of one range: the headline tiles are this range against the one before it.
type qualityWindow struct {
	merged, gateJudge, ci int
	hours                 []float64
}

func (w qualityWindow) perMerged() *float64 { return qlRatio(w.gateJudge, w.merged) }
func (w qualityWindow) ciPer() *float64     { return qlRatio(w.ci, w.merged) }
func (w qualityWindow) median() *int64      { return qlMedianSec(w.hours) }

func qlRatio(a, b int) *float64 {
	if b == 0 {
		return nil
	}
	v := float64(a) / float64(b)
	return &v
}

// medianSec is the median of hours, in seconds; nil for none.
func qlMedianSec(hours []float64) *int64 {
	if len(hours) == 0 {
		return nil
	}
	h := append([]float64(nil), hours...)
	sort.Float64s(h)
	m := h[len(h)/2]
	if len(h)%2 == 0 {
		m = (h[len(h)/2-1] + h[len(h)/2]) / 2
	}
	s := int64(math.Round(m * 3600))
	return &s
}

// mergedAt is when the task's PR merged; zero when it did not.
func mergedAt(t *ObsTask) time.Time { return parseTS(t.Row.merged) }

// weekOf is the Monday (UTC) of t's week, as 2006-01-02.
func qlWeekOf(t time.Time) string {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7)).Format("2006-01-02")
}

// qualityWeeks is how many weeks the weekly chart shows for a range of days: at least 12, at most 52.
func qualityWeeks(days int) int { return min(52, max(12, (days+6)/7)) }

// BuildQuality is the Quality page over the last days days and one project (empty = all). waste is the last waste
// report (nil: none); me is this machine, whose task ids the report names.
func (o *Obs) BuildQuality(days int, project string, waste *WasteReport, me string, sel url.Values) *QualityPage {
	p := &QualityPage{Days: days, Project: project, Wider: widerRange(days), sel: sel, byTask: map[string][]WasteFinding{}}
	start := o.rangeStart(days)
	prevStart := start.AddDate(0, 0, -days)
	p.loadWaste(waste, o.Now)
	weeks := qualityWeeks(days)
	firstWeek := qlWeekOf(o.rangeDay().UTC().AddDate(0, 0, -7*(weeks-1)))
	perWeek := map[string]int{}
	by := map[string]int{}
	projects := map[string]*QualityProject{}
	var cur, prev qualityWindow
	keys := make([]string, 0, len(o.Tasks))
	for k := range o.Tasks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := o.Tasks[k]
		if t.Row.Eval || !projectMatches(project, t.Project) {
			continue
		}
		pname := or(t.Project, NoProject)
		pr := projects[pname]
		if pr == nil {
			pr = &QualityProject{Project: pname}
			projects[pname] = pr
		}
		attempts := 1
		var all map[string]int
		var last string
		for _, e := range t.Events {
			if e.Event == "task.retried" {
				attempts++
			}
			src := rejectionOf(e)
			if src == "" {
				continue
			}
			if all == nil {
				all = map[string]int{}
			}
			all[src]++
			last = e.TS
			at := evTime(e)
			if w := qlWeekOf(at); w >= firstWeek && o.beforeRangeEnd(at) {
				perWeek[w]++
			}
			gj := src == "gate" || src == "judge"
			switch {
			case o.inRange(at, days):
				by[src]++
				if gj {
					cur.gateJudge++
					pr.Rejections++
				}
			case at.After(prevStart) && !at.After(start) && gj:
				prev.gateJudge++
			}
		}
		if m := mergedAt(t); !m.IsZero() {
			w := &prev
			if o.inRange(m, days) {
				w = &cur
				pr.Merged++
				pr.ci += t.Row.CIRounds
				if mergedFirstTry(t) {
					pr.FirstTry++
				}
				if t.Row.HoursToMerge != nil {
					pr.hours = append(pr.hours, *t.Row.HoursToMerge)
				}
			}
			if m.After(prevStart) && o.beforeRangeEnd(m) {
				w.merged++
				w.ci += t.Row.CIRounds
				if t.Row.HoursToMerge != nil {
					w.hours = append(w.hours, *t.Row.HoursToMerge)
				}
			}
		} else if t.Terminal == "" && repeated(all) {
			b := QualityBounce{Key: t.Key, Task: t.Task, Project: pname, Machine: t.Machine, By: all, Attempts: attempts, Last: last}
			for _, n := range all {
				b.Total += n
			}
			if t.Origin == me {
				b.Waste = p.byTask[t.Task]
			}
			p.Bouncing = append(p.Bouncing, b)
		}
	}
	sort.SliceStable(p.Bouncing, func(i, j int) bool {
		if p.Bouncing[i].Total != p.Bouncing[j].Total {
			return p.Bouncing[i].Total > p.Bouncing[j].Total
		}
		return p.Bouncing[i].Last > p.Bouncing[j].Last
	})
	p.Merged, p.NoPrev = cur.merged, prev.merged == 0
	// the first-try tile is the shared number (obs_firsttry.go), so Home and Quality agree
	inPrev := func(m time.Time) bool { return m.After(prevStart) && o.beforeRangeEnd(m) && !o.inRange(m, days) }
	p.tiles(cur, prev, o.FirstTryRate(days, project), o.firstTryWhere(project, inPrev))
	for _, s := range qualitySources {
		p.Rejections += by[s.Key]
	}
	for _, s := range qualitySources {
		row := QualitySource{Key: s.Key, Name: s.Name, What: s.What, N: by[s.Key], Waste: s.Waste}
		if p.Rejections > 0 {
			row.Share = math.Round(1000*float64(row.N)/float64(p.Rejections)) / 10
		}
		for _, f := range p.Churn {
			if f.Kind == s.Waste {
				row.Churn++
				row.USD += f.USD
			}
		}
		p.Sources = append(p.Sources, row)
	}
	var bars []chartBar
	for i := weeks - 1; i >= 0; i-- {
		w := qlWeekOf(o.rangeDay().UTC().AddDate(0, 0, -7*i))
		p.Weeks = append(p.Weeks, DayCount{w, perWeek[w]})
		p.WeekTotal += perWeek[w]
		if perWeek[w] >= p.WeekPeak.N {
			p.WeekPeak = DayCount{w, perWeek[w]}
		}
		bars = append(bars, chartBar{Day: w, Vals: []float64{float64(perWeek[w])}})
	}
	count := func(v float64) string { return commas(int64(v)) }
	p.Chart, _ = barChart(bars, chartSpec{Name: "rejections per week", Whole: true, Peak: count,
		Tick: func(v, _, _ float64) string { return count(v) },
		Tip: func(b chartBar) string {
			return fmt.Sprintf("week starting %s, %s", dayText(b.Day, "2 Jan"), plural(int(b.Vals[0]), "rejection", "rejections"))
		}})
	for _, pr := range projects {
		if pr.Merged == 0 && pr.Rejections == 0 {
			continue
		}
		w := qualityWindow{merged: pr.Merged, gateJudge: pr.Rejections, ci: pr.ci, hours: pr.hours}
		pr.FirstPct, pr.PerMerged, pr.CIPer, pr.MedianSec = FirstTry{First: pr.FirstTry, Merged: pr.Merged}.Rate(), w.perMerged(), w.ciPer(), w.median()
		p.Projects = append(p.Projects, *pr)
	}
	p.sortProjects(sel.Get("sort"), sel.Get("dir"))
	return p
}

// repeated reports whether one source sent the run back twice or more: a run that bounces, not one that failed once.
func repeated(by map[string]int) bool {
	for _, n := range by {
		if n >= 2 {
			return true
		}
	}
	return false
}

// loadWaste keeps the churn findings of the last waste report: the ones that explain why work went round again.
func (p *QualityPage) loadWaste(rep *WasteReport, now time.Time) {
	if rep == nil {
		return
	}
	p.WasteAt = rep.At
	if at, err := time.Parse(time.RFC3339, rep.At); err == nil {
		p.WasteAge = dur(int64(math.Max(0, now.Sub(at).Seconds())))
		p.WasteStale = now.Sub(at) > 24*time.Hour
	}
	for _, f := range rep.Findings {
		if f.Kind == WasteCIChurn || f.Kind == WasteReviewChurn || f.Kind == WasteGateChurn {
			p.Churn = append(p.Churn, f)
			p.byTask[f.Subject] = append(p.byTask[f.Subject], f)
		}
	}
	sort.SliceStable(p.Churn, func(i, j int) bool { return p.Churn[i].USD > p.Churn[j].USD })
}

// tiles are the four headline numbers, each against the previous range of the same length.
func (p *QualityPage) tiles(cur, prev qualityWindow, ft, ftPrev FirstTry) {
	vs := fmt.Sprintf("vs the previous %d days", p.Days)
	// delta words the change of a number where lower (or higher) is better; nil on either side: no comparison.
	delta := func(c, q *float64, lowerBetter bool, f func(float64) string) (string, string) {
		if c == nil || q == nil { // the page says once that there is nothing to compare with
			return "", ""
		}
		d := *c - *q
		if math.Abs(d) < 1e-9 {
			return "same as the previous " + fmt.Sprint(p.Days) + " days", ""
		}
		word, better := "up", d > 0 != lowerBetter
		if d < 0 {
			word = "down"
		}
		if better {
			return fmt.Sprintf("%s %s %s, better", word, f(math.Abs(d)), vs), "ok"
		}
		return fmt.Sprintf("%s %s %s, worse", word, f(math.Abs(d)), vs), ""
	}
	two := func(v float64) string { return fmt.Sprintf("%.2f", v) }
	pts := func(v float64) string { return fmt.Sprintf("%.0f pts", v) }
	secs := func(v float64) string { return dur(int64(v)) }
	asF := func(s *int64) *float64 {
		if s == nil {
			return nil
		}
		f := float64(*s)
		return &f
	}
	first := QualityTile{Label: "First-try merge rate", Value: ft.Text(), Sub: "no merged PR in this range"}
	if v := ft.Rate(); v != nil {
		first.Sub = fmt.Sprintf("%d of %d merged PRs", ft.First, ft.Merged)
		first.Gauge = qualityGauge(float64(ft.Whole()))
		switch { // the gauge's colour in a word
		case *v < 50:
			first.Sub += " · below 50%"
		case *v < 75:
			first.Sub += " · below 75%"
		default:
			first.Sub += " · 75% or more"
		}
	}
	first.Sub += " · " + FirstTryDefinition
	first.Delta, first.Class = delta(ft.Rate(), ftPrev.Rate(), false, pts)
	rej := QualityTile{Label: "Rejections per merged PR", Value: qlFp(cur.perMerged()), Sub: fmt.Sprintf("%d gate and judge, %d merged", cur.gateJudge, cur.merged)}
	rej.Delta, rej.Class = delta(cur.perMerged(), prev.perMerged(), true, two)
	med := QualityTile{Label: "Dispatch to merge, median", Value: "-", Sub: plural(len(cur.hours), "merged PR", "merged PRs")}
	if m := cur.median(); m != nil {
		med.Value = dur(*m)
	}
	med.Delta, med.Class = delta(asF(cur.median()), asF(prev.median()), true, secs)
	ci := QualityTile{Label: "CI rounds per PR", Value: qlFp(cur.ciPer()), Sub: fmt.Sprintf("%s over %s", plural(cur.ci, "red round", "red rounds"), plural(cur.merged, "merged PR", "merged PRs"))}
	ci.Delta, ci.Class = delta(cur.ciPer(), prev.ciPer(), true, two)
	p.Tiles = []QualityTile{first, rej, med, ci}
}

// fpOr is a ratio with two decimals, or "-" when there is none.
func qlFp(v *float64) string { return fp(v) }

// qualityGauge is the half-arc gauge of the first-try merge rate (pct 0 to 100): green from 75%, amber from 50%, red
// below. The number sits in the middle as text; the tile's sub-line says what it is made of.
func qualityGauge(pct float64) template.HTML {
	f := math.Max(0, math.Min(100, pct)) / 100
	class := "gauge"
	switch {
	case pct < 50:
		class += " is-bad"
	case pct < 75:
		class += " is-warn"
	}
	const cx, cy, r = 48.0, 48.0, 40.0
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg class="%s" viewBox="0 0 96 56" width="96" height="56" role="img" aria-label="First-try merge rate %.0f%%">`, class, pct)
	fmt.Fprintf(&sb, `<path class="track" d="M%.0f %.0fA%.0f %.0f 0 0 1 %.0f %.0f"/>`, cx-r, cy, r, r, cx+r, cy)
	if f > 0 {
		x, y := cx-r*math.Cos(math.Pi*f), cy-r*math.Sin(math.Pi*f)
		fmt.Fprintf(&sb, `<path class="val" d="M%.0f %.0fA%.0f %.0f 0 0 1 %.1f %.1f"/>`, cx-r, cy, r, r, x, y)
	}
	fmt.Fprintf(&sb, `<text x="%.0f" y="%.0f">%.0f%%</text></svg>`, cx, cy-2, pct)
	return template.HTML(sb.String())
}

// qualitySorts are the per-project table's sortable columns and the direction of a first click.
var qualitySorts = map[string]string{"project": "asc", "merged": "desc", "first": "desc", "rejections": "desc", "rate": "desc", "ci": "desc", "median": "desc"}

// sortProjects orders the per-project table by a column from the URL (default: merged, most first). A missing value
// sorts last whatever the direction, so "-" never leads a column.
func (p *QualityPage) sortProjects(col, dir string) {
	if qualitySorts[col] == "" {
		col, dir = "merged", "desc"
	}
	if dir != "asc" && dir != "desc" {
		dir = qualitySorts[col]
	}
	p.Sort, p.Dir = col, dir
	f := func(v *float64) (float64, bool) {
		if v == nil {
			return 0, false
		}
		return *v, true
	}
	key := func(r QualityProject) (float64, bool) {
		switch col {
		case "merged":
			return float64(r.Merged), true
		case "first":
			return f(r.FirstPct)
		case "rejections":
			return float64(r.Rejections), true
		case "rate":
			return f(r.PerMerged)
		case "ci":
			return f(r.CIPer)
		case "median":
			if r.MedianSec == nil {
				return 0, false
			}
			return float64(*r.MedianSec), true
		}
		return 0, true
	}
	sort.SliceStable(p.Projects, func(i, j int) bool {
		a, b := p.Projects[i], p.Projects[j]
		if col == "project" {
			if dir == "asc" {
				return a.Project < b.Project
			}
			return a.Project > b.Project
		}
		x, okx := key(a)
		y, oky := key(b)
		switch {
		case okx != oky:
			return okx
		case x == y:
			return a.Project < b.Project
		case dir == "asc":
			return x < y
		}
		return x > y
	})
}

// SortCol is a sortable head of the per-project table: its link (a click on the sorted column flips it) and its
// aria-sort ("" when the table is not sorted by it).
type QualitySortCol struct {
	Key, Label, Href, Aria string
	Num                    bool
}

// ProjectCols are the per-project table's heads.
func (p *obsPage) QualityCols() []QualitySortCol {
	q := p.QualityPg
	if q == nil {
		return nil
	}
	heads := []struct {
		k, label string
		num      bool
	}{{"project", "project", false}, {"merged", "merged", true}, {"first", "first try", true}, {"rejections", "gate and judge rejections", true},
		{"rate", "per merged PR", true}, {"ci", "CI rounds per PR", true}, {"median", "median to merge", true}}
	out := make([]QualitySortCol, 0, len(heads))
	for _, h := range heads {
		dir := qualitySorts[h.k]
		c := QualitySortCol{Key: h.k, Label: h.label, Num: h.num}
		if q.Sort == h.k {
			c.Aria = map[string]string{"asc": "ascending", "desc": "descending"}[q.Dir]
			dir = map[string]string{"asc": "desc", "desc": "asc"}[q.Dir]
		}
		c.Href = p.Q("/quality", "sort", h.k, "dir", dir) + "#q-projects"
		out = append(out, c)
	}
	return out
}

// pctOr is a share as a whole percent, or "-".
func qlPct(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", *v)
}

// durOr is a duration in seconds, or "-".
func qlDur(v *int64) string {
	if v == nil {
		return "-"
	}
	return dur(*v)
}

// wasteKindName is a churn kind in words.
func wasteKindName(kind string) string {
	switch kind {
	case WasteCIChurn:
		return "CI churn"
	case WasteReviewChurn:
		return "Judge churn"
	case WasteGateChurn:
		return "Gate churn"
	}
	return kind
}

// SourceN is a bouncing run's count for one source, for the template.
func (b QualityBounce) SourceN(key string) int { return b.By[key] }

// insightsPage fills the Quality or the Changelog page; for an /api/ path it returns the JSON answer instead (nil: render).
func (s *obsServer) insightsPage(p *obsPage, o *Obs, path string) any {
	switch path {
	case "/quality", "/api/obs/quality":
		p.Kind, p.Section, p.Title = "quality", "quality", "Quality"
		p.QualityPg = o.BuildQuality(p.Days, p.PFilter, s.r.Env.LoadWaste(), s.r.Machine(), p.Sel)
		if path != "/quality" {
			return map[string]any{"now": o.Now, "filter": p.F, "project": p.PFilter, "range": p.Range, "usage_read": o.UsageRead, "quality": p.QualityPg}
		}
	case "/changelog", "/api/obs/changelog":
		p.Kind, p.Section, p.Title = "changelog", "changelog", "Changelog"
		p.ChangesPg = o.BuildChangelog(p.Days, p.PFilter, p.Sel)
		s.changelogTitles(p.ChangesPg)
		p.ChangesPg.group()
		if path != "/changelog" {
			return map[string]any{"now": o.Now, "filter": p.F, "project": p.PFilter, "range": p.Range, "usage_read": o.UsageRead, "changelog": p.ChangesPg}
		}
	}
	return nil
}

// insightKeys are the query values of the Quality and Changelog pages that a theme switch, a reset and the filter form
// keep, so a shared or reloaded link shows the same view.
var insightKeys = []string{"goal", "group", "sort", "dir"}

// Keep is the page's own query values for the filter form's hidden fields.
func (p *obsPage) Keep() []struct{ K, V string } {
	if p.Kind != "quality" && p.Kind != "changelog" && p.Kind != "flow" {
		return nil
	}
	var out []struct{ K, V string }
	keys := insightKeys
	if p.Kind == "flow" {
		keys = append([]string{"view", "status", "stage"}, keys...)
	}
	for _, k := range keys {
		if v := p.Sel.Get(k); v != "" {
			out = append(out, struct{ K, V string }{k, v})
		}
	}
	return out
}

// The template helpers of the Quality and Changelog pages.
func init() {
	obsFuncs["insDay"] = dayText
	obsFuncs["qlPct"] = qlPct
	obsFuncs["qlDur"] = qlDur
	obsFuncs["qlWasteKind"] = wasteKindName
}
