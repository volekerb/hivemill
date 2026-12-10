package hm

import (
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The Goals page (/goals) and a goal's page (/goal?g=). The index lists open and done goals with their progress
// (tasks merged, active, failed), cost and what waits for the reader; the detail page shows a goal's state, intent,
// success criteria, what blocks it, its cost and time, its tasks and the machines and teams on it. Goals come from
// this factory's DB and from the logs (a goal only another machine ran has no title here). Design:
// docs/design/obs-ui.md, "Goals".

// GoalRow is one goal of the index.
type GoalRow struct {
	ID       string  `json:"id"`
	Title    string  `json:"title,omitempty"`
	Project  string  `json:"project,omitempty"`
	Status   string  `json:"status"` // the DB's status; "" for a goal only the logs know
	Priority int     `json:"priority,omitempty"`
	HasPrio  bool    `json:"-"`
	Total    int     `json:"tasks"`
	Merged   int     `json:"merged"`
	Active   int     `json:"active"` // open: waiting, working, in CI, to merge
	Queued   int     `json:"queued"`
	Failed   int     `json:"failed"`
	USD      float64 `json:"usd"`
	Tokens   int64   `json:"tokens"`
	Needs    int     `json:"needs_you"`
	CritN    int     `json:"criteria"`
	CritMet  int     `json:"criteria_met"`
	Tagged   bool    `json:"-"` // a task names a criterion ([SCn]), so "met" can be told
	Last     string  `json:"last,omitempty"`
	Done     bool    `json:"done"`
	Href     string  `json:"-"`
	CostText string  `json:"-"` // the index's cost cell: its table's template holds the rows, not the page
}

// goalStatuses are the DB's goal states, in the order open goals sort.
var goalStatuses = []struct{ ID, Label, Tone string }{{"active", "Active", ""}, {"planning", "Planning", ""},
	{"proposed", "Proposed", ""}, {"blocked", "Blocked", "bad"}, {"done", "Done", "ok"}, {"cancelled", "Cancelled", ""}}

func goalRank(status string) int {
	for i, x := range goalStatuses {
		if x.ID == status {
			return i
		}
	}
	return len(goalStatuses)
}

// StateLabel is the goal's state word.
func (g GoalRow) StateLabel() string {
	for _, x := range goalStatuses {
		if x.ID == g.Status {
			return x.Label
		}
	}
	if g.Done {
		return "Done"
	}
	return "Active"
}

// Tone is the state chip's class.
func (g GoalRow) Tone() string {
	for _, x := range goalStatuses {
		if x.ID == g.Status {
			return x.Tone
		}
	}
	if g.Done {
		return "ok"
	}
	return ""
}

// critTag is a task title's criterion tag: "[SC1, SC3] Title".
var critTag = regexp.MustCompile(`^\[(SC\d+(?:\s*,\s*SC\d+)*)\]`)

// taskCrits is the criteria a task title names.
func taskCrits(title string) []int {
	m := critTag.FindStringSubmatch(title)
	if m == nil {
		return nil
	}
	var out []int
	for _, x := range strings.Split(m[1], ",") {
		if n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(x), "SC")); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// GoalCrit is one success criterion.
type GoalCrit struct {
	N      int
	Text   string
	Met    bool
	Tagged bool // a task names it
	Tasks  []string
}

// critLead is a criterion line's lead: a bullet, then "SC2:" or "2." or "2)".
var critLead = regexp.MustCompile(`^(?:[-*]\s+)?(?:\[?SC(\d+)\]?[:.)]?\s+|(\d+)[.)]\s+)?`)

// goalCriteria splits a goal's success criteria into items: numbered items, else one per line.
func goalCriteria(text string) []GoalCrit {
	var out []GoalCrit
	if cs := Criteria(text); len(cs) > 1 {
		for _, c := range cs {
			out = append(out, GoalCrit{N: c.ID, Text: strings.TrimSpace(c.Text)})
		}
		return out
	}
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		m := critLead.FindStringSubmatch(l)
		body := strings.TrimSpace(l[len(m[0]):])
		if body == "" {
			continue
		}
		n := len(out) + 1
		if x, err := strconv.Atoi(m[1] + m[2]); err == nil {
			n = x
		}
		out = append(out, GoalCrit{N: n, Text: body})
	}
	return out
}

// criteriaMet marks each criterion: met when every task that names it, cancelled ones aside, is done, and one does.
func criteriaMet(crits []GoalCrit, tasks []Task) []GoalCrit {
	for i := range crits {
		c := &crits[i]
		live, done := 0, 0
		for _, t := range tasks {
			for _, n := range taskCrits(t.Title) {
				if n != c.N {
					continue
				}
				c.Tagged = true
				c.Tasks = append(c.Tasks, t.ID)
				if t.Status != "cancelled" {
					live++
					if t.Status == "done" {
						done++
					}
				}
			}
		}
		c.Met = live > 0 && live == done
	}
	return crits
}

// askGoal is the goal a question is about: its own, else its task's (the DB's, else the logs').
func (d *workData) askGoal(a Ask) string {
	if a.Goal != "" || a.Task == "" {
		return a.Goal
	}
	if t, ok := d.tasks[a.Task]; ok {
		return t.Goal
	}
	key := TaskKey(d.me, a.Task)
	for _, r := range d.rows {
		if r.Key == key {
			return r.Goal
		}
	}
	return ""
}

// goalTasks is a goal's tasks in this factory's DB, by id.
func (d *workData) goalTasks(goal string) []Task {
	var out []Task
	for _, t := range d.tasks {
		if t.Goal == goal {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return idNum(out[i].ID) < idNum(out[j].ID) })
	return out
}

// goalRows is one row per goal of the DB and of the logs, with its tasks counted. Only this factory's own goals have
// a title and a status: goal ids are per factory DB.
func (d *workData) goalRows(p *obsPage) map[string]*GoalRow {
	by := map[string]*GoalRow{}
	get := func(id string) *GoalRow {
		g := by[id]
		if g == nil {
			g = &GoalRow{ID: id, Href: p.Q("/goal", "g", id)}
			by[id] = g
		}
		return g
	}
	for id, x := range d.goals {
		g := get(id)
		g.Title, g.Project, g.Status, g.Last = d.rd.title(x.Title), x.Project, x.Status, x.Updated
		g.Priority, g.HasPrio = x.Priority, x.Priority > 0
		crits := criteriaMet(goalCriteria(x.Criteria), d.goalTasks(id))
		g.CritN = len(crits)
		for _, c := range crits {
			g.Tagged = g.Tagged || c.Tagged
			if c.Met {
				g.CritMet++
			}
		}
	}
	waits := map[string]bool{}
	for _, r := range d.rows {
		if r.Goal == "" {
			continue
		}
		g := get(r.Goal)
		g.Project = or(g.Project, r.Project)
		g.Total++
		g.USD += r.USD
		g.Tokens += r.Tokens
		switch st := stateOf(r.State); {
		case r.State == "merged":
			g.Merged++
		case r.State == "failed":
			g.Failed++
		case r.State == "queued":
			g.Queued++
		case st.Open:
			g.Active++
		}
		if r.State == "waiting" {
			g.Needs++
			waits[r.Key] = true
		}
		if r.Updated > g.Last {
			g.Last = r.Updated
		}
	}
	for _, a := range d.asks { // a question that no waiting task carries
		goal := d.askGoal(a)
		if goal == "" || (a.Task != "" && waits[TaskKey(d.me, a.Task)]) {
			continue
		}
		get(goal).Needs++
	}
	for _, g := range by {
		g.USD = round2(g.USD)
		switch g.Status {
		case "done", "cancelled":
			g.Done = true
		case "":
			g.Done = g.Active+g.Queued == 0 && g.Needs == 0
		}
	}
	return by
}

// GoalsPage is /goals.
type GoalsPage struct {
	Any       bool
	Chips     []TaskChip
	Show      string // "" (all) | needs | open | done
	Open      []GoalRow
	Done      []GoalRow
	ShowOpen  bool
	ShowDone  bool
	TasksHref string
}

// goalsPage builds /goals; show (needs, open, done) picks the goals listed, project the page's project filter.
func (s *obsServer) goalsPage(o *Obs, p *obsPage, q url.Values) *GoalsPage {
	d := s.work(o, p)
	gp := &GoalsPage{TasksHref: p.Q("/tasks")}
	for _, x := range []string{"needs", "open", "done"} {
		if q.Get("show") == x {
			gp.Show = x
		}
	}
	var all []GoalRow
	for _, g := range d.goalRows(p) {
		if projectMatches(p.PFilter, g.Project) {
			g.CostText = p.UsageRead.Cost(g.USD)
			all = append(all, *g)
		}
	}
	gp.Any = len(all) > 0
	n := map[string]int{"": len(all)}
	for _, g := range all {
		if g.Needs > 0 {
			n["needs"]++
		}
		if g.Done {
			n["done"]++
		} else {
			n["open"]++
		}
		switch {
		case gp.Show == "needs" && g.Needs == 0, gp.Show == "open" && g.Done, gp.Show == "done" && !g.Done:
			continue
		case g.Done:
			gp.Done = append(gp.Done, g)
		default:
			gp.Open = append(gp.Open, g)
		}
	}
	for _, x := range []struct{ ID, Label string }{{"", "All"}, {"needs", "Needs you"}, {"open", "Open"}, {"done", "Done"}} {
		c := TaskChip{Label: x.Label, N: n[x.ID], On: x.ID == gp.Show, Href: p.workLink("/goals", nil, "show", x.ID)}
		if x.ID == "needs" && c.N > 0 {
			c.Tone = "you"
		}
		gp.Chips = append(gp.Chips, c)
	}
	// what waits for the reader first, then the state, the priority (unset last) and the id
	sort.Slice(gp.Open, func(i, j int) bool {
		a, b := gp.Open[i], gp.Open[j]
		if (a.Needs > 0) != (b.Needs > 0) {
			return a.Needs > 0
		}
		if ra, rb := goalRank(a.Status), goalRank(b.Status); ra != rb {
			return ra < rb
		}
		if a.HasPrio != b.HasPrio {
			return a.HasPrio
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		return idNum(a.ID) < idNum(b.ID)
	})
	sort.Slice(gp.Done, func(i, j int) bool {
		if gp.Done[i].Last != gp.Done[j].Last {
			return gp.Done[i].Last > gp.Done[j].Last
		}
		return idNum(gp.Done[i].ID) > idNum(gp.Done[j].ID)
	})
	gp.ShowOpen = gp.Show != "done"
	gp.ShowDone = gp.Show == "" || gp.Show == "done" || (gp.Show == "needs" && len(gp.Done) > 0)
	return gp
}

// GoalBlock is one thing that holds a goal up.
type GoalBlock struct {
	Kind, Task, Href, Text, Since string
	InvestigateHref               string // the run in the Investigate view; empty when the task has no run here
}

// GoalCount is a machine or a team and how many of the goal's tasks it has.
type GoalCount struct {
	Name string
	N    int
}

// GoalPage is /goal?g=.
type GoalPage struct {
	GoalRow
	Known       bool // the goal is in this factory's DB
	Intent      []string
	Criteria    []GoalCrit
	Blocking    []GoalBlock
	Table       TasksTable
	Median      string // dispatch to merge, over the merged tasks
	Timed       int
	Created     string
	Machines    []GoalCount
	Teams       []GoalCount
	TasksHref   string
	ProjectHref string
}

// HeadWord is the state sentence's first word: what waits for the reader beats the goal's own state.
func (g *GoalPage) HeadWord() string {
	if g.Needs > 0 {
		return "Waits for you"
	}
	return g.StateLabel()
}

// HeadTone is the class of the state word.
func (g *GoalPage) HeadTone() string {
	if g.Needs > 0 {
		return "warn"
	}
	return g.Tone()
}

func counts(m map[string]int) []GoalCount {
	var out []GoalCount
	for k, n := range m {
		out = append(out, GoalCount{k, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// goalPage answers /goal: no g goes to the index, an unknown goal is a 404 in the shell. false: the answer is written.
func (s *obsServer) goalPage(w http.ResponseWriter, req *http.Request, o *Obs, p *obsPage, q url.Values) (int, bool) {
	id := strings.TrimSpace(q.Get("g"))
	if id == "" {
		http.Redirect(w, req, p.Q("/goals"), http.StatusSeeOther)
		return 0, false
	}
	p.Crumbs = append(p.Crumbs, crumb{"Goals", p.Q("/goals")}, crumb{id, ""})
	p.Title = "Goal " + id
	d := s.work(o, p)
	row := d.goalRows(p)[id]
	x, known := d.goals[id]
	if row == nil || (!known && row.Total == 0) {
		p.NotFound = "no goal " + id
		return http.StatusNotFound, true
	}
	gp := &GoalPage{GoalRow: *row, Known: known, TasksHref: p.Q("/tasks", "g", id)}
	if gp.Project != "" {
		gp.ProjectHref = p.Q("/project", "p", gp.Project)
	}
	if known {
		gp.Created = x.Created
		for _, para := range strings.Split(strings.ReplaceAll(d.rd.text(x.Intent), "\r", ""), "\n\n") {
			if para = strings.TrimSpace(para); para != "" {
				gp.Intent = append(gp.Intent, para)
			}
		}
		gp.Criteria = criteriaMet(goalCriteria(d.rd.text(x.Criteria)), d.goalTasks(id))
	}
	var rows []TaskRow
	var hours []float64
	machines, teams := map[string]int{}, map[string]int{}
	for _, r := range d.rows {
		if r.Goal != id {
			continue
		}
		rows = append(rows, r)
		if r.Machine != "" {
			machines[r.Machine]++
		}
		if r.Team != "" {
			teams[r.Team]++
		}
		if r.State == "merged" && r.Hours != nil {
			hours = append(hours, *r.Hours)
		}
		switch {
		case r.State == "waiting" && r.Note != askedNote:
			gp.Blocking = append(gp.Blocking, GoalBlock{Kind: "Held for you", Task: r.Task, Href: r.Href, InvestigateHref: r.InvestigateHref, Text: r.Note, Since: r.Updated})
		case r.State == "queued" && r.Note != "":
			gp.Blocking = append(gp.Blocking, GoalBlock{Kind: "Blocked", Task: r.Task, Href: r.Href, InvestigateHref: r.InvestigateHref, Text: r.Note})
		}
	}
	for _, a := range d.asks {
		if d.askGoal(a) != id {
			continue
		}
		b := GoalBlock{Kind: "Question", Task: a.Task, Text: truncate(d.rd.text(a.Question), 240), Since: a.Asked}
		if t := o.Tasks[TaskKey(d.me, a.Task)]; t != nil {
			b.Href, b.InvestigateHref = p.Q("/task", "k", t.Key), p.InvestigateTaskQ(t.Key)
		}
		gp.Blocking = append(gp.Blocking, b)
	}
	gp.Machines, gp.Teams, gp.Timed = counts(machines), counts(teams), len(hours)
	if len(hours) > 0 {
		sort.Float64s(hours)
		m := hours[len(hours)/2]
		if len(hours)%2 == 0 {
			m = (hours[len(hours)/2-1] + m) / 2
		}
		gp.Median = dur(int64(m * 3600))
	}
	base := map[string]string{"g": id, "sort": q.Get("sort"), "dir": q.Get("dir"), "limit": q.Get("limit")}
	gp.Table = p.taskTable(rows, "/goal", base, "tasks of "+id)
	p.GoalPg = gp
	return http.StatusOK, true
}
