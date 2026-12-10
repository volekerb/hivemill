package hm

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The Machines page, v2 (docs/design/obs-ui.md, "Machines"): is every machine healthy, and can a new session start
// now? It answers in this order: the capacity tiles (slots, free slots, ready tasks; free slots while tasks are ready
// is a warning), the spawn gate with every check it applies, one card per machine (one large "This machine" card on a
// single-machine factory), then the agents: live, queued and recently ended sessions. Everything here only reads: the
// cards come from machinesPage (obs_machines.go), the gate from ReadCaps and the run counts, the agents from the
// agents table and the event log.

// MachinesView is the page's model on top of the cards of MachinesPage.
type MachinesView struct {
	Solo      bool // one machine and no session_machines: the "This machine" card
	Slots     int  // max_concurrent
	InUse     int  // working and judging runs: what max_concurrent counts
	Free      int
	Ready     int    // ready tasks a pass would start; -1 unknown
	ReadyWarn string // set when slots are free while tasks are ready
	Gate      SpawnGate
	Cards     []MachineView
	Agents    AgentsView
	AnySeen   bool
}

// ReadyText is the ready count as the tile shows it.
func (v *MachinesView) ReadyText() string {
	if v.Ready < 0 {
		return "unknown"
	}
	return strconv.Itoa(v.Ready)
}

// SpawnGate says whether a session can start now and why not, with every check the runner applies before a start.
type SpawnGate struct {
	Open     bool
	Sentence string
	Note     string
	Checks   []GateCheck
}

// GateCheck is one input of the gate: what it reads now, its limit, and a word (Tone colours the chip: ok, warn, bad).
type GateCheck struct {
	Name, Help, Now, Limit, Word, Tone string
}

// MachineView is one machine's card.
type MachineView struct {
	ID, Name, Title  string // Title is the label, or "This machine" on a single-machine factory
	Alias            bool   // Title is a label from obs_machine_labels, so the name shows beside it
	Role             string // Coordinator, Session machine, Standalone
	State, StateTone string // Online (ok), Asleep (warn), Offline (bad)
	Seen             string
	Stale            bool
	Tags             []string // mode and other labels
	NoReading        string
	Meters           []MeterRow
	Running          []RunLink
	Down             bool
}

// MeterRow is one gauge of a card: a <meter> (Kind "meter"), a <progress> without state colour (Kind "bar") or no
// bar when there is no reading (Kind "").
type MeterRow struct {
	Label, Kind, Aria              string
	Max, Value, Low, High, Optimum string
	Text, Word, Tone, Sub          string
}

// RunLink is a session running on a machine, linked to its task page when there is one.
// RunLink is a run on a machine: its task page and, as a second link, the run in the Investigate view.
type RunLink struct{ Task, Href, InvestigateHref string }

// AgentsView is the Agents panel: filter chips and sortable heads are links, so a view can be shared.
type AgentsView struct {
	Show      string // all, live, queued, ended
	Live      int
	Chips     []AgentChip
	Heads     []SortHead
	Rows      []AgentRow
	Empty     string
	EmptyLink string
	EmptyHref string
	Unread    string // the agents table could not be read
}

type AgentChip struct {
	Label, Href string
	N           int
	Current     bool
}

type SortHead struct {
	Label, Href, Sort string // Sort: ascending, descending or "" (not the sorted column)
	Num               bool
}

// AgentRow is one session: live and recently ended ones from the agents table, queued ones from the ready tasks.
type AgentRow struct {
	Name, Href, Role, Model, Machine, State, Tone, Elapsed, Activity string
	InvestigateHref                                                  string // a task session's run in the Investigate view
	HistoryHref                                                      string // its long page (view=history), for prompts and actions
	order                                                            int    // live 0, queued 1, ended or stale 2
	secs                                                             int64  // elapsed; -1 unknown
	runState                                                         string // a live task or judge session: its run's state
}

// gateCache keeps one ReadCaps answer a minute: reading the caps sums the week's session transcripts.
type gateCache struct {
	mu   sync.Mutex
	at   time.Time
	caps Caps
}

const (
	agentsEndedWithin = 24 * time.Hour
	agentsEndedMax    = 20
	swapScaleMB       = 8192 // swap has no limit: its bar is drawn on this scale, or on the reading when it is larger
)

func (s *obsServer) gateCaps() Caps {
	s.mgate.mu.Lock()
	defer s.mgate.mu.Unlock()
	now := s.now()
	if s.mgate.at.IsZero() || now.Sub(s.mgate.at) > time.Minute || now.Before(s.mgate.at) {
		s.mgate.caps, s.mgate.at = s.r.ReadCaps(now), now
	}
	c := s.mgate.caps
	c.MemMB = MemAvailableMB() // cheap, and the card beside it reads it now too
	return c
}

// machinesView builds the page: the cards of machinesPage plus the capacity, the gate and the agents.
func (s *obsServer) machinesView(o *Obs, p *obsPage) *MachinesPage {
	mp := s.machinesPage(o)
	r, st, me := s.r, s.r.Store, s.r.Machine()
	now := s.now()
	v := &MachinesView{Slots: mp.Cap, AnySeen: mp.AnySeen()}
	v.Solo = !placementOn(st) && len(mp.Cards) == 1

	working, _, _ := r.runCounts()
	v.InUse, v.Free = working, max(0, mp.Cap-working)
	v.Ready = -1
	var ready []Task
	if cands, err := r.Candidates(); err == nil {
		for _, t := range cands {
			if t.Kind != KindRelease && !r.ProjectDraining(t.Project) {
				ready = append(ready, t)
			}
		}
		v.Ready = len(ready)
	}
	v.Gate = s.spawnGate(s.gateCaps())
	if v.Free > 0 && v.Ready > 0 {
		v.ReadyWarn = fmt.Sprintf("%s free while %s ready.", plural(v.Free, "slot is", "slots are"), plural(v.Ready, "task is", "tasks are"))
		if v.Gate.Open {
			v.ReadyWarn += " The gate is open, so the next runner pass should start them; if this stays, check the runner."
		} else {
			v.ReadyWarn += " The spawn gate is closed: " + v.Gate.Reason() + "."
		}
	}

	labels := MachineLabels(st.Cfg("obs_machine_labels"))
	for i, c := range mp.Cards {
		v.Cards = append(v.Cards, s.machineCard(i, c, mp.Cap, labels, v.Solo, me, p, now))
	}
	v.Agents = s.agentsView(o, p, ready, v.Gate, labels, me, now)
	mp.View = v
	return mp
}

// Reason is why the gate is closed, as one clause.
func (g SpawnGate) Reason() string {
	return strings.TrimPrefix(g.Sentence, "No session starts now: ")
}

// spawnGate applies the checks of a runner pass, in its order: drain mode, the dispatch caps (usage, memory, budget),
// max_waiting, then max_concurrent. It reads the run counts without the side effects of waitingBlock.
func (s *obsServer) spawnGate(c Caps) SpawnGate {
	r, st := s.r, s.r.Store
	var g SpawnGate
	add := func(name, help, now, limit, word, tone string) {
		g.Checks = append(g.Checks, GateCheck{name, help, now, limit, word, tone})
	}
	block := c.DispatchBlock(st, "")
	working, waits, runErr := r.runCounts()
	maxC, maxW := cfgInt(st, "max_concurrent"), cfgInt(st, "max_waiting")
	reasons := []string{}
	if r.Draining() {
		reasons = append(reasons, "drain mode is on (`hivemill resume` lifts it)")
	}
	if block != "" {
		reasons = append(reasons, block)
	}
	if runErr == nil && waits >= maxW {
		reasons = append(reasons, fmt.Sprintf("max_waiting=%d: %d runs wait for CI, a merge or the owner", maxW, waits))
	}
	if runErr == nil && working >= maxC {
		reasons = append(reasons, fmt.Sprintf("max_concurrent=%d runs are working", maxC))
	}
	if runErr != nil {
		reasons = append(reasons, runErr.Error())
	}
	g.Open = len(reasons) == 0
	if g.Open {
		g.Sentence = "A session can start now: every check below passes."
	} else {
		g.Sentence = "No session starts now: " + reasons[0]
	}
	if c.Probe {
		g.Note = "The usage reading is stale: one probe run may start to refresh it, and no second one until it is fresh."
	}

	capWord := func(n, limit int) (string, string) {
		if n >= limit {
			return "At cap", "bad"
		}
		return "OK", "ok"
	}
	if runErr != nil {
		add("Run state", "The runs could not be read", "unreadable", "", "Unknown", "bad")
	} else {
		w, t := capWord(working, maxC)
		add("Sessions working", "Working and judging runs, on every machine", strconv.Itoa(working), "max_concurrent "+strconv.Itoa(maxC), w, t)
		w, t = capWord(waits, maxW)
		add("Runs waiting", "Waiting for CI, a merge or the owner", strconv.Itoa(waits), "max_waiting "+strconv.Itoa(maxW), w, t)
	}
	if r.Draining() {
		add("Drain mode", "No new run starts while it is on", "on", "hivemill resume lifts it", "On", "bad")
	} else {
		add("Drain mode", "No new run starts while it is on", "off", "", "Off", "ok")
	}

	u := c.Usage
	age := "none"
	if u.Found && u.AgeS >= 0 {
		age = dur(int64(u.AgeS)) + " old"
	}
	switch why := c.UsageUnknown(st); {
	case why == "":
		add("Usage reading", "The plan usage the status line writes", age, "usage_max_age_s "+st.Cfg("usage_max_age_s"), "Fresh", "ok")
	case c.Probe:
		add("Usage reading", why, age, "usage_max_age_s "+st.Cfg("usage_max_age_s"), "Stale", "warn")
	default:
		add("Usage reading", why, age, "usage_max_age_s "+st.Cfg("usage_max_age_s"), "Unknown", "bad")
	}
	pct := func(name, key string, p *float64) {
		limit := cfgInt(st, key)
		if p == nil {
			add(name, "", "no reading", key+" "+strconv.Itoa(limit)+"%", "Unknown", "")
			return
		}
		w, t := "OK", "ok"
		switch {
		case *p >= float64(limit):
			w, t = "Over cap", "bad"
		case *p >= float64(limit)-10:
			w, t = "Near cap", "warn"
		}
		add(name, "", fmt.Sprintf("%.0f%%", *p), key+" "+strconv.Itoa(limit)+"%", w, t)
	}
	pct("5-hour usage", "max_five_hour_pct", u.FiveHour)
	pct("Weekly usage", "max_seven_day_pct", u.SevenDay)
	if d := c.daily; d.problem != "" {
		add("Daily usage", d.problem, "unreadable", "max_day_pct "+st.Cfg("max_day_pct"), "Unknown", "bad")
	} else if d.limit > 0 {
		if !d.Ready {
			add("Daily usage", "Waiting for today's baseline", "no baseline", fmt.Sprintf("max_day_pct %.1f", d.limit), "Waiting", "")
		} else {
			used := d.Peak - d.Base
			w, t := "OK", "ok"
			if used > d.limit {
				w, t = "Over cap", "bad"
			}
			add("Daily usage", "Weekly percentage points since the day began", fmt.Sprintf("%.1f", used), fmt.Sprintf("max_day_pct %.1f", d.limit), w, t)
		}
	}

	memHelp := "Memory available on this machine"
	if placementOn(st) {
		memHelp += "; each session machine needs machine_mem_floor_mb (see its card)"
	}
	switch {
	case c.MemMB < 0:
		add("Memory", memHelp, "unknown", fmt.Sprintf("mem_floor_mb %d", c.MemMin), "Unknown", "")
	case c.MemMB < c.MemMin:
		add("Memory", memHelp, memGB(&c.MemMB), fmt.Sprintf("floor %s", mbGB(c.MemMin)), "Low", "bad")
	default:
		add("Memory", memHelp, memGB(&c.MemMB), fmt.Sprintf("floor %s", mbGB(c.MemMin)), "OK", "ok")
	}
	if c.HasWeek {
		w, t := "OK", "ok"
		if c.WeekUSD >= c.WeekCap {
			w, t = "Reached", "bad"
		}
		add("Weekly budget", "Session cost of the last 7 days, all projects", usd(c.WeekUSD), "weekly_budget_usd "+usd(c.WeekCap), w, t)
	}
	if c.HasDay {
		top, topUSD := "", 0.0
		for pr, v := range c.TodayUSD {
			if v > topUSD || (v == topUSD && pr < top) {
				top, topUSD = pr, v
			}
		}
		w, t := "OK", "ok"
		if top != "" && topUSD >= c.DayCap {
			w, t = "Reached", "bad"
		}
		help := "The project that spent the most today"
		if top != "" {
			help += ": " + top
		}
		add("Project budget today", help, usd(topUSD), "project_daily_budget_usd "+usd(c.DayCap), w, t)
	}
	return g
}

func mbGB(mb int) string { return memGB(&mb) }

func fnum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// machineCard turns one card of machinesPage into the v2 card: role, state, gauges and what runs there.
func (s *obsServer) machineCard(i int, c MachineCard, slots int, labels map[string]string, solo bool, me string, p *obsPage, now time.Time) MachineView {
	st := s.r.Store
	m := MachineView{ID: "m" + strconv.Itoa(i), Name: c.Name, Title: c.Name, Down: c.Down}
	if l := labels[c.Name]; l != "" && l != c.Name {
		m.Title, m.Alias = l, true
	}
	if solo {
		m.Title, m.Alias = "This machine", true
	}
	switch {
	case solo:
		m.Role = "Standalone"
	case c.Coordinator:
		m.Role = "Coordinator"
	default:
		m.Role = "Session machine"
		if s.r.cloneMode(c.Name) {
			m.Tags = append(m.Tags, "clone mode")
		} else {
			m.Tags = append(m.Tags, "shared home")
		}
	}
	state := strings.ToLower(c.hcState)
	switch {
	case c.Coordinator:
		m.State, m.StateTone = "Online", "ok"
	case strings.Contains(state, "sleep") || strings.Contains(state, "suspend"):
		m.State, m.StateTone = "Asleep", "warn"
	case c.Down:
		m.State, m.StateTone = "Offline", "bad"
	default:
		m.State, m.StateTone = "Online", "ok"
	}
	if age, stale := obsFreshness(c.LastSeen, now); age != "" {
		m.Seen, m.Stale = "Last event "+age+" ago", stale
	} else {
		m.Seen = "No event yet"
	}

	n := len(c.Running)
	m.Meters = append(m.Meters, MeterRow{Label: "Sessions", Kind: "meter", Max: fnum(float64(max(slots, n, 1))), Value: strconv.Itoa(n),
		Text: fmt.Sprintf("%d of %d", n, slots), Sub: "slots, max_concurrent", Aria: fmt.Sprintf("Sessions on %s: %d of %d slots", c.Name, n, slots)})
	if c.Down && c.MemMB == nil && c.DiskPct == nil && c.Load1 == nil {
		m.NoReading = "No readings: the machine is " + strings.ToLower(m.State) + "."
	} else {
		m.Meters = append(m.Meters, memMeter(c, st), swapMeter(c), diskMeter(c, st), loadMeter(c))
	}
	for _, x := range c.Running {
		l := RunLink{Task: x.Task}
		if x.Key != "" {
			l.Href, l.InvestigateHref = p.Q("/task", "k", x.Key), p.InvestigateTaskQ(x.Key)
		}
		m.Running = append(m.Running, l)
	}
	return m
}

func memMeter(c MachineCard, st Store) MeterRow {
	floor := cfgInt(st, "machine_mem_floor_mb")
	key := "machine_mem_floor_mb"
	if c.Coordinator {
		floor, key = cfgInt(st, "mem_floor_mb"), "mem_floor_mb"
	}
	row := MeterRow{Label: "Memory", Sub: "floor " + mbGB(floor) + ", " + key}
	if c.MemMB == nil {
		row.Text = "no reading"
		return row
	}
	mb := *c.MemMB
	full := max(mb, 4*floor, 1)
	row.Kind, row.Max, row.Value, row.Low, row.High, row.Optimum = "meter", strconv.Itoa(full), strconv.Itoa(mb), strconv.Itoa(floor), strconv.Itoa(2*floor), strconv.Itoa(full)
	row.Text = memGB(&mb) + " free"
	switch {
	case mb < floor:
		row.Word, row.Tone = "Low", "bad"
	case mb < 2*floor:
		row.Word, row.Tone = "Tight", "warn"
	default:
		row.Word, row.Tone = "OK", "ok"
	}
	row.Aria = fmt.Sprintf("Memory free on %s: %s, %s", c.Name, row.Text, row.Word)
	return row
}

func swapMeter(c MachineCard) MeterRow {
	row := MeterRow{Label: "Swap", Sub: "in use; no limit applies"}
	if c.SwapMB == nil {
		row.Text = "no reading"
		return row
	}
	mb := *c.SwapMB
	row.Kind, row.Max, row.Value = "bar", strconv.Itoa(max(mb, swapScaleMB)), strconv.Itoa(mb)
	row.Text = memGB(&mb) + " used"
	row.Aria = fmt.Sprintf("Swap in use on %s: %s, drawn on an 8 GB scale", c.Name, row.Text)
	return row
}

func diskMeter(c MachineCard, st Store) MeterRow {
	trim := cfgInt(st, "disk_trim_pct")
	row := MeterRow{Label: "Disk", Sub: fmt.Sprintf("trims at %d%%, disk_trim_pct", trim)}
	if c.DiskPct == nil {
		row.Text = "no reading"
		return row
	}
	d := *c.DiskPct
	low := trim * 85 / 100
	row.Kind, row.Max, row.Value, row.Low, row.High, row.Optimum = "meter", "100", strconv.Itoa(d), strconv.Itoa(low), strconv.Itoa(trim), "0"
	row.Text = strconv.Itoa(d) + "% used"
	switch {
	case d > trim:
		row.Word, row.Tone = "Over trim", "bad"
	case d >= low:
		row.Word, row.Tone = "Near trim", "warn"
	default:
		row.Word, row.Tone = "OK", "ok"
	}
	row.Aria = fmt.Sprintf("Disk used on %s: %s, %s", c.Name, row.Text, row.Word)
	return row
}

func loadMeter(c MachineCard) MeterRow {
	row := MeterRow{Label: "Load", Sub: fmt.Sprintf("1-minute average; over %.1f per CPU is overloaded", overloadPerCPU)}
	if c.Load1 == nil || c.CPUs <= 0 {
		row.Text = "no reading"
		return row
	}
	l, cpus := *c.Load1, float64(c.CPUs)
	full := max(l, 2*cpus)
	row.Kind, row.Max, row.Value, row.Low, row.High, row.Optimum = "meter", fnum(full), fnum(l), fnum(cpus), fnum(overloadPerCPU*cpus), "0"
	row.Text = fmt.Sprintf("%.1f on %d CPUs", l, c.CPUs)
	switch {
	case l > overloadPerCPU*cpus:
		row.Word, row.Tone = "Overloaded", "bad"
	case l >= cpus:
		row.Word, row.Tone = "Busy", "warn"
	default:
		row.Word, row.Tone = "OK", "ok"
	}
	row.Aria = fmt.Sprintf("Load on %s: %s, %s", c.Name, row.Text, row.Word)
	return row
}

// agentRec is one row of the agents table.
type agentRec struct{ Name, Role, Task, Status, Model, SID, Started, Ended string }

// obsAgents reads the live sessions of the runner's roles and the most recently ended ones (read only).
func (s *SQLite) obsAgents() ([]agentRec, error) {
	rows, err := s.db.Query(`SELECT name, role, COALESCE(task_id,''), status, COALESCE(model,''), COALESCE(session_id,''),
		COALESCE(started,''), COALESCE(ended,'') FROM agents WHERE role IN ('task','task-judge','planner','boss')
		AND (status IN ('live','starting') OR ended IS NOT NULL) ORDER BY (status IN ('live','starting')) DESC, COALESCE(ended,'') DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentRec
	for rows.Next() {
		var a agentRec
		if err := rows.Scan(&a.Name, &a.Role, &a.Task, &a.Status, &a.Model, &a.SID, &a.Started, &a.Ended); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// staleSession says why a task or judge session the agents table records as live is not live ("" = it is): the runner
// marks the row exited when it closes the session, but a run that ended on another path (a crash, a lost machine, a
// failed close) can leave it live for good. The run is the lifecycle record: a session is live only while its run is
// unfinished and still names it. The boss and the planner have no run and are not judged here.
func staleSession(a agentRec, run *Run) string {
	switch {
	case run == nil:
		return "no run is recorded for its task"
	case run.Ended != "" || !Active(run.State):
		return "its run " + or(run.Outcome, run.State)
	case a.Role == "task" && run.Agent != "" && run.Agent != a.Name,
		a.Role == "task-judge" && len(run.Judges) > 0 && !slices.Contains(run.Judges, a.Name):
		return "a newer session took over its run"
	}
	return ""
}

var agentRoleWord = map[string]string{"task": "task", "task-judge": "judge", "planner": "planner", "boss": "boss"}

var runStateWord = map[string]string{Working: "working", Gated: "waiting for CI", Judging: "judging", Judged: "judged, waiting to merge",
	Merging: "merging"}

// eventAgo is "prompt sent, 4m ago" for an event.
func eventAgo(e Event, now time.Time) string {
	name := strings.NewReplacer(".", " ", "_", " ").Replace(e.Event)
	at := evTime(e)
	if at.IsZero() {
		return name
	}
	return name + ", " + dur(int64(max(0, now.Sub(at).Seconds()))) + " ago"
}

func newestEvent(evs []Event) (Event, bool) {
	var best Event
	found := false
	for _, e := range evs {
		if !found || !evTime(e).Before(evTime(best)) {
			best, found = e, true
		}
	}
	return best, found
}

func (s *obsServer) agentsView(o *Obs, p *obsPage, ready []Task, gate SpawnGate, labels map[string]string, me string, now time.Time) AgentsView {
	var av AgentsView
	q := p.Sel
	if q == nil {
		q = url.Values{}
	}
	av.Show = q.Get("agents")
	switch av.Show {
	case "live", "queued", "ended":
	default:
		av.Show = "all"
	}
	label := func(m string) string {
		if m == "" || m == localMachine {
			m = me
		}
		return or(labels[m], m)
	}
	runs := map[string]*Run{}
	list, runsErr := s.r.Store.Runs()
	for i := range list {
		runs[list[i].Task] = &list[i]
	}
	var all []AgentRow
	sq, err := s.r.sq()
	var recs []agentRec
	if err == nil {
		recs, err = sq.obsAgents()
	}
	if err != nil {
		av.Unread = "The agents table could not be read: " + err.Error()
	}
	ended := 0
	for _, a := range recs {
		live := a.Status == "live" || a.Status == "starting"
		start, end := parseTS(a.Started), parseTS(a.Ended)
		stale := ""
		if live && runsErr == nil && a.Task != "" && (a.Role == "task" || a.Role == "task-judge") {
			if stale = staleSession(a, runs[a.Task]); stale != "" {
				live, end = false, start // ended when its run did, or else no later than it is known to have started
				if run := runs[a.Task]; run != nil && !parseTS(run.Ended).IsZero() {
					end = parseTS(run.Ended)
				}
			}
		}
		if !live && (end.IsZero() || now.Sub(end) > agentsEndedWithin || ended >= agentsEndedMax) {
			continue
		}
		row := AgentRow{Name: a.Name, Role: or(agentRoleWord[a.Role], a.Role), Model: or(a.Model, "-"), secs: -1}
		key := ""
		if a.Task != "" && a.Role != "planner" && a.Role != "boss" {
			row.Name = a.Task
			key = TaskKey(me, a.Task)
			if o.Tasks[key] != nil {
				row.Href, row.InvestigateHref = p.Q("/task", "k", key), p.InvestigateTaskQ(key)
				row.HistoryHref = p.Q("/task", "k", key, "view", "history")
			}
		}
		sess := o.Sessions[a.SID]
		switch {
		case sess != nil && sess.Machine != "":
			row.Machine = label(sess.Machine)
		case runs[a.Task] != nil && a.Role == "task": // a judge runs on the coordinator, wherever its task runs
			row.Machine = label(runs[a.Task].Machine)
		default:
			row.Machine = label(me)
		}
		if row.Model == "-" && sess != nil && sess.Model != "" {
			row.Model = sess.Model
		}
		var evs []Event
		if sess != nil {
			evs = sess.Events
		}
		if t := o.Tasks[key]; key != "" && t != nil {
			evs = t.Events
		}
		if live {
			row.State, row.Tone, row.order = "Live", "ok", 0
			if run := runs[a.Task]; run != nil {
				row.runState = run.State
			}
			av.Live++
			if !start.IsZero() {
				row.secs = int64(max(0, now.Sub(start).Seconds()))
			}
			var bits []string
			if run := runs[a.Task]; key != "" && run != nil {
				if w := runStateWord[run.State]; w != "" {
					if run.Round > 1 {
						w += ", round " + strconv.Itoa(run.Round)
					}
					bits = append(bits, w)
				}
			}
			if e, ok := newestEvent(evs); ok {
				bits = append(bits, "last: "+eventAgo(e, now))
			}
			row.Activity = or(strings.Join(bits, "; "), "not recorded")
		} else if stale != "" {
			ended++
			row.State, row.Tone, row.order = "Stale", "warn", 2
			if !start.IsZero() && !end.Before(start) {
				row.secs = int64(end.Sub(start).Seconds())
			}
			row.Activity = "recorded live, but " + stale
			if !end.IsZero() {
				row.Activity += " " + dur(int64(max(0, now.Sub(end).Seconds()))) + " ago"
			}
		} else {
			ended++
			row.State, row.Tone, row.order = "Ended", "", 2
			if !start.IsZero() && !end.Before(start) {
				row.secs = int64(end.Sub(start).Seconds())
			}
			row.Activity = "ended " + dur(int64(max(0, now.Sub(end).Seconds()))) + " ago"
		}
		if row.secs >= 0 {
			row.Elapsed = dur(row.secs)
		} else {
			row.Elapsed = "-"
		}
		all = append(all, row)
	}
	for _, t := range ready {
		row := AgentRow{Name: t.ID, Role: "task", Model: "-", Machine: "-", State: "Queued", Tone: "warn", Elapsed: "-", order: 1, secs: -1}
		if k := TaskKey(me, t.ID); o.Tasks[k] != nil {
			row.Href = p.Q("/task", "k", k)
		}
		if gate.Open {
			row.Activity = "ready; starts at the next free slot"
		} else {
			row.Activity = "ready; held: " + gate.Reason()
		}
		all = append(all, row)
	}

	counts := map[string]int{"all": len(all)}
	for _, x := range all {
		counts[[]string{"live", "queued", "ended"}[x.order]]++
	}
	sortKey, dir := q.Get("sort"), q.Get("dir")
	switch sortKey {
	case "agent", "role", "machine", "elapsed":
	default:
		sortKey = ""
	}
	if dir != "asc" {
		dir = "desc"
	}
	keep := func(kv ...string) string {
		if av.Show != "all" {
			kv = append(kv, "agents", av.Show)
		}
		return p.Q("/machines", kv...) + "#agents"
	}
	for _, c := range []struct{ id, label string }{{"all", "All"}, {"live", "Live"}, {"queued", "Queued"}, {"ended", "Ended"}} {
		kv := []string{}
		if sortKey != "" {
			kv = append(kv, "sort", sortKey, "dir", dir)
		}
		if c.id != "all" {
			kv = append(kv, "agents", c.id)
		}
		av.Chips = append(av.Chips, AgentChip{Label: c.label, N: counts[c.id], Href: p.Q("/machines", kv...) + "#agents", Current: c.id == av.Show})
	}
	for _, h := range []struct {
		label, key string
		num        bool
	}{{"Agent", "agent", false}, {"Role", "role", false}, {"Model", "", false}, {"Machine", "machine", false}, {"State", "", false},
		{"Elapsed", "elapsed", true}, {"Activity", "", false}} {
		sh := SortHead{Label: h.label, Num: h.num}
		if h.key != "" {
			next := "asc"
			if h.key == "elapsed" {
				next = "desc"
			}
			if h.key == sortKey {
				sh.Sort = map[string]string{"asc": "ascending", "desc": "descending"}[dir]
				next = map[string]string{"asc": "desc", "desc": "asc"}[dir]
			}
			sh.Href = keep("sort", h.key, "dir", next)
		}
		av.Heads = append(av.Heads, sh)
	}

	var rows []AgentRow
	for _, x := range all {
		if av.Show == "all" || []string{"live", "queued", "ended"}[x.order] == av.Show {
			rows = append(rows, x)
		}
	}
	less := func(a, b AgentRow) bool {
		switch sortKey {
		case "agent":
			return a.Name < b.Name
		case "role":
			return a.Role < b.Role
		case "machine":
			return a.Machine < b.Machine
		case "elapsed":
			return a.secs < b.secs
		}
		if a.order != b.order {
			return a.order < b.order
		}
		return a.secs > b.secs
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if sortKey != "" && dir == "desc" {
			return less(rows[j], rows[i])
		}
		return less(rows[i], rows[j])
	})
	av.Rows = rows
	if len(rows) == 0 {
		switch av.Show {
		case "all":
			av.Empty = "No agent is live, queued or ended in the last 24 hours. Sessions appear here when the runner starts a task, a judge, the planner or the boss."
			av.EmptyLink, av.EmptyHref = "See the board", p.Q("/board")
		default:
			av.Empty = "No " + av.Show + " agent right now."
			av.EmptyLink, av.EmptyHref = "Show all agents", p.Q("/machines")+"#agents"
		}
	}
	return av
}
