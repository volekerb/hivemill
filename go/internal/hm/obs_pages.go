package hm

import (
	"fmt"
	"html/template"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The dashboard pages of `hivemill obs`: Now, Spend and Flow. Each is a plain model built from the Obs (so the numbers
// are the report's: the same SessionUsages, the same Row rules) that the template and /api/obs/* both render.

// defaultStuckLimits are the per-stage limits of "stuck" from the defaults of obs_stuck_<stage>_min, for a caller
// with no store (the summary's merge counts). The Flow page reads the configured ones (StuckLimits).
func defaultStuckLimits() map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, st := range FlowStages {
		if n, err := strconv.Atoi(Defaults["obs_stuck_"+st+"_min"]); err == nil && n > 0 {
			out[st] = time.Duration(n) * time.Minute
		}
	}
	return out
}

// stuckLimitsText names each stage's limit in stage order: "dispatched 2h 00m, gate 15m, ...".
func stuckLimitsText(limits map[string]time.Duration) string {
	var parts []string
	for _, st := range FlowStages {
		if lim, ok := limits[st]; ok {
			parts = append(parts, st+" "+dur(int64(lim.Seconds())))
		}
	}
	if len(parts) == 0 {
		return "no stage limit set"
	}
	return strings.Join(parts, ", ")
}

// FlowStages are the stages of a task, in order: the stage machine's phases under their Flow names (flowStage). A run
// sits in "held" while it waits for the owner; Flow shows that column apart.
var FlowStages = flowStages()

func flowStages() []string {
	var out []string
	for _, ph := range phaseOrder {
		if ph != "held" {
			out = append(out, flowStage(ph))
		}
	}
	return out
}

// FlowTask is one task's time per stage, from its events.
type FlowTask struct {
	Key     string           `json:"key"`
	Task    string           `json:"task"`
	Goal    string           `json:"goal,omitempty"`
	Project string           `json:"project,omitempty"`
	Machine string           `json:"machine"`
	Outcome string           `json:"outcome"`
	Stage   string           `json:"stage,omitempty"` // the stage the run is in now; empty once it finished
	Since   string           `json:"since,omitempty"`
	AgeSec  int64            `json:"age_sec,omitempty"` // seconds in the current stage
	Seconds map[string]int64 `json:"seconds"`           // stage -> seconds (the current stage counts up to now)
	Total   int64            `json:"total_sec"`
	// from the last run.long_working of the working spell the run is still in (worktime.go)
	LongPct    int   `json:"long_pct,omitempty"`    // 50 or 100: the part of the limit it passed
	WorkingSec int64 `json:"working_sec,omitempty"` // seconds in working, up to now
	LimitSec   int64 `json:"limit_sec,omitempty"`   // run_max_working_min
}

// flowOf walks the task's events through stageAfter, the stage machine the run view and Investigate use, so the
// pages agree on each stage's seconds. Flow names the build stage "dispatched" (stageKey): the agent builds; gate: it
// fixes what the gate blocked; ci: gate passed, the PR waits for (or repairs) CI; judge: the judge runs; merge: judged
// MERGE or approved by the owner, waiting for the merge; held: waiting for the owner.
func flowOf(t *ObsTask, now time.Time) FlowTask {
	f := FlowTask{Key: t.Key, Task: t.Task, Goal: t.Goal, Project: t.Project, Machine: t.Machine, Outcome: t.Row.Outcome,
		Seconds: map[string]int64{}}
	evs := append([]Event(nil), t.Events...)
	sort.SliceStable(evs, func(i, j int) bool { return evTime(evs[i]).Before(evTime(evs[j])) })
	steps, ts := make([]TraceStep, len(evs)), make([]time.Time, len(evs))
	for i, e := range evs {
		summary, _ := traceSummary(e) // the judge's verdict is in it
		steps[i], ts[i] = TraceStep{TS: e.TS, Kind: e.Event, Role: e.Role, Summary: summary}, evTime(e)
	}
	open := now
	if t.Terminal != "" { // an ended task counts no time past its last event
		open = time.Time{}
	}
	walk := stageSpans(steps, ts, "", open, nil)
	if t.live != nil {
		walk.applyCurrent(t.live, now)
	}
	for st, sec := range stageSeconds(walk.Spans) {
		f.Seconds[flowStage(st)] += sec
	}
	stage := ""
	for i, e := range evs {
		if walk.After[i] != stage {
			stage = walk.After[i]
			if e.Event != "gate.blocked" { // a blocked gate leaves the run in working; every other move ends that spell
				f.LongPct, f.WorkingSec, f.LimitSec = 0, 0, 0
			}
		}
		if e.Event == "run.long_working" {
			f.LongPct, f.LimitSec = num(e.Data["pct"]), int64(num(e.Data["limit"]))*60
			f.WorkingSec = int64(num(e.Data["minutes"]))*60 + max(0, int64(now.Sub(evTime(e)).Seconds()))
		}
	}
	if t.live != nil && walk.Stage != "build" && walk.Stage != "gate" {
		f.LongPct, f.WorkingSec, f.LimitSec = 0, 0, 0
	}
	if walk.Stage == "" || t.Terminal != "" {
		f.LongPct, f.WorkingSec, f.LimitSec = 0, 0, 0
	} else if walk.Since.IsZero() {
		f.Stage = flowStage(walk.Stage)
	} else {
		f.Stage, f.Since = flowStage(walk.Stage), walk.Since.UTC().Format(time.RFC3339)
		if now.After(walk.Since) {
			f.AgeSec = int64(now.Sub(walk.Since).Seconds())
		}
	}
	for _, s := range f.Seconds {
		f.Total += s
	}
	return f
}

// flowStage is the stage's name on the Flow page: "dispatched" for build, the stage itself otherwise.
func flowStage(stage string) string {
	if k, ok := stageKey[stage]; ok {
		return k
	}
	return stage
}

// DayCount is one bar of a per-day chart.
type DayCount struct {
	Day string `json:"day"`
	N   int    `json:"n"`
}

// FlowPage is the Flow page.
type FlowPage struct {
	Days        int            `json:"days"`
	Stages      []string       `json:"stages"`
	Tasks       []FlowTask     `json:"tasks"`
	Stuck       []FlowTask     `json:"stuck"`
	Long        []FlowTask     `json:"long_working"`     // runs past half of run_max_working_min, whatever the range
	StuckAfter  string         `json:"stuck_after"`      // the per-stage limits in words (obs_stuck_<stage>_min)
	StuckMin    map[string]int `json:"stuck_limits_min"` // the same limits in minutes, by stage
	MergedByDay []DayCount     `json:"merged_per_day"`
	Merged      int            `json:"merged"`
	PRs         int            `json:"prs"`              // tasks in the window with a PR
	Rounds2     int            `json:"prs_2plus_rounds"` // of PRs
	Banners     []string       `json:"banners"`
	// GuardBlocks counts the window's run.guard_block events by class.
	GuardBlocks map[string]int `json:"guard_blocks"`
	// Chart is the merged-per-day SVG; ChartNote says which leading days it left out.
	Chart     template.HTML `json:"-"`
	ChartNote string        `json:"-"`
	// Peak is the day with the most merges (the latest of equal days), for the chart's text summary.
	Peak DayCount `json:"-"`
	// Wider is the next longer time range in days, for the empty states; 0 when there is none.
	Wider int `json:"-"`
}

// widerRange is the next range after days: the header's ranges, then the longest one the page accepts.
func widerRange(days int) int {
	for _, d := range []int{7, 30, 90, 3650} {
		if d > days {
			return d
		}
	}
	return 0
}

// matches reports whether the project filter (empty = all) keeps the project.
func projectMatches(filter, project string) bool {
	return filter == "" || projectKey(filter) == project
}

// windowStart is midnight UTC of the first chart day, so the table, the total and the chart cover the same days.
func windowStart(now time.Time, days int) time.Time {
	n := now.UTC().AddDate(0, 0, -(days - 1))
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC).Add(-time.Nanosecond)
}

// dayList is the UTC days from days-1 ago through today, oldest first.
func dayList(now time.Time, days int) []string {
	out := make([]string, 0, days)
	for i := days - 1; i >= 0; i-- {
		out = append(out, now.UTC().AddDate(0, 0, -i).Format("2006-01-02"))
	}
	return out
}

// BuildFlow is the Flow page over the last days days and one project (empty = all), with the default stuck limits.
func (o *Obs) BuildFlow(days int, project string) *FlowPage {
	return o.BuildFlowLimits(days, project, defaultStuckLimits())
}

// BuildFlowLimits is BuildFlow with the per-stage limits of "stuck" (StuckLimits): the same rule as the Board and the
// summary, a run past its stage's limit is stuck; a stage with no limit, and a held run, never is.
func (o *Obs) BuildFlowLimits(days int, project string, limits map[string]time.Duration) *FlowPage {
	p := &FlowPage{Days: days, Stages: FlowStages, StuckAfter: stuckLimitsText(limits), StuckMin: map[string]int{},
		GuardBlocks: map[string]int{}, Wider: widerRange(days)}
	for st, lim := range limits {
		p.StuckMin[st] = int(lim / time.Minute)
	}

	perDay := map[string]int{}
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
		for _, e := range t.Events {
			if e.Event == "run.guard_block" && o.inRange(evTime(e), days) {
				class, _ := e.Data["class"].(string)
				p.GuardBlocks[class]++
			}
			if e.Event == "pr.merged" && o.inRange(evTime(e), days) {
				perDay[evTime(e).UTC().Format("2006-01-02")]++
				p.Merged++
			}
		}
		f := flowOf(t, o.Now)
		if lim, has := limits[f.Stage]; has && f.Stage != "held" && time.Duration(f.AgeSec)*time.Second > lim {
			p.Stuck = append(p.Stuck, f) // stuck now, whatever the range
		}
		if f.LongPct > 0 {
			p.Long = append(p.Long, f)
		}
		if o.inRange(parseTS(t.Last), days) {
			p.Tasks = append(p.Tasks, f)
			if t.PR != "" {
				p.PRs++
				if t.Rounds >= 2 {
					p.Rounds2++
				}
			}
		}
	}
	sort.SliceStable(p.Tasks, func(i, j int) bool { return p.Tasks[i].Total > p.Tasks[j].Total })
	sort.SliceStable(p.Stuck, func(i, j int) bool { return p.Stuck[i].AgeSec > p.Stuck[j].AgeSec })
	sort.SliceStable(p.Long, func(i, j int) bool { return p.Long[i].WorkingSec > p.Long[j].WorkingSec })
	var bars []chartBar
	list := dayList(o.rangeDay(), days)
	for _, d := range list {
		p.MergedByDay = append(p.MergedByDay, DayCount{d, perDay[d]})
		if perDay[d] >= p.Peak.N {
			p.Peak = DayCount{d, perDay[d]}
		}
		bars = append(bars, chartBar{Day: d, Vals: []float64{float64(perDay[d])}})
	}
	count := func(v float64) string { return commas(int64(v)) }
	chart, skip := barChart(bars, chartSpec{Name: "merged PRs", Whole: true, Peak: count,
		Tick: func(v, _, _ float64) string { return count(v) },
		Tip:  func(b chartBar) string { return count(b.Vals[0]) + " merged" }})
	p.Chart, p.ChartNote = chart, chartNote(list, skip, "merge")
	return p
}

// roundsBanners is the review-rounds recommendation: one line when strictly more than pct percent of PRs needed 2+
// rounds.
func (p *FlowPage) roundsBanners(pct int) []string {
	if p.PRs == 0 || p.Rounds2*100 <= pct*p.PRs {
		return []string{}
	}
	share := math.Round(100 * float64(p.Rounds2) / float64(p.PRs))
	return []string{fmt.Sprintf("%d of %d PRs (%.0f%%) needed 2+ review rounds.", p.Rounds2, p.PRs, share)}
}

// stageBanners is the largest-stage recommendation: one line when one stage holds strictly more than pct percent of
// the stage time of all tasks. It needs time in two or more stages: a lone stage is always 100%.
func (p *FlowPage) stageBanners(pct int) []string {
	sums := map[string]int64{}
	var total int64
	for _, t := range p.Tasks {
		for stage, s := range t.Seconds {
			if s > 0 {
				sums[stage] += s
				total += s
			}
		}
	}
	var top string
	for stage, s := range sums {
		if s > sums[top] || (s == sums[top] && stage < top) { // a tie names the same stage on every load
			top = stage
		}
	}
	if len(sums) < 2 || sums[top]*100 <= int64(pct)*total {
		return nil
	}
	return []string{fmt.Sprintf("%s holds %.0f of %.0f stage hours (%.0f%%).", top,
		float64(sums[top])/3600, float64(total)/3600, math.Round(100*float64(sums[top])/float64(total)))}
}

// SpendDay is the day's cost by role.
type SpendDay struct {
	Day     string  `json:"day"`
	Task    float64 `json:"task"`
	Judge   float64 `json:"judge"`
	Planner float64 `json:"planner"`
	// The day's tokens, over every role.
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_tokens"`
	CacheWrite int64 `json:"cache_write_tokens"`
}

// SpendRow is one row of the grouped table.
type SpendRow struct {
	Key        string  `json:"key"`
	Sessions   int     `json:"sessions"`
	USD        float64 `json:"usd"`
	Input      int64   `json:"input_tokens"`
	Output     int64   `json:"output_tokens"`
	CacheRead  int64   `json:"cache_read_tokens"`
	CacheWrite int64   `json:"cache_write_tokens"`
	Pending    int     `json:"cost_pending"`
	// Merged is the PRs merged in the range by the row's tasks (by goal, task, machine and project; a PR is not one
	// role's or one model's, so those rows have none). PerMergedUSD is USD over Merged, 0 with none.
	Merged       int     `json:"merged_prs"`
	PerMergedUSD float64 `json:"per_merged_pr_usd"`
	TaskKey      string  `json:"task_key,omitempty"` // by=task: the drill-in target
	GoalID       string  `json:"goal,omitempty"`     // by=goal
	Project      string  `json:"project,omitempty"`  // by=goal
	// Title is the goal's or the task's title, for rows of this factory's own goals and tasks (the server fills it).
	Title   string          `json:"title,omitempty"`
	taskID  string          // by=task: the id in its own factory DB
	origins map[string]bool // the machines whose logs hold the row's tasks
}

// SpendRole is one role's spend and the part of it that was polling.
type SpendRole struct {
	Role       string  `json:"role"`
	USD        float64 `json:"usd"`
	PollingUSD float64 `json:"polling_usd"`
	PollingPct float64 `json:"polling_pct"` // of this role's USD
}

// SpendPage is the Spend page.
type SpendPage struct {
	Days    int     `json:"days"`
	By      string  `json:"by"`
	Total   float64 `json:"usd"`
	Pending int     `json:"cost_pending"`
	// Unattributed is the part of Total from sessions that join to no task; UnattributedPct is its percent of Total.
	Unattributed        float64       `json:"unattributed_usd"`
	UnattributedPct     float64       `json:"unattributed_pct"`
	UnattributedPending int           `json:"unattributed_cost_pending"` // such sessions with no cost yet
	PollingUSD          float64       `json:"polling_usd"`
	PollingPct          float64       `json:"polling_pct"` // of Total
	Roles               []SpendRole   `json:"roles"`
	Banners             []string      `json:"banners"`
	Daily               []SpendDay    `json:"daily"`
	Rows                []SpendRow    `json:"rows"`
	Chart               template.HTML `json:"-"` // the cost-per-day SVG, empty with no cost
	// TokenChart is the tokens-per-day SVG (cache read, cache write, input and output), empty with no tokens;
	// TokenNote says which leading days it left out. Tokens is every token of the range.
	TokenChart template.HTML `json:"-"`
	TokenNote  string        `json:"-"`
	Tokens     SessUsage     `json:"tokens"`
	// ProjectModel is the cost and tokens per project and model, most cost first.
	ProjectModel []SpendPM `json:"project_model"`
	// Limits is the usage meters, the halt and today's spend against the day cap (the server fills it).
	Limits *SpendLimits `json:"limits"`
	// Waste is the last `hivemill waste` report (the server fills it).
	Waste *SpendWaste `json:"waste"`
	// TodayUSD is the cost on the current UTC date, if that date is in Daily. MergedPRs counts the PRs merged in the range and PerMergedUSD is Total over
	// it (0 with none merged). Sessions is the sum of the rows' sessions.
	TodayUSD     float64 `json:"today_usd"`
	MergedPRs    int     `json:"merged_prs"`
	PerMergedUSD float64 `json:"per_merged_pr_usd"`
	Sessions     int     `json:"sessions"`
	// ChartNote says which leading days the chart left out. Wider is the next longer time range in days, for the
	// empty state; 0 when there is none.
	ChartNote string `json:"-"`
	Wider     int    `json:"-"`
	// Polling is the polling $ by tool call (spendpolling.go). PollingNote says why it is nil, or why it is an earlier
	// read.
	Polling     *PollingReport `json:"polling"`
	PollingNote string         `json:"polling_note,omitempty"`
}

// SpendKey is one legend entry: a role, the number of its series class and its cost in the range.
type SpendKey struct {
	Role string
	N    int
	USD  float64
}

// Key is the chart's legend: every role in the fixed series order, so a role keeps its colour when another has no cost.
func (p *SpendPage) Key() []SpendKey {
	out := []SpendKey{{Role: "task"}, {Role: "judge", N: 1}, {Role: "planner", N: 2}}
	for _, d := range p.Daily {
		out[0].USD += d.Task
		out[1].USD += d.Judge
		out[2].USD += d.Planner
	}
	return out
}

// Takeaway is the chart in one sentence: the role that cost the most and the highest day, the earliest of equals.
func (p *SpendPage) Takeaway() string {
	var day string
	var top, all float64
	for _, d := range p.Daily {
		sum := d.Task + d.Judge + d.Planner
		all += sum
		if sum > top {
			day, top = d.Day, sum
		}
	}
	if day == "" {
		return "No cost in this range."
	}
	lead := p.Key()[0]
	for _, k := range p.Key()[1:] {
		if k.USD > lead.USD {
			lead = k
		}
	}
	return fmt.Sprintf("%s sessions are %.0f%% of the cost; the highest day was %s at %s.",
		strings.ToUpper(lead.Role[:1])+lead.Role[1:], 100*lead.USD/all, dayText(day, "2 Jan"), usd(top))
}

// SpendGroups are the groupings of the table.
var SpendGroups = []string{"goal", "task", "role", "model", "machine", "project"}

// spendRole is the chart series a session belongs to.
func spendRole(s *ObsSession) string {
	switch s.Role {
	case "judge", "planner":
		return s.Role
	}
	return "task"
}

// PollingHow says in one plain sentence how the polling figure is estimated (spend.Bucket.PollingCost). Polling is an
// estimate from transcripts, not measured waste, and the page says so wherever it shows the figure.
const PollingHow = "It is estimated as the full model-priced cost of every request, after the first in each session, that wrote fewer than 300 output tokens."

// pollingBanners flags a high short-output estimate: at most one line, for the factory when its share is strictly above
// pct, else for the role with the most polling $ among those above it. It names the figure an estimate and says how it
// is estimated; the numbers are unchanged.
func (p *SpendPage) pollingBanners(pct int) []string {
	over := func(polling, usd float64) bool { return usd > 0 && 100*polling-float64(pct)*usd > 1e-9 }
	line := func(share float64, of string, polling float64) []string {
		shown := fmt.Sprintf("%.0f", math.Round(share)) // %.0f alone rounds 20.5 down
		if math.Round(share) <= float64(pct) {          // never print a share that reads as not above the threshold
			shown = fmt.Sprintf("%.1f", math.Ceil(share*10)/10)
		}
		return []string{fmt.Sprintf("Session-start estimate: $%.2f (%s%% of %s).", polling, shown, of)}
	}
	if over(p.PollingUSD, p.Total) {
		return line(p.PollingPct, "spend", p.PollingUSD)
	}
	var worst *SpendRole
	for i, r := range p.Roles {
		if over(r.PollingUSD, r.USD) && (worst == nil || r.PollingUSD > worst.PollingUSD) {
			worst = &p.Roles[i]
		}
	}
	if worst == nil {
		return []string{}
	}
	return line(worst.PollingPct, worst.Role+" spend", worst.PollingUSD)
}

// BuildSpend sums the sessions that started in the window. A session's whole cost counts on its start day, as in the
// portfolio and the digest, so the total is the sum of the report's per-session costs.
func (o *Obs) BuildSpend(days int, project, by string) *SpendPage {
	if by == "agent" { // no agent identity is recorded yet: the role is the closest grouping
		by = "role"
	}
	if !slices.Contains(SpendGroups, by) {
		by = "goal"
	}
	p := &SpendPage{Days: days, By: by, Wider: widerRange(days)}

	merged := map[string]int{}  // row key -> PRs merged in the range by its tasks
	for _, t := range o.Tasks { // merged PRs in the range, counted as the Flow page counts them
		if t.Row.Eval || !projectMatches(project, t.Project) {
			continue
		}
		for _, e := range t.Events {
			if e.Event == "pr.merged" && o.inRange(evTime(e), days) {
				p.MergedPRs++
				if k := spendTaskKey(by, t); k != "" {
					merged[k]++
				}
			}
		}
	}
	pm := map[[2]string]*SpendPM{}
	byDay := map[string]*SpendDay{}
	list := dayList(o.rangeDay(), days)
	for _, d := range list {
		byDay[d] = &SpendDay{Day: d}
	}
	rows := map[string]*SpendRow{}
	roles := map[string]*SpendRole{}
	ids := make([]string, 0, len(o.Sessions))
	for id := range o.Sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := o.Sessions[id]
		at := parseTS(s.Start)
		if !o.Filter.onMachine(s.Machine) || !o.inRange(at, days) || !projectMatches(project, s.Project) {
			continue
		}
		if d := byDay[at.UTC().Format("2006-01-02")]; d != nil {
			d.Input += s.Usage.Input
			d.Output += s.Usage.Output
			d.CacheRead += s.Usage.CacheRead
			d.CacheWrite += s.Usage.CacheWrite
			switch spendRole(s) {
			case "judge":
				d.Judge += s.Usage.USD
			case "planner":
				d.Planner += s.Usage.USD
			default:
				d.Task += s.Usage.USD
			}
		}
		role := spendRole(s)
		if roles[role] == nil {
			roles[role] = &SpendRole{Role: role}
		}
		roles[role].USD += s.Usage.USD
		roles[role].PollingUSD += s.Usage.PollingUSD
		p.PollingUSD += s.Usage.PollingUSD
		t := o.Tasks[s.TaskKey]
		if t == nil {
			p.Unattributed += s.Usage.USD
		}
		var r *SpendRow
		get := func(k string) *SpendRow {
			if rows[k] == nil {
				rows[k] = &SpendRow{Key: k}
			}
			return rows[k]
		}
		switch by {
		case "task":
			r = get(or(s.TaskKey, "(no task)"))
			r.TaskKey = s.TaskKey
			if t != nil {
				r.taskID = t.Task
			}
		case "model":
			r = get(or(s.Model, "(unknown)"))
		case "machine":
			r = get(or(s.Machine, "(unknown)"))
		case "role":
			r = get(or(s.Role, "(unknown)"))
		case "project":
			r = get(or(s.Project, NoProject))
		default:
			g := ""
			if t != nil {
				g = t.Goal
			}
			r = get(or(g, "(no goal)"))
			r.GoalID, r.Project = g, or(s.Project, NoProject)
		}
		if t != nil {
			if r.origins == nil {
				r.origins = map[string]bool{}
			}
			r.origins[t.Origin] = true
		}
		r.Sessions++
		p.Sessions++
		r.USD += s.Usage.USD
		r.Input += s.Usage.Input
		r.Output += s.Usage.Output
		r.CacheRead += s.Usage.CacheRead
		r.CacheWrite += s.Usage.CacheWrite
		if !s.CostKnown {
			r.Pending++
			p.Pending++
			if t == nil {
				p.UnattributedPending++
			}
		}
		p.Total += s.Usage.USD
		p.Tokens = spendAddUsage(p.Tokens, s.Usage)
		k := [2]string{or(s.Project, NoProject), or(s.Model, "(unknown)")}
		if pm[k] == nil {
			pm[k] = &SpendPM{Project: k[0], Model: k[1]}
		}
		pm[k].Sessions++
		pm[k].USD += s.Usage.USD
		pm[k].Tokens += s.Usage.Tokens()
	}
	p.ProjectModel = spendPMList(pm)
	if p.Total > 0 {
		p.UnattributedPct = 100 * p.Unattributed / p.Total
		p.PollingPct = 100 * p.PollingUSD / p.Total
	}
	p.Roles = []SpendRole{}
	for _, name := range []string{"task", "judge", "planner"} {
		if r := roles[name]; r != nil {
			if r.USD > 0 {
				r.PollingPct = 100 * r.PollingUSD / r.USD
			}
			p.Roles = append(p.Roles, *r)
		}
	}
	var bars, toks []chartBar
	for _, d := range list {
		x := byDay[d]
		p.Daily = append(p.Daily, *x)
		bars = append(bars, chartBar{Day: d, Vals: []float64{x.Task, x.Judge, x.Planner}})
		toks = append(toks, chartBar{Day: d, Vals: []float64{float64(x.CacheRead), float64(x.CacheWrite), float64(x.Input + x.Output)}})
		if d == o.Now.UTC().Format("2006-01-02") {
			p.TodayUSD = x.Task + x.Judge + x.Planner
		}
	}
	if p.MergedPRs > 0 {
		p.PerMergedUSD = p.Total / float64(p.MergedPRs)
	}
	for k, r := range rows {
		if r.Merged = merged[k]; r.Merged > 0 {
			r.PerMergedUSD = r.USD / float64(r.Merged)
		}
		p.Rows = append(p.Rows, *r)
	}
	sort.Slice(p.Rows, func(i, j int) bool {
		if p.Rows[i].USD != p.Rows[j].USD {
			return p.Rows[i].USD > p.Rows[j].USD
		}
		return p.Rows[i].Key < p.Rows[j].Key
	})
	chart, skip := barChart(bars, chartSpec{Name: "USD per day", Tick: usdTick, Peak: usdShort, Tip: func(b chartBar) string {
		return fmt.Sprintf("%s (task %s, judge %s, planner %s)", usd(b.Vals[0]+b.Vals[1]+b.Vals[2]), usd(b.Vals[0]), usd(b.Vals[1]), usd(b.Vals[2]))
	}})
	p.Chart, p.ChartNote = chart, chartNote(list, skip, "cost")
	p.TokenChart, skip = barChart(toks, tokenChartSpec)
	p.TokenNote = chartNote(list, skip, "tokens")
	return p
}

// NowRun is a run in flight or held.
type NowRun struct {
	FlowTask
	Title    string  `json:"title,omitempty"` // this factory's own tasks
	USD      float64 `json:"usd"`
	Sessions int     `json:"sessions"`
}

// NowPlanner is a machine's planner: its newest event and what its sessions cost in the window.
type NowPlanner struct {
	Machine   string  `json:"machine"`
	Session   string  `json:"session"`
	LastEvent string  `json:"last_event"`
	LastAt    string  `json:"last_at"`
	Sessions  int     `json:"sessions"`
	USD       float64 `json:"usd"`
}

// NowAsk is the open owner questions of one project.
type NowAsk struct {
	Project string `json:"project"`
	Open    int    `json:"open"`
}

// NowPage is the Now page: what runs, what waits for the owner, the planner and the machines.
type NowPage struct {
	Running   []NowRun      `json:"running"`
	Held      []NowRun      `json:"held"`
	Asks      []NowAsk      `json:"open_asks"`
	AsksLocal bool          `json:"open_asks_local_only"`
	Planner   []NowPlanner  `json:"planner"`
	Portfolio []ProjectLine `json:"projects"`
	Machines  []sourceLine  `json:"machines"`
}

// NoMachineEvents is true when no listed machine has an event or a pulled log, so the Machines section shows one line, not a table of dashes.
func (p *NowPage) NoMachineEvents() bool {
	for _, m := range p.Machines {
		if m.Last != "" || m.Pulled != "" {
			return false
		}
	}
	return true
}

// BuildNow is the Now page for one project (empty = all). asks are this machine's open asks (local, when ok).
func (o *Obs) BuildNow(days int, project, me string, asks map[string]int, ok bool, srcs []ObsSource) *NowPage {
	p := &NowPage{AsksLocal: ok, Running: []NowRun{}, Held: []NowRun{}}
	keys := make([]string, 0, len(o.Tasks))
	for k := range o.Tasks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := o.Tasks[k]
		if t.Terminal != "" || t.Row.Eval || !projectMatches(project, t.Project) {
			continue
		}
		r := NowRun{FlowTask: flowOf(t, o.Now), USD: t.Row.USD, Sessions: len(t.Sessions)}
		switch {
		case strings.HasPrefix(t.Row.Outcome, "held"):
			p.Held = append(p.Held, r)
		default:
			p.Running = append(p.Running, r)
		}
	}
	for _, l := range [][]NowRun{p.Running, p.Held} {
		sort.SliceStable(l, func(i, j int) bool { return l[i].AgeSec > l[j].AgeSec })
	}
	all := o.OpenAsks(me, asks, ok)
	for pr, n := range all {
		if n > 0 && (project == "" || projectKeyLabel(pr) == projectKeyLabel(project)) {
			p.Asks = append(p.Asks, NowAsk{pr, n})
		}
	}
	sort.Slice(p.Asks, func(i, j int) bool { return p.Asks[i].Project < p.Asks[j].Project })
	wN := windowStart(o.Now, days)
	by := map[string]*NowPlanner{}
	var newest = map[string]time.Time{}
	ids := make([]string, 0, len(o.Sessions))
	for id := range o.Sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := o.Sessions[id]
		if s.Role != "planner" || !o.Filter.onMachine(s.Machine) {
			continue
		}
		pl := by[s.Machine]
		if pl == nil {
			pl = &NowPlanner{Machine: s.Machine}
			by[s.Machine] = pl
		}
		if parseTS(s.Start).After(wN) {
			pl.Sessions++
			pl.USD += s.Usage.USD
		}
		for _, e := range s.Events {
			if at := evTime(e); !at.Before(newest[s.Machine]) {
				newest[s.Machine] = at
				pl.Session, pl.LastEvent, pl.LastAt = s.ID, e.Event, e.TS
			}
		}
	}
	for _, pl := range by {
		pl.USD = round2(pl.USD)
		p.Planner = append(p.Planner, *pl)
	}
	sort.Slice(p.Planner, func(i, j int) bool { return p.Planner[i].Machine < p.Planner[j].Machine })
	for _, l := range o.Portfolio(days, all) {
		if project == "" || l.Project == projectKeyLabel(project) {
			p.Portfolio = append(p.Portfolio, l)
		}
	}
	listed := map[string]int{} // machine -> its row
	for _, src := range srcs {
		src.Machine = or(src.Machine, src.Label)
		row := sourceLine{ObsSource: src, Last: o.LastSeen[src.Machine]}
		i, ok := listed[src.Machine]
		switch {
		case !ok:
			listed[src.Machine] = len(p.Machines)
			p.Machines = append(p.Machines, row)
		case !p.Machines[i].Own && parseTS(src.Pulled).After(parseTS(p.Machines[i].Pulled)): // a newer copy of one machine's log
			p.Machines[i] = row
		}
	}
	for _, m := range o.Machines { // a session machine has no log of its own
		if _, ok := listed[m]; !ok {
			p.Machines = append(p.Machines, sourceLine{ObsSource: ObsSource{Label: m, Machine: m}, Last: o.LastSeen[m]})
		}
	}
	o.proofTime(p.Machines, wN)
	for i := range p.Machines {
		m := &p.Machines[i]
		m.LastAge, m.LastStale = obsFreshness(m.Last, o.Now)
		m.PulledAge, m.PulledStale = obsFreshness(m.Pulled, o.Now)
	}
	return p
}

// obsStaleAfter is the age past which a machine's newest event or pulled time is shown as "stale" on Now.
const obsStaleAfter = 30 * time.Minute

// obsFreshness is the age of ts at now, and whether it is older than obsStaleAfter; "" for a missing time.
func obsFreshness(ts string, now time.Time) (string, bool) {
	t := parseTS(ts)
	if t.IsZero() {
		return "", false
	}
	age := now.Sub(t)
	if age < 0 {
		age = 0
	}
	return dur(int64(age.Seconds())), age > obsStaleAfter
}

// proofTime fills each machine's gate proofs since from: data.machine of gate.proof_run, "local" being the writer.
func (o *Obs) proofTime(rows []sourceLine, from time.Time) {
	runs, secs := map[string]int{}, map[string]float64{}
	for _, t := range o.Tasks {
		for _, e := range t.Events {
			if e.Event != "gate.proof_run" || !evTime(e).After(from) {
				continue
			}
			m, _ := e.Data["machine"].(string)
			if m == "" || m == localMachine {
				m = t.Origin // e.Machine is the run's placement, not where the proof ran
			}
			s, _ := e.Data["seconds"].(float64)
			runs[m]++
			secs[m] += s
		}
	}
	for i := range rows {
		rows[i].Proofs, rows[i].ProofMin = runs[rows[i].Machine], round2(secs[rows[i].Machine]/60)
	}
}

// projectKeyLabel maps the filter's value to the portfolio's project label.
func projectKeyLabel(p string) string { return or(p, NoProject) }

// Top reports whether the page is a top section (now, spend, flow, machines) rather than a drill-down or a not-found page.
func (p *obsPage) Top() bool { return p.Kind == p.Section || p.Kind == "range-error" }

// Current reports whether the sidebar entry for section s is the page being shown; task and session details stay under Tasks.
func (p *obsPage) Current(s string) bool {
	return (p.Top() || p.Kind == "task" || p.Kind == "session") && p.Section == s
}

// dur is a seconds count as "1h 05m", "12m" or "40s".
func dur(sec int64) string {
	switch {
	case sec >= 3600:
		return fmt.Sprintf("%dh %02dm", sec/3600, sec%3600/60)
	case sec >= 60:
		return fmt.Sprintf("%dm", sec/60)
	}
	return fmt.Sprintf("%ds", sec)
}

// PollingHowText is PollingHow, for the page.
func (p *SpendPage) PollingHowText() string { return PollingHow }
