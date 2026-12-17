package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Observability (docs/hivemill-observability.md): one model built from the event logs of every machine, read by the
// `hivemill obs` page and the OpenTelemetry export. It reads; it never changes a run.

func init() {
	Defaults["machine_name"] = ""             // stamps every event line (field machine); empty = the hostname
	Defaults["obs_port"] = "7461"             // `hivemill obs`: the read-only page on 127.0.0.1:<port>
	Defaults["otel_endpoint"] = ""            // OTLP/HTTP base URL: the daemon sends each finished task as a trace; empty = off
	Defaults["obs_banner_polling_pct"] = "20" // the Spend page warns when polling is above this percent of spend
	Defaults["obs_banner_rounds_pct"] = "30"  // the Flow API returns a banner when more than this percent of PRs needed 2+ review rounds
	Defaults["obs_banner_stage_pct"] = "30"   // the Flow page warns when one stage holds more than this percent of stage hours
}

// MachineName is the configured machine name, else the short hostname.
func MachineName(cfg string) string {
	if s := strings.TrimSpace(cfg); s != "" {
		return s
	}
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "local"
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return h
}

// ObsSource is one event log: this machine's own, or a copy pulled from another machine (`hivemill obs pull`).
type ObsSource struct {
	Label  string `json:"label"` // the machine name stamped on lines that have none
	Path   string `json:"path"`
	Own    bool   `json:"local"`            // this machine's own log
	Pulled string `json:"pulled,omitempty"` // when the copy was pulled
	From   string `json:"from,omitempty"`
	// Machine is the machine the log is of, set once the log is read (a pull label may be an ssh alias).
	Machine string `json:"machine,omitempty"`
}

// ObsDir holds the pulled copies: <state>/obs/<label>/events.jsonl.
func (e Env) ObsDir() string { return filepath.Join(e.StateDir(), "obs") }

// ObsSources is the local log plus every pulled copy (withPulled).
func (r *Runner) ObsSources(withPulled bool) []ObsSource {
	out := []ObsSource{{Label: r.Machine(), Path: r.Log.Path, Own: true}}
	if !withPulled {
		return out
	}
	dirs, _ := os.ReadDir(r.Env.ObsDir())
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		src := ObsSource{Label: d.Name(), Path: filepath.Join(r.Env.ObsDir(), d.Name(), "events.jsonl")}
		if _, err := os.Stat(src.Path); err != nil {
			continue
		}
		var m pullMeta
		if b, err := os.ReadFile(filepath.Join(r.Env.ObsDir(), d.Name(), "meta.json")); err == nil && json.Unmarshal(b, &m) == nil {
			src.Pulled, src.From = m.Pulled, m.From
		}
		out = append(out, src)
	}
	return out
}

// Machine is this machine's name (config machine_name, else the hostname).
func (r *Runner) Machine() string {
	if r.Log.Machine != "" {
		return r.Log.Machine
	}
	return MachineName(r.Store.Cfg("machine_name"))
}

// LoadObsEvents reads every source and orders everything by time. A line already read from another source (the same
// bytes, e.g. the local log also pulled under another label) is dropped; repeats within one file are kept, as the
// report counts them. A line without a machine gets its source's name: for a pulled log whose stamped lines all name
// one machine, that machine (so an ssh alias and the remote machine_name never show one box twice), else the label.
func LoadObsEvents(srcs []ObsSource) ([]Event, error) {
	evs, _, err := loadObs(srcs)
	return evs, err
}

// loadObs is LoadObsEvents plus the machine each source is of: the one its stamped lines all name (counting lines
// already read from another source, so a second copy of a log adds no machine), else its label. A pulled log whose
// lines all name a machine, but not one and the same, has no line under its label: its source machine is "".
//
// The events are copies, but their Data maps (and CostUSD) are shared with every later read of the same log
// (readObsLog): a caller must not modify them.
func loadObs(srcs []ObsSource) ([]Event, []string, error) {
	loadObsCalls.Add(1)
	from := map[[32]byte]int{}
	var out []Event
	var machines []string
	for i, s := range srcs {
		machine := s.Label
		lines, err := readObsLog(s.Path)
		if os.IsNotExist(err) {
			machines = append(machines, machine)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		var evs []Event
		named, all := map[string]bool{}, map[string]bool{}
		for _, l := range lines {
			h, e := l.h, l.e
			all[e.Machine] = true
			if j, ok := from[h]; ok && j != i {
				continue
			}
			from[h] = i
			if e.Machine != "" {
				named[e.Machine] = true
			}
			evs = append(evs, e)
		}
		if ms := setKeys(all); !s.Own && len(ms) == 1 {
			machine = ms[0]
		} else if !s.Own && len(ms) > 1 && !all[""] {
			machine = ""
		}
		machines = append(machines, machine)
		name := s.Label
		if ms := setKeys(named); !s.Own && len(ms) == 1 {
			name = ms[0]
		}
		for _, e := range evs {
			e.Machine, e.Harness = or(e.Machine, name), or(e.Harness, Harness)
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return evTime(out[i]).Before(evTime(out[j])) })
	return out, machines, nil
}

// placements is the machine each event's work ran on. The log's writer (the coordinator) stamps every line with its own
// name, so a task's lines take the machine its run was placed on: the data.machine of the task.dispatched in force (the
// first one, for lines before it). "local" or none is the writer. A session's lines take the data.machine of its
// session.started (the judge of a placed task runs locally; session.closed names it too), else the machine of its first line, so the
// session.ended written after a re-dispatch stays with the run it belongs to. run is the machine of the task's run in
// force at that line, whatever session the line is about. evs are in time order.
func placements(evs []Event) (out, run []string) {
	of := func(e Event) string {
		if m, _ := e.Data["machine"].(string); m != "" && m != localMachine {
			return m
		}
		return e.Machine
	}
	runs := map[string]string{} // writer/task -> machine of its run
	for _, e := range evs {
		k := TaskKey(e.Machine, e.TaskID)
		if _, ok := runs[k]; !ok && e.Event == "task.dispatched" {
			runs[k] = of(e)
		}
	}
	out, run = make([]string, len(evs)), make([]string, len(evs))
	sessions := map[string]string{} // writer/session -> machine
	for i, e := range evs {
		out[i], run[i] = e.Machine, e.Machine
		if e.TaskID == "" {
			continue
		}
		k := TaskKey(e.Machine, e.TaskID)
		if e.Event == "task.dispatched" {
			runs[k] = of(e)
		}
		run[i] = or(runs[k], e.Machine)
		out[i] = run[i]
		if e.Session != "" {
			s := e.Machine + "/" + e.Session
			out[i] = or(sessions[s], out[i])
			if m, _ := e.Data["machine"].(string); e.Event == "session.started" && m != "" {
				out[i] = of(e)
			}
			sessions[s] = out[i]
		}
		if m, _ := e.Data["machine"].(string); e.Event == "session.closed" && m != "" {
			out[i] = of(e)
		}
	}
	return out, run
}

// addMachines lists machines that may have no event: a configured session machine, a pulled source.
func (o *Obs) addMachines(names ...string) {
	ms := map[string]bool{}
	for _, m := range append(names, o.Machines...) {
		ms[m] = true
	}
	o.Machines = setKeys(ms)
}

// knownCoreName is coreName, else the last name hc gave, kept in the state dir so that it outlives the process ("" when
// hc has never answered).
func (r *Runner) knownCoreName() string {
	path := filepath.Join(r.Env.StateDir(), "core_name")
	saved, _ := os.ReadFile(path)
	last := strings.TrimSpace(string(saved))
	name := r.coreName()
	if name == "" {
		return last
	}
	if name != last && os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = os.WriteFile(path, []byte(name+"\n"), 0o600) // best effort: the page still has the name
	}
	return name
}

// listMachines adds every session_machines entry ("local" or the local core's name is this machine) and every source's
// machine. coreName is asked only when an entry is not "local". While it is unknown, every entry is listed from the
// config, so this machine may show twice (once under its hc name).
func (r *Runner) listMachines(o *Obs, sources []string, coreName func() string) {
	names := append([]string(nil), sources...)
	core, coreRead := "", false
	for _, m := range csv(r.Store.Cfg("session_machines")) {
		if m != localMachine && !coreRead {
			core, coreRead = coreName(), true
		}
		if m == localMachine || (core != "" && m == core) {
			m = r.Machine()
		}
		names = append(names, m)
	}
	o.addMachines(names...)
}

func evTime(e Event) time.Time {
	t, _ := time.Parse(time.RFC3339, e.TS)
	return t
}

// ObsFilter narrows the model to one machine and/or one harness (empty = all). The machine filter keeps every task with a
// line there whole, sessions elsewhere included (part of a task would give a false outcome); the sums over sessions
// count only that machine's.
type ObsFilter struct {
	Machine string `json:"machine,omitempty"`
	Harness string `json:"harness,omitempty"`
}

func (f ObsFilter) onMachine(m string) bool { return f.Machine == "" || m == f.Machine }

// ObsSession is one agent session: its role, model, harness, machine, time span, $ and tokens.
type ObsSession struct {
	ID             string    `json:"id"`
	TaskKey        string    `json:"task_key,omitempty"`
	Project        string    `json:"project,omitempty"`
	Role           string    `json:"role"`
	Model          string    `json:"model,omitempty"`
	Effort         string    `json:"effort,omitempty"`
	Harness        string    `json:"harness"`
	Machine        string    `json:"machine"` // where it ran: its task's placement, else Origin
	Origin         string    `json:"-"`       // the machine whose log it is in
	OriginConflict bool      `json:"-"`       // more than one factory log uses this session ID
	Start          string    `json:"start"`
	End            string    `json:"end,omitempty"` // the last session.ended line
	Usage          SessUsage `json:"usage"`
	CostKnown      bool      `json:"cost_known"` // false: no session.ended line and no local transcript (a remote run still active)
	Events         []Event   `json:"-"`
}

// ObsTask is one task of one factory: its scoreboard row, sessions and events. Task ids are per factory DB, so the
// key is origin/task, where Origin is the machine that wrote the log and Machine the one the run was placed on.
type ObsTask struct {
	live      *Run     // current local run, never serialized
	Key       string   `json:"key"`
	Task      string   `json:"task"`
	Goal      string   `json:"goal,omitempty"`
	Project   string   `json:"project,omitempty"`
	Machine   string   `json:"machine"`
	Origin    string   `json:"-"`
	Harness   string   `json:"harness"`
	Start     string   `json:"start"`
	Last      string   `json:"last"`
	Terminal  string   `json:"terminal,omitempty"` // the ts of the last terminal event (merged, failed, cancelled, eval done)
	PR        string   `json:"pr,omitempty"`
	Rounds    int      `json:"rounds"` // judge verdicts + red CI rounds (the 2+ rounds rule of the report)
	Row       Row      `json:"row"`
	Sessions  []string `json:"sessions"`
	Events    []Event  `json:"-"`
	AskEvents []Event  `json:"-"` // display-only questions; never folded into run accounting
}

// Obs is the whole model.
type Obs struct {
	proofs    []Event                // includes checks recorded by a machine without its own run
	UsageRead ObsUsageRead           `json:"usage_read"`
	dateRange obsDateRange           // report window; Now remains the live clock
	Now       time.Time              `json:"now"`
	Filter    ObsFilter              `json:"filter"`
	Tasks     map[string]*ObsTask    `json:"-"`
	Sessions  map[string]*ObsSession `json:"-"`
	Machines  []string               `json:"machines"`  // every machine: logs, placements, config, sources (before the filter)
	Harnesses []string               `json:"harnesses"` // every harness in the logs (before the filter)
	LastSeen  map[string]string      `json:"last_seen"` // machine -> its newest event
	// EventAsks is the open owner questions per machine and project, from ask.added minus ask.answered/withdrawn.
	EventAsks map[string]map[string]int `json:"-"`
}

// OpenAsks is the open owner questions per project: this machine's from its DB (local, when ok and the machine filter
// takes this machine), every other machine's from its event log.
func (o *Obs) OpenAsks(me string, local map[string]int, ok bool) map[string]int {
	out := map[string]int{}
	for m, by := range o.EventAsks {
		if m == me && ok {
			continue
		}
		for p, n := range by {
			out[p] += n
		}
	}
	if ok && o.Filter.onMachine(me) {
		for p, n := range local {
			out[p] += n
		}
	}
	return out
}

var terminalEvents = map[string]bool{"pr.merged": true, "task.failed": true, "task.cancelled": true, "eval.done": true,
	"pr.reverted": true, "release.done": true, "release.failed": true, "release.closed": true}

// TaskKey is machine/task.
func TaskKey(machine, task string) string { return machine + "/" + task }

// BuildObs folds the events into tasks and sessions. local is the usage read from this machine's transcripts: it
// overrides the session.ended figure of a session this machine ran (it is current while a session still runs).
func BuildObs(evs []Event, f ObsFilter, me string, local map[string]SessUsage, now time.Time) *Obs {
	o := &Obs{Now: now, Filter: f, Tasks: map[string]*ObsTask{}, Sessions: map[string]*ObsSession{}, LastSeen: map[string]string{}}
	ms, hs := map[string]bool{}, map[string]bool{}
	openAsk := map[string][2]string{} // machine/id -> machine, project
	placed, run := placements(evs)
	inFilter := map[string]bool{} // writer/task with a line on the filter's machine
	// Provenance must see every writer, including those hidden by view filters.
	sessionOrigins := map[string]struct {
		writer   string
		conflict bool
	}{}
	for i, e := range evs {
		if e.Session != "" && !strings.HasPrefix(e.Event, "ask.") {
			origin, seen := sessionOrigins[e.Session]
			if seen {
				origin.conflict = origin.conflict || origin.writer != e.Machine
			} else {
				origin.writer = e.Machine
			}
			sessionOrigins[e.Session] = origin
		}
		if e.TaskID != "" && e.Event != upstreamFiledEvent && !strings.HasPrefix(e.Event, "ask.") && f.onMachine(placed[i]) && (f.Harness == "" || e.Harness == f.Harness) {
			inFilter[TaskKey(e.Machine, e.TaskID)] = true
		}
	}
	for i, e := range evs {
		origin := e.Machine // the writer: it identifies the factory (task ids, asks, transcripts)
		e.Machine = placed[i]
		for _, m := range []string{origin, e.Machine} {
			ms[m] = true
			if evTime(e).After(parseTS(o.LastSeen[m])) {
				o.LastSeen[m] = e.TS
			}
		}
		hs[e.Harness] = true
		if f.Harness != "" && e.Harness != f.Harness {
			continue
		}
		// an ask belongs to the machine that filed it, wherever its task ran
		if strings.HasPrefix(e.Event, "ask.") && f.onMachine(origin) {
			if id, ok := e.Data["id"].(float64); ok {
				k := fmt.Sprintf("%s/%d", origin, int64(id))
				switch e.Event {
				case "ask.added":
					openAsk[k] = [2]string{origin, e.Project}
				case "ask.answered", "ask.withdrawn":
					delete(openAsk, k)
				}
			}
		}
		if strings.HasPrefix(e.Event, "ask.") {
			continue // questions are attached separately after the real task rows exist
		}
		if !f.onMachine(e.Machine) && !inFilter[TaskKey(origin, e.TaskID)] {
			continue
		}
		if e.Event == "gate.proof_run" {
			proof := e
			proof.Machine = origin
			o.proofs = append(o.proofs, proof)
		}
		var t *ObsTask
		if e.TaskID != "" && !noTaskRow(e.Event) {
			k := TaskKey(origin, e.TaskID)
			if t = o.Tasks[k]; t == nil {
				t = &ObsTask{Key: k, Task: e.TaskID, Origin: origin, Harness: e.Harness, Start: e.TS,
					Row: Row{Task: e.TaskID, Outcome: "open", Sessions: map[string]string{}}}
				o.Tasks[k] = t
			}
			t.Goal, t.Project = or(e.GoalID, t.Goal), or(e.Project, t.Project)
			t.Last, t.Machine = e.TS, run[i]
			t.Events = append(t.Events, e)
			t.Row.apply(e)
			if e.Event == "release.started" { // a failed release that the owner runs again
				t.Terminal = ""
			}
			if terminalEvents[e.Event] {
				t.Terminal = e.TS
			}
			if pr, _ := e.Data["pr"].(string); pr != "" && e.Event != "ask.added" {
				t.PR = pr
			}
		}
		if e.Session == "" {
			continue
		}
		s := o.Sessions[e.Session]
		if s == nil {
			s = &ObsSession{ID: e.Session, Role: e.Role, Harness: e.Harness, Machine: e.Machine, Origin: origin,
				Start: e.TS, OriginConflict: sessionOrigins[e.Session].conflict}
			o.Sessions[e.Session] = s
		}
		s.Events = append(s.Events, e)
		s.Role, s.Model, s.Effort = or(s.Role, e.Role), or(e.Model, s.Model), or(e.Effort, s.Effort)
		if t != nil {
			s.TaskKey, s.Project = t.Key, or(t.Project, s.Project)
			if _, ok := t.Row.Sessions[e.Session]; !ok && e.Role != "" {
				t.Row.Sessions[e.Session] = e.Role // a session seen only in its session.ended line still counts
			}
		} else if e.Project != "" {
			s.Project = e.Project
		}
		if e.Event == "session.ended" {
			if u, ok := usageOf(e); ok { // cumulative: the last line wins, never a sum
				s.Usage, s.CostKnown, s.End = u, true, e.TS
			}
		}
	}
	for _, s := range o.Sessions {
		if u, ok := local[s.ID]; ok && s.Origin == me && (u.USD > 0 || !s.CostKnown) {
			s.Usage, s.CostKnown = u, true
		}
	}
	costs := map[string]float64{}
	for id, s := range o.Sessions {
		costs[id] = s.Usage.USD
	}
	for key, t := range o.Tasks {
		// A decision or a proof may name a task that never ran on this writer.
		if onlySupportingEvents(t.Events) {
			delete(o.Tasks, key)
			continue
		}
		t.Row.finish(costs)
		t.Rounds = len(t.Row.Judge) + t.Row.CIRounds
		for sid := range t.Row.Sessions {
			t.Sessions = append(t.Sessions, sid)
		}
		sort.Slice(t.Sessions, func(i, j int) bool {
			a, b := o.Sessions[t.Sessions[i]], o.Sessions[t.Sessions[j]]
			if a == nil || b == nil {
				return t.Sessions[i] < t.Sessions[j]
			}
			return parseTS(a.Start).Before(parseTS(b.Start))
		})
	}
	for _, e := range evs {
		if !strings.HasPrefix(e.Event, "ask.") {
			continue
		}
		id, _ := e.Data["task"].(string)
		if e.TaskID != "" {
			id = e.TaskID
		}
		if t := o.Tasks[TaskKey(e.Machine, id)]; t != nil {
			t.AskEvents = append(t.AskEvents, e)
		}
	}
	o.EventAsks = map[string]map[string]int{}
	for _, v := range openAsk {
		if o.EventAsks[v[0]] == nil {
			o.EventAsks[v[0]] = map[string]int{}
		}
		o.EventAsks[v[0]][v[1]]++
	}
	o.Machines, o.Harnesses = setKeys(ms), setKeys(hs)
	return o
}

func parseTS(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func setKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// TaskList is the tasks in key order, optionally only those of a project or goal (empty = any).
func (o *Obs) TaskList(project, goal string) []*ObsTask {
	var out []*ObsTask
	for _, t := range o.Tasks {
		if (project == "" || t.Project == project) && (goal == "" || t.Goal == goal) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// ProjectLine is one project of the portfolio. The spend columns sum the sessions started in the window (a
// session's whole cost counts on its start day, as in the digest); the outcome columns are the report's Summarise
// over the tasks active in the last Days days.
type ProjectLine struct {
	Project     string   `json:"project"`
	USDToday    float64  `json:"usd_today"`
	USD7d       float64  `json:"usd_7d"`
	USD30d      float64  `json:"usd_30d"`
	Tasks       int      `json:"tasks"`
	Active      int      `json:"active"` // tasks without a terminal event
	Merged      int      `json:"merged"`
	USDWindow   float64  `json:"usd_window"`
	PerMergedPR *float64 `json:"usd_per_merged_pr"`
	TwoPlusPct  *float64 `json:"two_plus_rounds_pct"`
	MedianHours *float64 `json:"median_hours_to_merge"`
	OpenAsks    int      `json:"open_asks"`
	CostPending int      `json:"cost_pending"` // sessions in the window with no known cost yet
}

// NoProject labels sessions that belong to no project (the planner).
const NoProject = "(no project)"

// Portfolio is one line per project plus a total line (Project "all"), over the last days days.
func (o *Obs) Portfolio(days int, asks map[string]int) []ProjectLine {
	if days <= 0 {
		days = 30
	}
	y, m, d := o.Now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, o.Now.Location())
	w7, w30, wN := o.Now.AddDate(0, 0, -7), o.Now.AddDate(0, 0, -30), o.Now.AddDate(0, 0, -days)
	lines := map[string]*ProjectLine{}
	get := func(p string) *ProjectLine {
		if p == "" {
			p = NoProject
		}
		if lines[p] == nil {
			lines[p] = &ProjectLine{Project: p}
		}
		return lines[p]
	}
	all := &ProjectLine{Project: "all"}
	for _, s := range o.Sessions {
		if !o.Filter.onMachine(s.Machine) {
			continue
		}
		at := parseTS(s.Start)
		for _, l := range []*ProjectLine{get(s.Project), all} {
			if !at.Before(today) {
				l.USDToday += s.Usage.USD
			}
			if at.After(w7) {
				l.USD7d += s.Usage.USD
			}
			if at.After(w30) {
				l.USD30d += s.Usage.USD
			}
			if at.After(wN) && !s.CostKnown {
				l.CostPending++
			}
		}
	}
	rows := map[string][]Row{}
	var allRows []Row
	for _, t := range o.Tasks {
		l := get(t.Project)
		l.Tasks++
		all.Tasks++
		if t.Terminal == "" && t.Row.Outcome == "open" {
			l.Active++
			all.Active++
		}
		if parseTS(t.Last).After(wN) {
			rows[l.Project] = append(rows[l.Project], t.Row)
			allRows = append(allRows, t.Row)
		}
	}
	for p, n := range asks {
		get(p).OpenAsks += n
		all.OpenAsks += n
	}
	fill := func(l *ProjectLine, rs []Row) {
		tot := Summarise(rs)
		l.Merged, l.USDWindow, l.PerMergedPR, l.TwoPlusPct, l.MedianHours = tot.Merged, tot.USD, tot.PerMergedPR,
			tot.TwoPlusRoundsPct, tot.MedianHours
		l.USDToday, l.USD7d, l.USD30d = round2(l.USDToday), round2(l.USD7d), round2(l.USD30d)
	}
	out := make([]ProjectLine, 0, len(lines)+1)
	for p, l := range lines {
		fill(l, rows[p])
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	fill(all, allRows)
	return append(out, *all)
}

// GoalLine is one goal of a project.
type GoalLine struct {
	Goal     string          `json:"goal"`
	Title    string          `json:"title,omitempty"`
	Tasks    int             `json:"tasks"`
	Merged   int             `json:"merged"`
	Active   int             `json:"active"`
	Failed   int             `json:"failed"`
	USD      float64         `json:"usd"`
	Rounds   int             `json:"rounds"`
	Machines map[string]bool `json:"machines"`
	origins  map[string]bool
}

// MachineList is the goal's machines, sorted.
func (g GoalLine) MachineList() string { return strings.Join(setKeys(g.Machines), ", ") }

// Goals is one line per goal of the project ("" = tasks without a goal).
func (o *Obs) Goals(project string) []GoalLine {
	by := map[string]*GoalLine{}
	for _, t := range o.TaskList(project, "") {
		g := by[t.Goal]
		if g == nil {
			g = &GoalLine{Goal: t.Goal, Machines: map[string]bool{}, origins: map[string]bool{}}
			by[t.Goal] = g
		}
		g.Tasks++
		g.USD += t.Row.USD
		g.Rounds += t.Rounds
		g.Machines[t.Machine], g.origins[t.Origin] = true, true
		switch {
		case t.Row.Outcome == "merged":
			g.Merged++
		case strings.HasPrefix(t.Row.Outcome, "FAIL"):
			g.Failed++
		case t.Terminal == "" && t.Row.Outcome == "open":
			g.Active++
		}
	}
	out := make([]GoalLine, 0, len(by))
	for _, g := range by {
		g.USD = round2(g.USD)
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Goal < out[j].Goal })
	return out
}

// TaskSessions is the task's sessions in start order.
func (o *Obs) TaskSessions(t *ObsTask) []*ObsSession {
	var out []*ObsSession
	for _, id := range t.Sessions {
		if s := o.Sessions[id]; s != nil {
			out = append(out, s)
		}
	}
	return out
}

// LoadObs reads every source and builds the model, pricing this machine's sessions from their transcripts.
func (r *Runner) LoadObs(f ObsFilter, withPulled bool, now time.Time) (*Obs, error) {
	evs, sources, err := loadObs(r.ObsSources(withPulled))
	if err != nil {
		return nil, err
	}
	me := r.Machine()
	var ids []string
	for _, e := range evs {
		if e.Session != "" && e.Machine == me {
			ids = append(ids, e.Session)
		}
	}
	o := BuildObs(evs, f, me, SessionUsages(r.Env.UserHome, uniq(ids)), now)
	if err := r.reconcileObs(o, o); err != nil {
		return nil, err
	}
	r.listMachines(o, sources, r.knownCoreName)
	return o, nil
}

func uniq(xs []string) []string {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return setKeys(m)
}
