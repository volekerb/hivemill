package hm

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Tasks page (/tasks) and the task table of a goal's page (/goal?g=): every task of the factory with its state,
// grouped by state, sortable by any column and filtered through links and GET forms, in pages of 50. A row links to
// the task's trace. Design: docs/design/obs-ui.md, "Tasks".

// TaskRow is one task of the table.
type TaskRow struct {
	Key      string   `json:"key,omitempty"` // the trace's key; "" for a task that never ran
	Task     string   `json:"task"`
	Title    string   `json:"title,omitempty"` // this machine's own tasks only: task ids are per factory DB
	Goal     string   `json:"goal,omitempty"`
	Project  string   `json:"project,omitempty"`
	Machine  string   `json:"machine,omitempty"`
	Harness  string   `json:"harness,omitempty"`
	Team     string   `json:"team,omitempty"`
	State    string   `json:"state"`          // an id of taskStates
	Note     string   `json:"note,omitempty"` // why it waits, how it failed
	PR       string   `json:"pr,omitempty"`
	Rounds   int      `json:"rounds"`
	USD      float64  `json:"usd"`
	Costed   bool     `json:"cost_known"` // every session has its cost; false: a cost is still pending, or no session ran
	Sessions int      `json:"sessions"`
	Tokens   int64    `json:"tokens"`
	WallSec  int64    `json:"wall_sec"` // dispatch to the end; 0 while the task is open
	Hours    *float64 `json:"hours_to_merge,omitempty"`
	Updated  string   `json:"updated,omitempty"` // the newest event
	Href     string   `json:"-"`                 // the trace, keeping the page's filters
	GoalHref string   `json:"-"`
	// InvestigateHref is the task's investigate view: timeline, steps and evidence ("" for a task that never ran).
	InvestigateHref string `json:"-"`
	// HistoryHref is the task's long page (view=history): every attempt's prompts and actions, decisions, sessions.
	HistoryHref string `json:"-"`
}

// taskState is one state of a task: its word, its chip and whether the task is still open.
type taskState struct {
	ID, Label, Tone string
	Open            bool
}

// taskStates in the table's order: what needs the reader, what moves, then the record.
var taskStates = []taskState{
	{"waiting", "Waiting on you", "you", true},
	{"working", "Working", "", true},
	{"review", "Waiting on review", "", true},
	{"ci", "In CI", "", true},
	{"merge", "To merge", "", true},
	{"queued", "Queued", "", true},
	{"failed", "Failed", "bad", false},
	{"merged", "Merged", "ok", false},
	{"cancelled", "Cancelled", "", false},
	{"closed", "Closed", "", false},
}

func stateOf(id string) taskState {
	for _, s := range taskStates {
		if s.ID == id {
			return s
		}
	}
	return taskState{ID: id, Label: id}
}

// StateLabel and Tone are the row's chip.
func (r TaskRow) StateLabel() string { return stateOf(r.State).Label }

// Tone is the chip's class.
func (r TaskRow) Tone() string { return stateOf(r.State).Tone }

// PRNum is the PR's number.
func (r TaskRow) PRNum() string { return r.PR[strings.LastIndex(r.PR, "/")+1:] }

// askedNote is the note of a task that waits on an open question (the goal page lists the question itself).
const askedNote = "a question waits for you"

// obsTaskState is where a task that ran stands now, and one note: why it waits or how it ended.
func obsTaskState(t *ObsTask, now time.Time, asked bool) (string, string) {
	out := t.Row.Outcome
	switch {
	case out == "merged":
		return "merged", ""
	case strings.HasPrefix(out, "FAIL"):
		return "failed", strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(out, "FAIL"), ":"))
	case out == "reverted":
		return "failed", "reverted after the merge"
	case out == "cancelled":
		return "cancelled", ""
	case t.Terminal != "":
		return "closed", out
	}
	f := flowOf(t, now)
	if strings.HasPrefix(out, "held") || f.Stage == "held" {
		why, _ := heldWhy(t)
		return "waiting", or(why, "held for you")
	}
	if asked {
		return "waiting", askedNote
	}
	if since, ok := inReviewSince(t); ok {
		return "review", "waiting on the outside review since " + since
	}
	switch f.Stage {
	case "ci":
		return "ci", ""
	case "merge":
		return "merge", ""
	}
	return "working", ""
}

// inReviewSince says whether the task's newest pr.flow event is the review stage (review.go), and since when.
func inReviewSince(t *ObsTask) (string, bool) {
	var last *Event
	for i := range t.Events {
		if e := &t.Events[i]; e.Event == "pr.flow" && (last == nil || !evTime(*e).Before(evTime(*last))) {
			last = e
		}
	}
	if last == nil || last.Data["state"] != FlowReview {
		return "", false
	}
	return last.TS, true
}

// workData is what the Tasks and Goals pages read once per request: every task with its state, this factory's goals
// and tasks from its DB, and the open questions.
type workData struct {
	rows  []TaskRow
	goals map[string]Goal // this factory's DB
	tasks map[string]Task // this factory's DB, by id
	asks  []Ask           // open questions of this factory
	rd    *redactor
	me    string
}

// work reads the tasks of the logs, plus the DB's todo and blocked tasks that never ran (only without a machine or
// harness filter: they have neither yet).
func (s *obsServer) work(o *Obs, p *obsPage) *workData {
	d := &workData{goals: map[string]Goal{}, tasks: map[string]Task{}, rd: s.redactor(), me: s.r.Machine()}
	if sq, err := s.r.sq(); err == nil {
		if ts, err := sq.Tasks("", ""); err == nil {
			for _, t := range ts {
				d.tasks[t.ID] = t
			}
		}
		if gs, err := sq.Goals(""); err == nil {
			for _, g := range gs {
				d.goals[g.ID] = g
			}
		}
		d.asks, _ = sq.Asks("open")
	}
	asked := map[string]bool{}
	for _, a := range d.asks {
		if a.Task != "" {
			asked[TaskKey(d.me, a.Task)] = true
		}
	}
	ran := map[string]bool{}
	for _, t := range o.Tasks {
		if t.Row.Eval {
			continue
		}
		r := TaskRow{Key: t.Key, Task: t.Task, Goal: t.Goal, Project: t.Project, Machine: t.Machine, Harness: t.Harness,
			PR: httpsURL(t.PR), Rounds: t.Rounds, USD: round2(t.Row.USD), Updated: t.Last, Hours: t.Row.HoursToMerge}
		r.State, r.Note = obsTaskState(t, o.Now, asked[t.Key])
		if t.Origin == d.me {
			ran[t.Task] = true
			if x, ok := d.tasks[t.Task]; ok {
				r.Title, r.Team = d.rd.title(x.Title), x.Team
			}
		}
		ss := o.TaskSessions(t)
		r.Sessions, r.Costed = len(ss), len(ss) > 0
		for _, x := range ss {
			r.Tokens += x.Usage.Tokens()
			r.Costed = r.Costed && x.CostKnown
		}
		if a, b := parseTS(t.Start), parseTS(t.Terminal); t.Terminal != "" && !a.IsZero() && b.After(a) {
			r.WallSec = int64(b.Sub(a).Seconds())
		}
		d.rows = append(d.rows, r)
	}
	if p.F == (ObsFilter{}) {
		for _, x := range d.tasks {
			if ran[x.ID] || (x.Status != "todo" && x.Status != "blocked") {
				continue
			}
			r := TaskRow{Task: x.ID, Title: d.rd.title(x.Title), Goal: x.Goal, Project: x.Project, Team: x.Team, State: "queued"}
			if x.Status == "blocked" {
				r.Note = "blocked by another task"
			}
			d.rows = append(d.rows, r)
		}
	}
	for i := range d.rows {
		r := &d.rows[i]
		if r.Key != "" {
			r.Href = p.Q("/task", "k", r.Key)
			r.InvestigateHref = p.InvestigateTaskQ(r.Key)
			r.HistoryHref = p.Q("/task", "k", r.Key, "view", "history")
		}
		if r.Goal != "" {
			r.GoalHref = p.Q("/goal", "g", r.Goal)
		}
	}
	return d
}

// taskTableCols are the sortable columns: key, label, numeric (right-aligned, newest or largest first by default).
var taskTableCols = []struct {
	Key, Label string
	Num        bool
}{
	{"id", "ID", false}, {"title", "Title", false}, {"goal", "Goal", false}, {"project", "Project", false},
	{"machine", "Machine", false}, {"pr", "PR", false}, {"rounds", "Rounds", true}, {"cost", "Cost", true},
	{"tokens", "Tokens", true}, {"wall", "Wall time", true}, {"updated", "Updated", true},
}

func taskTableCol(key string) (bool, bool) {
	for _, c := range taskTableCols {
		if c.Key == key {
			return true, c.Num
		}
	}
	return false, false
}

// idNum is the number in an id like T-0123 (0 when there is none).
func idNum(id string) float64 {
	n, _ := strconv.ParseFloat(strings.TrimLeft(id[strings.LastIndex(id, "-")+1:], "0"), 64)
	return n
}

// sortVal is the row's value in a column; known false: the value is not there, and the row sorts last either way.
func (r TaskRow) sortVal(key string) (s string, n float64, known bool) {
	switch key {
	case "id":
		return r.Task, idNum(r.Task), true
	case "title":
		return strings.ToLower(r.Title), 0, r.Title != ""
	case "goal":
		return r.Goal, idNum(r.Goal), r.Goal != ""
	case "project":
		return strings.ToLower(r.Project), 0, r.Project != ""
	case "machine":
		return strings.ToLower(r.Machine), 0, r.Machine != ""
	case "pr":
		return "", idNum(strings.ReplaceAll(r.PR, "/", "-")), r.PR != ""
	case "rounds":
		return "", float64(r.Rounds), r.Key != ""
	case "cost":
		return "", r.USD, r.Sessions > 0
	case "tokens":
		return "", float64(r.Tokens), r.Tokens > 0
	case "wall":
		return "", float64(r.WallSec), r.WallSec > 0
	case "updated":
		t := parseTS(r.Updated)
		return "", float64(t.Unix()), !t.IsZero()
	}
	return "", 0, false
}

// sortTaskRows sorts by one column. Unknown values go last in both directions; ties go by id, then by machine.
func sortTaskRows(rows []TaskRow, key string, desc bool) {
	_, num := taskTableCol(key)
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		as, an, ak := a.sortVal(key)
		bs, bn, bk := b.sortVal(key)
		if ak != bk {
			return ak
		}
		if ak {
			c := 0
			switch {
			case num || key == "pr" || (an != bn && (key == "id" || key == "goal")):
				if an < bn {
					c = -1
				} else if an > bn {
					c = 1
				}
			default:
				c = strings.Compare(as, bs)
			}
			if c != 0 {
				return (c < 0) != desc
			}
		}
		if x, y := idNum(a.Task), idNum(b.Task); x != y {
			return x < y
		}
		return a.Key < b.Key
	})
}

// TaskHead is one sortable column head: a link that sorts by it, or flips the order when it is the sorted one.
type TaskHead struct {
	Label, Href string
	Num         bool
	Sort        string // ascending | descending | "" (aria-sort)
}

// TaskGroup is the rows of one state.
type TaskGroup struct {
	State taskState
	N     int // the group's rows that match, also those cut by the page size
	Rows  []TaskRow
}

// TasksTable is the grouped, sorted, paged table.
type TasksTable struct {
	UsageRead ObsUsageRead
	Label     string // the scroll box's name
	Heads     []TaskHead
	Groups    []TaskGroup
	Total     int // rows that match
	Shown     int
	More      string // the next page's link; "" when every row shows
	MoreN     int
	Sort      string
	Desc      bool
	// Investigate: a row's task id opens its investigate view (/tasks?view=investigate).
	Investigate bool
}

// Cols is the table's column count.
func (t TasksTable) Cols() int { return len(t.Heads) + 1 }

const (
	tasksPage = 50
	tasksMax  = 5000
)

// workLink builds this view's links: base holds the view's own values (status, g, q, sort, dir), kv overrides them
// ("" drops one), and p.Q adds the page's filters (project, machine, harness, theme).
func (p *obsPage) workLink(path string, base map[string]string, kv ...string) string {
	v := map[string]string{}
	for k, x := range base {
		v[k] = x
	}
	for i := 0; i+1 < len(kv); i += 2 {
		v[kv[i]] = kv[i+1]
	}
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var args []string
	for _, k := range keys {
		if v[k] != "" {
			args = append(args, k, v[k])
		}
	}
	return p.Q(path, args...)
}

// taskTable sorts, groups and pages rows. sortKey and dir come from the query; limit is the page size asked for.
func (p *obsPage) taskTable(rows []TaskRow, path string, base map[string]string, label string) TasksTable {
	t := TasksTable{Label: label, Sort: "updated", Desc: true, Total: len(rows), UsageRead: p.UsageRead}
	if ok, num := taskTableCol(base["sort"]); ok {
		t.Sort, t.Desc = base["sort"], num
		switch base["dir"] {
		case "asc":
			t.Desc = false
		case "desc":
			t.Desc = true
		}
	}
	for _, c := range taskTableCols {
		h := TaskHead{Label: c.Label, Num: c.Num}
		dir := "asc"
		if c.Num {
			dir = "desc"
		}
		if c.Key == t.Sort {
			h.Sort, dir = "ascending", "desc"
			if t.Desc {
				h.Sort, dir = "descending", "asc"
			}
		}
		h.Href = p.workLink(path, base, "sort", c.Key, "dir", dir, "limit", "")
		t.Heads = append(t.Heads, h)
	}
	limit, _ := strconv.Atoi(base["limit"])
	if limit <= 0 {
		limit = tasksPage
	}
	limit = min(limit, tasksMax)
	sorted := append([]TaskRow(nil), rows...)
	sortTaskRows(sorted, t.Sort, t.Desc)
	if path == "/tasks" && t.Sort == "updated" {
		// Page the global activity order before state grouping can hide old runs
		// behind a large queue. Rows without recorded activity already sort last.
		t.Shown = min(limit, len(sorted))
		word := "Latest activity"
		if !t.Desc {
			word = "Oldest activity"
		}
		if t.Total > 0 {
			t.Groups = []TaskGroup{{State: taskState{Label: word}, N: t.Total, Rows: sorted[:t.Shown]}}
		}
	} else {
		for _, st := range taskStates {
			g := TaskGroup{State: st}
			for _, r := range sorted {
				if r.State != st.ID {
					continue
				}
				g.N++
				if t.Shown < limit {
					g.Rows = append(g.Rows, r)
					t.Shown++
				}
			}
			if g.N > 0 {
				t.Groups = append(t.Groups, g)
			}
		}
	}
	if t.Shown < t.Total {
		t.MoreN = min(tasksPage, t.Total-t.Shown)
		t.More = p.workLink(path, base, "limit", strconv.Itoa(limit+tasksPage))
	}
	return t
}

// TaskChip is one filter chip: a link that sets one value.
type TaskChip struct {
	Label, Href, Tone string
	N                 int
	On                bool
}

// hiddenField is a value a GET form carries along.
type hiddenField struct{ K, V string }

// TasksPage is the Tasks page.
type TasksPage struct {
	TasksTable
	Any      bool // the factory has a task at all
	Chips    []TaskChip
	Status   string // all | open | waiting | failed | merged
	Goal     string
	Query    string
	Goals    []string
	FilterN  int // the popover's filters that are on (project, goal, machine, harness)
	Filtered bool
	Clear    string
	Search   []hiddenField // the search form's other values
	Popover  []hiddenField // the filter form's other values
}

// taskStatuses are the chips' values.
var taskStatuses = []struct{ ID, Label string }{{"", "All"}, {"open", "Open"}, {"waiting", "Waiting on you"},
	{"failed", "Failed"}, {"merged", "Merged"}}

func statusMatches(status string, r TaskRow) bool {
	switch status {
	case "open":
		return stateOf(r.State).Open
	case "waiting", "failed", "merged":
		return r.State == status
	}
	return true
}

// tasksPage builds /tasks from the query: status, g (goal), q (id or title), sort, dir, limit; project, machine and
// harness are the page's own filters.
func (s *obsServer) tasksPage(o *Obs, p *obsPage, q url.Values) *TasksPage {
	d := s.work(o, p)
	tp := &TasksPage{Any: len(d.rows) > 0, Goal: strings.TrimSpace(q.Get("g")), Query: strings.TrimSpace(q.Get("q"))}
	for _, x := range taskStatuses {
		if x.ID == q.Get("status") {
			tp.Status = x.ID
		}
	}
	view := ""
	if p.InvestigateList() {
		view = "investigate"
		p.Title = "Investigate"
	}
	base := map[string]string{"status": tp.Status, "g": tp.Goal, "q": tp.Query, "sort": q.Get("sort"), "dir": q.Get("dir"),
		"limit": q.Get("limit"), "view": view}
	goals := map[string]bool{}
	var scope []TaskRow // every filter but the status
	needle := strings.ToLower(tp.Query)
	for _, r := range d.rows {
		if !projectMatches(p.PFilter, r.Project) {
			continue
		}
		if r.Goal != "" {
			goals[r.Goal] = true
		}
		if tp.Goal != "" && r.Goal != tp.Goal {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(r.Task), needle) && !strings.Contains(strings.ToLower(r.Title), needle) {
			continue
		}
		if (p.Range.Custom() || q.Get("days") != "") && !o.inRange(parseTS(r.Updated), p.Days) {
			continue
		}
		scope = append(scope, r)
	}
	tp.Goals = setKeys(goals)
	if tp.Goal != "" && !goals[tp.Goal] {
		tp.Goals = append(tp.Goals, tp.Goal)
	}
	var shown []TaskRow
	for _, x := range taskStatuses {
		c := TaskChip{Label: x.Label, On: x.ID == tp.Status, Href: p.workLink("/tasks", base, "status", x.ID, "limit", "")}
		for _, r := range scope {
			if statusMatches(x.ID, r) {
				c.N++
			}
		}
		if x.ID == "waiting" && c.N > 0 {
			c.Tone = "you"
		}
		tp.Chips = append(tp.Chips, c)
	}
	for _, r := range scope {
		if statusMatches(tp.Status, r) {
			shown = append(shown, r)
		}
	}
	tp.TasksTable = p.taskTable(shown, "/tasks", base, "tasks")
	tp.Investigate = view != ""
	for _, on := range []bool{p.PFilter != "", tp.Goal != "", p.F.Machine != "", p.F.Harness != "", p.RangeOn()} {
		if on {
			tp.FilterN++
		}
	}
	tp.Filtered = tp.FilterN > 0 || tp.Status != "" || tp.Query != ""
	clear := url.Values{} // every filter off; the theme and investigate mode stay
	if p.Theme != "" {
		clear.Set("theme", p.Theme)
	}
	if view != "" {
		clear.Set("view", view)
	}
	tp.Clear = "/tasks"
	if len(clear) > 0 {
		tp.Clear += "?" + clear.Encode()
	}
	keep := func(kv ...string) []hiddenField {
		var out []hiddenField
		for i := 0; i+1 < len(kv); i += 2 {
			if kv[i+1] != "" {
				out = append(out, hiddenField{kv[i], kv[i+1]})
			}
		}
		return out
	}
	tp.Search = keep("view", view, "status", tp.Status, "g", tp.Goal, "sort", base["sort"], "dir", base["dir"], "project", p.PFilter,
		"machine", p.F.Machine, "harness", p.F.Harness, "theme", p.Theme, "from", p.Range.From, "to", p.Range.To, "days", p.PresetDays())
	tp.Popover = keep("view", view, "status", tp.Status, "q", tp.Query, "sort", base["sort"], "dir", base["dir"], "theme", p.Theme)
	return tp
}
