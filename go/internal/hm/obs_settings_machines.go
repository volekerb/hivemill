package hm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Settings, Machines & environments (/settings/machines, docs/design/obs-ui.md "Settings"): which machines take task
// sessions, in which mode, under which caps. It reads what the runner already records: session_machines, the
// machine_<name>_mode keys that `hivemill machine add` writes, the machine_label.<name> keys, the cached summary's
// readings. It changes three things, each through Store.SetCfg (the path of `hivemill config`) and a console.change
// event: the session cap and memory floors (a floor only rises here), a machine's label, and whether a machine is in
// session_machines (owner-reserved, so only through a confirm step). It never opens ssh: adding a machine stays the
// `hivemill machine add` command, shown as a checklist.

// setSrc is a policy-source badge: where a value comes from.
type setSrc struct{ Word, Title string }

var (
	sysSrcDefault = setSrc{"default", "The built-in default"}
	sysSrcConfig  = setSrc{"config", "Set in the factory config (hivemill config)"}
)

// cfgSrc is where key's value comes from: config when the DB holds one, else the default.
func (s *obsServer) cfgSrc(key string) setSrc {
	if st, ok := s.r.Store.(interface{ CfgStored(string) (string, bool) }); ok {
		if _, set := st.CfgStored(key); set {
			return sysSrcConfig
		}
		return sysSrcDefault
	}
	if strings.TrimSpace(s.r.Store.Cfg(key)) != Defaults[key] {
		return sysSrcConfig
	}
	return sysSrcDefault
}

// cfgKeysLike lists the stored config keys that start with prefix, sorted.
func (s *SQLite) cfgKeysLike(prefix string) []string {
	rows, err := s.db.Query(`SELECT key FROM hm_config WHERE substr(key,1,?)=? ORDER BY key`, len(prefix), prefix)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out
}

// sysRow is one form row of a settings page that is not on Limits.
type sysRow struct {
	Key, Name, Help, Unit string
	Value                 string // what the input holds: the value, or what was entered when it failed
	Src                   setSrc
	Err                   string
}

// setFact is one read-only fact about a machine.
type setFact struct{ Name, Value, Tone string }

// setMachine is one registered machine.
type setMachine struct {
	ID, Name, Title string
	Coordinator     bool
	Mode, ModeHelp  string
	ModeSrc         setSrc
	Listed          bool
	Order           int // its place in session_machines, from 1; 0 = not listed
	State, Tone     string
	LastSeen        string
	Running         int
	Label           sysRow
	Facts           []setFact
	CanList         bool // set up but not listed: "Place sessions here"
	CanUnlist       bool
}

// setMachines is the model of /settings/machines.
type setMachines struct {
	Solo      bool
	Placement bool // session_machines is set
	Cap       []sysRow
	CapErr    bool
	Machines  []setMachine
	List      string // session_machines as it is
	AddCmd    string
	ListCmd   string
	NoReading string
	Peers     []peerFactory // machines running their own factory, read from their pulled logs
}

// sysConfirm is the second step of an owner-reserved change: it restates old -> new and the effect.
type sysConfirm struct {
	Action, Verb, What, Key, Old, New, Effect string
	Fields                                    [][2]string // hidden fields posted again with confirm=yes
	Back                                      string
}

// floorUpOnly are the memory floors the console may only raise (docs/adr/0010-obs-console-writes.md).
var floorUpOnly = map[string]bool{"mem_floor_mb": true, "machine_mem_floor_mb": true}

// machineCapKeys are the keys of the capacity form, in its order. machine_mem_floor_mb shows only with placement on:
// without session_machines it applies to no machine.
func machineCapKeys(placement bool) []string {
	if placement {
		return []string{"max_concurrent", "mem_floor_mb", "machine_mem_floor_mb"}
	}
	return []string{"max_concurrent", "mem_floor_mb"}
}

var machineCapText = map[string][3]string{
	"max_concurrent":       {"Sessions at one time", "Working and judging runs, over all machines together. There is no cap per machine yet. Only decreases here; raising it adds cost, so raise it in the boss chat.", ""},
	"mem_floor_mb":         {"Memory floor, this machine", "No new run starts while this machine has less memory available.", "MB"},
	"machine_mem_floor_mb": {"Memory floor, session machines", "A machine in the placement list needs this much memory available to take a new task session.", "MB"},
}

// checkMachineCap refuses a capacity value: max_concurrent as on Limits, a floor only upward.
func checkMachineCap(k, old, v string) error {
	if k == "max_concurrent" {
		return consoleCheck(k, old, v)
	}
	n, err := strconv.Atoi(v)
	if v == "" {
		return fmt.Errorf("enter a value")
	}
	if err != nil || n <= 0 {
		return fmt.Errorf("enter a whole number of MB above 0")
	}
	if !floorUpOnly[k] {
		return nil
	}
	o, err := strconv.Atoi(strings.TrimSpace(old))
	if err != nil || o < 0 {
		return fmt.Errorf("the current floor could not be verified; correct it in the boss chat")
	}
	if n < o {
		return fmt.Errorf("a guardrail only tightens here: at least %d MB; lower it in the boss chat", o)
	}
	return nil
}

// checkMachineLabel refuses a label that is not one short line.
func checkMachineLabel(v string) error {
	if utf8.RuneCountInString(v) > 40 {
		return fmt.Errorf("use at most 40 characters")
	}
	for _, c := range v {
		if unicode.IsControl(c) {
			return fmt.Errorf("use one line of text")
		}
	}
	return nil
}

// obsMachineLabelsMax bounds obs_machine_labels: the number of name=Label pairs and the whole value's length.
const obsMachineLabelsMax, obsMachineLabelsLen = 64, 2000

// checkObsMachineLabels refuses an obs_machine_labels value that MachineLabels would read differently from what was
// typed: an entry without =, an empty or invalid machine name, an empty or multi-line label, or a name given twice.
// Empty is valid: the pages show the machine names.
func checkObsMachineLabels(v string) error {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	if utf8.RuneCountInString(v) > obsMachineLabelsLen {
		return fmt.Errorf("use at most %d characters", obsMachineLabelsLen)
	}
	entries := strings.Split(v, ",")
	if len(entries) > obsMachineLabelsMax {
		return fmt.Errorf("use at most %d machines", obsMachineLabelsMax)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		name, label, ok := strings.Cut(e, "=")
		name, label = strings.TrimSpace(name), strings.TrimSpace(label)
		if !ok || name == "" || label == "" {
			return fmt.Errorf("write each machine as name=Label, separated by commas")
		}
		if !validMachine(name) {
			return fmt.Errorf("%q is not a machine name: letters, digits, dots, dashes and underscores", name)
		}
		if seen[name] {
			return fmt.Errorf("%s is named twice", name)
		}
		seen[name] = true
		if err := checkMachineLabel(label); err != nil {
			return fmt.Errorf("label of %s: %v", name, err)
		}
	}
	return nil
}

// machineNames are the registered machines: this one (the coordinator), the session_machines entries, then the
// machines `machine add` set up that are not listed. "local" and the core's own name are this machine.
func (s *obsServer) machineNames() (me string, listed []string, setUp map[string]bool, order []string) {
	st := s.r.Store
	me = s.r.Machine()
	list := csv(st.Cfg("session_machines"))
	core := ""
	if len(list) > 0 {
		core = s.coreName()
	}
	setUp = map[string]bool{}
	if sq, ok := st.(interface{ cfgKeysLike(string) []string }); ok {
		for _, k := range sq.cfgKeysLike("machine_") {
			if modeKey(k) {
				m := strings.TrimSuffix(strings.TrimPrefix(k, "machine_"), "_mode")
				setUp[m] = true
			}
		}
	}
	seen := map[string]bool{me: true}
	order = []string{me}
	for _, m := range list {
		if m == localMachine || m == core {
			m = me
		}
		listed = append(listed, m)
		if !seen[m] {
			seen[m], order = true, append(order, m)
		}
	}
	var rest []string
	for m := range setUp {
		if !seen[m] {
			rest = append(rest, m)
		}
	}
	sort.Strings(rest)
	return me, listed, setUp, append(order, rest...)
}

// settingsMachines builds the page. entered and errs re-show a failed capacity or label form.
func (s *obsServer) settingsMachines(sum *Summary, entered, errs map[string]string) *setMachines {
	st := s.r.Store
	me, listed, setUp, order := s.machineNames()
	v := &setMachines{Placement: len(listed) > 0, List: st.Cfg("session_machines")}
	v.Solo = len(order) == 1
	for _, k := range machineCapKeys(v.Placement) {
		t := machineCapText[k]
		row := sysRow{Key: k, Name: t[0], Help: t[1], Unit: t[2], Value: strings.TrimSpace(st.Cfg(k)), Src: s.cfgSrc(k)}
		if e, ok := entered[k]; ok {
			row.Value = e
		}
		row.Err = errs[k]
		v.CapErr = v.CapErr || row.Err != ""
		v.Cap = append(v.Cap, row)
	}
	readings := map[string]SummaryMachine{}
	if sum != nil {
		for _, m := range sum.Machines {
			readings[m.Name] = m
		}
	} else {
		v.NoReading = "No readings: the factory summary could not be built."
	}
	pos := map[string]int{}
	for i, m := range listed {
		if pos[m] == 0 {
			pos[m] = i + 1
		}
	}
	floor := cfgInt(st, "machine_mem_floor_mb")
	for i, name := range order {
		m := setMachine{ID: "m-" + strconv.Itoa(i), Name: name, Title: name, Coordinator: name == me, Order: pos[name]}
		m.Listed = m.Order > 0
		mode := strings.TrimSpace(st.Cfg("machine_" + name + "_mode"))
		switch {
		case m.Coordinator:
			m.Mode, m.ModeHelp, m.ModeSrc = "Coordinator", "Runs the runner and holds the factory database.", sysSrcDefault
		case mode == modeClone:
			m.Mode, m.ModeHelp, m.ModeSrc = "Clone", "Its own clone of each repo, over ssh; set up by hivemill machine add.", sysSrcConfig
		case mode == modeShared:
			m.Mode, m.ModeHelp, m.ModeSrc = "Shared home", "Recorded as shared: a refused or unfinished machine add leaves this. It takes sessions only if it shares this factory home.", sysSrcConfig
		default:
			m.Mode, m.ModeHelp, m.ModeSrc = "Shared home", "Uses this factory home over a share, at the same paths.", sysSrcDefault
		}
		if v.Solo {
			m.Title = "This machine"
		}
		lk := machineLabelKey + name
		m.Label = sysRow{Key: lk, Name: "Label", Help: "The name the Herdr app shows for this machine's sessions. Empty uses " + name + ".",
			Value: strings.TrimSpace(st.Cfg(lk)), Src: s.cfgSrc(lk)}
		if e, ok := entered[lk]; ok {
			m.Label.Value = e
		}
		m.Label.Err = errs[lk]
		if m.Label.Src == sysSrcDefault {
			m.Label.Src = setSrc{"default", "Not set: the machine's own name"}
		}

		r, read := readings[name]
		switch {
		case !read || (!r.Down && r.MemMB == nil): // no probe answered: neither online nor offline
			m.State, m.Tone = "No reading", ""
		case r.Down:
			m.State, m.Tone = "Offline", "bad"
		default:
			m.State, m.Tone = "Online", "ok"
		}
		if read {
			m.Running, m.LastSeen = r.Running, r.LastSeen
		}
		fact := func(n, val, tone string) { m.Facts = append(m.Facts, setFact{n, val, tone}) }
		switch {
		case m.Coordinator && !v.Placement:
			fact("Takes task sessions", "yes: every session runs here (session_machines is empty)", "")
		case m.Listed:
			fact("Takes task sessions", fmt.Sprintf("yes: place %d of %d in session_machines", m.Order, len(listed)), "")
		case m.Coordinator:
			fact("Takes task sessions", "only when no listed machine qualifies", "")
		default:
			fact("Takes task sessions", "no: set up, but not in session_machines", "warn")
		}
		if !m.Coordinator {
			if setUp[name] {
				fact("Setup", "hivemill machine add recorded machine_"+name+"_mode="+or(mode, "?"), "")
			} else {
				fact("Setup", "no machine add record: a shared-home machine needs none", "")
			}
		}
		if read && r.MemMB != nil {
			fact("Memory available", memGB(r.MemMB), "")
			if r.MemLow {
				m.Facts[len(m.Facts)-1].Tone = "bad"
				m.Facts[len(m.Facts)-1].Value += " (under the floor: no new session here)"
			}
			if r.Load1 != nil && r.CPUs > 0 {
				fact("Load", fmt.Sprintf("%.1f on %d CPUs", *r.Load1, r.CPUs), "")
			}
			if r.DiskPct != nil {
				fact("Disk used", strconv.Itoa(*r.DiskPct)+"%", "")
			}
		}
		if m.Coordinator {
			fact("Memory floor", strconv.Itoa(cfgInt(st, "mem_floor_mb"))+" MB (mem_floor_mb)", "")
		} else {
			fact("Memory floor", strconv.Itoa(floor)+" MB (machine_mem_floor_mb, the same for every session machine)", "")
		}
		m.CanUnlist = m.Listed
		m.CanList = !m.Listed && !m.Coordinator && setUp[name]
		v.Machines = append(v.Machines, m)
	}
	next := withMachine(csv(st.Cfg("session_machines")), "NAME")
	v.AddCmd = "hivemill machine add NAME --mode clone"
	v.ListCmd = "hivemill config session_machines " + strings.Join(next, ",")
	// Every machine this page already renders (this one, the listed and the set-up ones), under each of its names.
	skip := map[string]bool{me: true, localMachine: true}
	if raw := csv(st.Cfg("session_machines")); len(raw) > 0 {
		skip[s.coreName()] = true
		for _, m := range raw {
			skip[m] = true
		}
	}
	for _, m := range append(order, listed...) {
		skip[m] = true
	}
	v.Peers = s.peerFactories(skip, s.now())
	return v
}

// machinesConsole is the GET of /settings/machines.
func (s *obsServer) machinesConsole(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	cv.Tab = "machines"
	sum, _ := s.summaryReload(obsReloadRequested(req))
	cv.Machines = s.settingsMachines(sum, nil, nil)
	cv.Saved = savedLine(req.URL.Query().Get("saved"))
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: machines", cv, sum), http.StatusOK)
}

// postMachines is the POST of /settings/machines: op cap, label, list or unlist.
func (s *obsServer) postMachines(w http.ResponseWriter, req *http.Request, sess string) {
	f := req.PostForm
	switch f.Get("op") {
	case "cap":
		s.postMachineCap(w, req, sess)
	case "label":
		s.postMachineLabel(w, req, sess)
	case "list", "unlist":
		s.postMachineList(w, req, sess)
	default:
		http.Error(w, "op is cap, label, list or unlist", http.StatusBadRequest)
	}
}

func (s *obsServer) machinesFailed(w http.ResponseWriter, req *http.Request, sess string, entered, errs map[string]string) {
	cv := &consoleView{Tab: "machines", Signed: true, CSRF: csrfToken(sess)}
	sum, _ := s.summary() // validation keeps its entered values and never forces a POST refresh
	cv.Machines = s.settingsMachines(sum, entered, errs)
	for _, r := range cv.Machines.Cap {
		if r.Err != "" {
			cv.Errs = append(cv.Errs, consoleRow{Key: r.Key, Name: r.Name, Err: r.Err})
		}
	}
	for _, m := range cv.Machines.Machines {
		if m.Label.Err != "" {
			cv.Errs = append(cv.Errs, consoleRow{Key: m.Label.Key, Name: "Label of " + m.Name, Err: m.Label.Err})
		}
	}
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: machines", cv, sum), http.StatusUnprocessableEntity)
}

// postMachineCap saves the capacity form: all or nothing, each change audited.
func (s *obsServer) postMachineCap(w http.ResponseWriter, req *http.Request, sess string) {
	allowed := map[string]bool{}
	for _, k := range machineCapKeys(true) {
		allowed[k] = true
	}
	var keys []string
	for k := range req.PostForm {
		if k == "csrf" || k == "op" {
			continue
		}
		if !allowed[k] {
			http.Error(w, k+" is not editable here", http.StatusForbidden)
			return
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	type change struct{ key, old, val string }
	var changes []change
	entered, errs := map[string]string{}, map[string]string{}
	for _, k := range keys {
		v := strings.TrimSpace(req.PostForm.Get(k))
		old := strings.TrimSpace(s.r.Store.Cfg(k))
		if old == "" {
			old = Defaults[k]
		}
		if v == old {
			continue
		}
		entered[k] = v
		if err := checkMachineCap(k, old, v); err != nil {
			errs[k] = err.Error()
			continue
		}
		changes = append(changes, change{k, old, v})
	}
	if len(errs) > 0 {
		s.machinesFailed(w, req, sess, entered, errs)
		return
	}
	saved := 0
	for _, c := range changes {
		if err := s.r.Store.SetCfg(c.key, c.val); err != nil {
			errs[c.key] = err.Error()
			s.machinesFailed(w, req, sess, entered, errs)
			return
		}
		s.consoleAudit(req, c.key, c.old, c.val)
		saved++
	}
	settingsRedirect(w, req, "/settings/machines?saved="+strconv.Itoa(saved)+"#cap-h")
}

// registered reports whether m is a machine of the page.
func (s *obsServer) registered(m string) bool {
	_, _, _, order := s.machineNames()
	for _, x := range order {
		if x == m {
			return true
		}
	}
	return false
}

// postMachineLabel sets machine_label.<name> (empty clears it), for a registered machine only.
func (s *obsServer) postMachineLabel(w http.ResponseWriter, req *http.Request, sess string) {
	name := strings.TrimSpace(req.PostForm.Get("name"))
	if !validMachine(name) || !s.registered(name) {
		http.Error(w, fmt.Sprintf("no registered machine %q", name), http.StatusUnprocessableEntity)
		return
	}
	key := machineLabelKey + name
	v := strings.TrimSpace(req.PostForm.Get("label"))
	old := strings.TrimSpace(s.r.Store.Cfg(key))
	if v == old {
		settingsRedirect(w, req, "/settings/machines?saved=0")
		return
	}
	if err := checkMachineLabel(v); err != nil {
		s.machinesFailed(w, req, sess, map[string]string{key: v}, map[string]string{key: err.Error()})
		return
	}
	if err := s.r.Store.SetCfg(key, v); err != nil {
		s.machinesFailed(w, req, sess, map[string]string{key: v}, map[string]string{key: err.Error()})
		return
	}
	s.consoleAudit(req, key, old, v)
	settingsRedirect(w, req, "/settings/machines?saved=1")
}

// postMachineList adds a set-up machine to session_machines or takes one out. session_machines is owner-reserved, so
// the first POST shows the confirm step and only a POST with confirm=yes changes it.
func (s *obsServer) postMachineList(w http.ResponseWriter, req *http.Request, sess string) {
	op, name := req.PostForm.Get("op"), strings.TrimSpace(req.PostForm.Get("name"))
	me, listed, setUp, _ := s.machineNames()
	old := strings.TrimSpace(s.r.Store.Cfg("session_machines"))
	list := csv(old)
	isMe := func(x string) bool { return x == me || x == localMachine || (len(listed) > 0 && x == s.coreName()) }
	in := false
	for _, x := range listed {
		in = in || x == name
	}
	var next []string
	var verb, effect string
	running := len(s.r.activeRuns(s.coreName())[name])
	if name == me {
		running = len(s.r.activeRuns(s.coreName())[""])
	}
	switch op {
	case "unlist":
		if !in {
			http.Error(w, fmt.Sprintf("%s is not in session_machines", name), http.StatusUnprocessableEntity)
			return
		}
		for _, x := range list {
			if x != name && !(name == me && isMe(x)) {
				next = append(next, x)
			}
		}
		verb = "Stop placing sessions on " + name
		effect = fmt.Sprintf("New task sessions are no longer placed on %s. %s there now keep%s running. Nothing is removed from the machine: its hivemill, settings and mode stay, so you can put it back.",
			name, plural(running, "session", "sessions"), map[bool]string{true: "s", false: ""}[running == 1])
		if len(next) == 0 {
			effect += " The list becomes empty, so every session runs on this machine again."
		} else if name == me {
			effect += " This machine still takes a session when no listed machine qualifies."
		}
	case "list":
		if in || name == me || !setUp[name] {
			http.Error(w, fmt.Sprintf("%s is not a set-up machine outside session_machines: run hivemill machine add first", name), http.StatusUnprocessableEntity)
			return
		}
		next = withMachine(list, name)
		verb = "Place sessions on " + name
		effect = fmt.Sprintf("The runner may place new task sessions on %s when it has the memory and the fewest sessions.", name)
		if len(list) == 0 {
			effect += " The list was empty, so this machine is listed too, as local."
		}
	}
	val := strings.Join(next, ",")
	if req.PostForm.Get("confirm") != "yes" {
		c := &sysConfirm{Action: "/settings/machines", Verb: verb, What: "session_machines is owner-reserved: this step restates the change before it is made.",
			Key: "session_machines", Old: or(old, "(empty: this machine only)"), New: or(val, "(empty: this machine only)"), Effect: effect,
			Fields: [][2]string{{"op", op}, {"name", name}}, Back: "/settings/machines"}
		cv := &consoleView{Tab: "machines", Signed: true, CSRF: csrfToken(sess), SysConfirm: c}
		renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Confirm", cv), http.StatusOK)
		return
	}
	if err := s.r.Store.SetCfg("session_machines", val); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.consoleAudit(req, "session_machines", old, val)
	settingsRedirect(w, req, "/settings/machines?saved=1#"+url.PathEscape("mach-h"))
}

// peerFactory is a machine that runs its own runner and whose event log this console pulls (`hivemill obs pull`):
// not a machine this runner places sessions on. Its live sessions are read from the latest pulled copy.
type peerFactory struct {
	ID, Name string
	Pulled   string // the pull's age ("12m"); "" when no pull time is recorded
	Stale    string // set when the pull is missing or older than obsStaleAfter: what the page says in place of sessions
	Tasks    []peerSession
	Planner  peerRole
	Boss     peerRole
}

// peerSession is one task session open in a peer factory at its last pull.
type peerSession struct{ Task, State string }

// peerRole is whether a peer factory's planner or boss session was live at its last pull.
type peerRole struct{ Word, Tone string }

// peerEndEvents end every session of a task.
var peerEndEvents = map[string]bool{"run.merged": true, "task.merged": true, "task.failed": true, "task.cancelled": true,
	"task.unstartable": true, "run.reaped": true}

// peerSessions reads a pulled log's live sessions: the task sessions started and not yet ended, closed or ended with
// their task, in start order, and whether the planner and the boss are live (their newest event is not a loss).
func peerSessions(evs []Event) (tasks []peerSession, planner, boss peerRole) {
	type open struct {
		task, role string
		n          int
	}
	live := map[string]open{}
	n := 0
	roleState := map[string]string{} // planner/boss -> "live" or "down"
	for _, e := range evs {
		for _, who := range []string{PlannerName, BossName} {
			// Only what the session itself or its restart writes moves the state; a wake pass skipping it, or
			// another actor's `planner done`, says nothing about whether it is live.
			_, failed := e.Data["error"]
			switch {
			case e.Event == who+".lost", e.Event == who+".trust_prompt", e.Event == who+".restarted" && failed,
				e.Event == "session.ended" && e.Role == who:
				roleState[who] = "down"
			case e.Event == who+".restarted", e.Event == who+".woken", e.Event == who+".wake_acked",
				e.Event == "session.started" && e.Role == who:
				roleState[who] = "live"
			}
		}
		if e.TaskID == "" || e.Role == PlannerName || e.Role == BossName {
			continue
		}
		switch {
		case e.Event == "session.started" && e.Session != "":
			n++
			live[e.Session] = open{e.TaskID, e.Role, n}
		case e.Event == "session.ended" && e.Session != "":
			delete(live, e.Session)
		case e.Event == "session.closed" || e.Event == "judge.verdict" || peerEndEvents[e.Event]:
			role := e.Role
			if e.Event == "judge.verdict" {
				role = "judge" // a judge's session is done once it gives its verdict
			} else if e.Event != "session.closed" {
				role = ""
			}
			for sid, o := range live {
				if o.task == e.TaskID && (role == "" || o.role == role) {
					delete(live, sid)
				}
			}
		}
	}
	var opens []open
	for _, o := range live {
		opens = append(opens, o)
	}
	sort.Slice(opens, func(i, j int) bool { return opens[i].n < opens[j].n })
	for _, o := range opens {
		state := "working"
		if o.role == "judge" {
			state = "judging"
		}
		tasks = append(tasks, peerSession{o.task, state})
	}
	word := func(who string) peerRole {
		switch roleState[who] {
		case "live":
			return peerRole{"live", "ok"}
		case "down":
			return peerRole{"not live", "bad"}
		}
		return peerRole{"no record", ""}
	}
	return tasks, word(PlannerName), word(BossName)
}

// peerFactories lists the pulled machines this runner places no session on (skip: its own and its listed machines),
// each with its live sessions from the latest pull. A pull directory without a log or a pull time, or a pull older
// than obsStaleAfter, says so instead of showing sessions it cannot vouch for.
func (s *obsServer) peerFactories(skip map[string]bool, now time.Time) []peerFactory {
	dir := s.r.Env.ObsDir()
	dirs, _ := os.ReadDir(dir)
	type pull struct {
		p      peerFactory
		pulled time.Time
	}
	best := map[string]pull{}
	var names []string
	for _, d := range dirs {
		if !d.IsDir() || !labelRe.MatchString(d.Name()) || skip[d.Name()] {
			continue
		}
		src := ObsSource{Label: d.Name(), Path: filepath.Join(dir, d.Name(), "events.jsonl")}
		var meta pullMeta
		if b, err := os.ReadFile(filepath.Join(dir, d.Name(), "meta.json")); err == nil {
			_ = json.Unmarshal(b, &meta)
		}
		evs, machines, err := loadObs([]ObsSource{src})
		name := d.Name()
		if err == nil && len(machines) == 1 && machines[0] != "" {
			name = machines[0]
		}
		if skip[name] {
			continue
		}
		p := peerFactory{Name: name}
		age, old := obsFreshness(meta.Pulled, now)
		p.Pulled = age
		newest := ""
		for _, e := range evs {
			if parseTS(e.TS).After(parseTS(newest)) {
				newest = e.TS
			}
		}
		quiet, silent := obsFreshness(newest, now)
		_, statErr := os.Stat(src.Path)
		switch {
		case statErr != nil || err != nil:
			p.Stale = "no recent pull: no pulled log"
			if age != "" {
				p.Stale = "no recent pull: the log of the pull " + age + " ago is missing"
			}
		case age == "":
			p.Stale = "no recent pull: no pull time recorded"
		case old:
			p.Stale = "no recent pull, last " + pullMinutes(meta.Pulled, now) + " ago"
		case quiet == "":
			p.Stale = "no event in the pulled log"
		case silent:
			// A fresh pull of a runner that stopped writing: its last open sessions cannot be vouched for.
			p.Stale = "no recent event: the newest in the pull is " + pullMinutes(newest, now) + " old"
		default:
			p.Tasks, p.Planner, p.Boss = peerSessions(evs)
		}
		t := parseTS(meta.Pulled)
		if prev, ok := best[name]; ok && !t.After(prev.pulled) {
			continue // the same machine pulled under another label: keep the newest pull
		} else if !ok {
			names = append(names, name)
		}
		best[name] = pull{p, t}
	}
	sort.Strings(names)
	out := make([]peerFactory, 0, len(names))
	for i, n := range names {
		p := best[n].p
		p.ID = "peer-" + strconv.Itoa(i)
		out = append(out, p)
	}
	return out
}

// pullMinutes is the age of ts in whole minutes ("47 min").
func pullMinutes(ts string, now time.Time) string {
	return strconv.Itoa(int(now.Sub(parseTS(ts)).Minutes())) + " min"
}
