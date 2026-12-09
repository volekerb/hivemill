package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// /settings/agents: the four session roles (boss, planner, task worker, task judge) as label-and-control rows, each
// with where its value comes from. The model and effort keys are owner-reserved: a change goes through a confirm page
// that restates old -> new and the effect, then through Store.SetCfg (CheckModel refuses Fable) and console.change.
// The boss and planner start and stop through the same functions as `hivemill boss|planner start|stop`; a start
// needs the confirm page.

// The policy-source badges: where a value comes from.
const (
	srcDefault = "default"      // the built-in default (Defaults, or the copy of a role file in the binary)
	srcConfig  = "config"       // set with `hivemill config` (a row in hm_config)
	srcFile    = "project file" // a file in the factory home (roles/hivemill/..., ci/tier_rules.json) or a project's own
)

// agentCfgKeys are the reserved keys this page may change, only through its confirm page, with the effect a change has.
var agentCfgKeys = map[string]struct{ name, effect string }{
	"boss_model":     {"Boss model", "The boss's next session (a start, or a resume after a stop) uses it. A running boss keeps its model until it is stopped and started."},
	"boss_effort":    {"Boss effort", "The boss's next session uses it. A running boss keeps its effort until it is stopped and started."},
	"planner_model":  {"Planner model", "The planner's next session (a start or a revive) uses it. A running planner keeps its model until it restarts."},
	"planner_effort": {"Planner effort", "The planner's next session uses it. A running planner keeps its effort until it restarts."},
	"model":          {"Worker and judge model", "Every new task session and judge session that is not risky uses it. Running sessions keep their model."},
	"risk_model":     {"Model for risky work", "New task and judge sessions on a sensitive path, and judges of T3 tasks, use it (risk_model_tier all: T3 task sessions too). Running sessions keep their model."},
	"effort":         {"Worker and judge effort", "Every new task and judge session runs at this effort. Running sessions keep theirs."},
}

// agentEfforts are the efforts every session accepts (ModelFor, plannerModel, bossModel).
var agentEfforts = []string{"low", "medium", "high", "xhigh", "max"}

// agentCheck refuses a value the session code would refuse later: a model CheckModel refuses (every Fable model), or
// an effort the sessions do not know. SetCfg checks the models again; it does not check the efforts.
func agentCheck(k, v string) error {
	if v == "" {
		return errors.New("choose a value")
	}
	if strings.HasSuffix(k, "model") {
		return CheckModel(v)
	}
	for _, e := range agentEfforts {
		if v == e {
			return nil
		}
	}
	return fmt.Errorf("effort must be %s", strings.Join(agentEfforts, ", "))
}

// agentModels are the models the page offers: the built-in defaults and the configured values that CheckModel
// accepts. A Fable model is never offered.
func (s *obsServer) agentModels() []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range []string{"model", "risk_model", "planner_model", "boss_model"} {
		for _, m := range []string{Defaults[k], strings.TrimSpace(s.r.Store.Cfg(k))} {
			if m != "" && !seen[m] && CheckModel(m) == nil {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	sort.Strings(out)
	return out
}

// cfgSource is the badge of an hm_config key: config when a row is set, else default.
func (s *obsServer) cfgSource(key string) string {
	if sq, ok := s.r.Store.(*SQLite); ok {
		var n int
		if err := sq.db.QueryRow(`SELECT COUNT(*) FROM hm_config WHERE key=?`, key).Scan(&n); err == nil && n > 0 {
			return srcConfig
		}
	}
	return srcDefault
}

// setRow is one label-and-control row of the Agents and Review bot pages.
type setRow struct {
	Key, Name, Help string
	Value           string   // the raw value (or what was entered when the form failed)
	Shown           string   // as the read-only row shows it
	Src             string   // the policy-source badge
	Options         []string // a select's options; nil = a text input
	Edit            bool     // a control, for a signed-in owner
	Confirm         bool     // a reserved key: the change goes through the confirm page
	Link, LinkText  string   // where it is changed instead
	Cmd             string   // the `hivemill config` command, for a row that is not changed here
	Err             string
}

// agentRole is one role on /settings/agents.
type agentRole struct {
	ID, Name, Purpose string
	Session           bool       // boss and planner: one session the owner starts and stops
	On                bool       // the boss or planner is on
	Term              string     // the planner's terminal as hc lists it: live, not running, unknown
	Boss              *bossState // the boss only: the same state Home shows
	Rows              []setRow
	Edit              bool // the form has at least one control
	Conc, ConcHelp    string
	ConcSrc           string
	Prompt, PromptSrc string
	PromptHead        string // the first lines of the prompt
	PromptLines       int
	PromptShown       int // lines in PromptHead
	Template, TplSrc  string
	Allow, Deny       int
	Allowed           string // the allowed command families, in order
	ShowErr           string
}

// agentSettingsView is the model of /settings/agents.
type agentSettingsView struct {
	Roles []agentRole
	Err   string // a start that failed
}

// roleFile reads roles/hivemill/<name> of the factory home, else the copy in the binary; src says which.
func (s *obsServer) roleFile(name string) ([]byte, string) {
	p := filepath.Join(s.r.Env.Home, "roles", "hivemill", name)
	src := srcDefault
	if _, err := os.Stat(p); err == nil {
		src = srcFile
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, srcFile
	}
	b, err := readRoleFile(p)
	if err != nil {
		return nil, src
	}
	return b, src
}

// promptHead is the first n lines of a prompt, and how many lines it has.
func promptHead(b []byte, n int) (string, int) {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(b) == 0 {
		return "", 0
	}
	return strings.Join(lines[:min(n, len(lines))], "\n"), len(lines)
}

// allowSummary counts a settings template's allow and deny entries and names the allowed command families: the
// tool, or for Bash the command (with its subcommand for hivemill and gh), after any VAR=value prefix.
func allowSummary(b []byte) (allow, deny int, fams string) {
	var doc struct {
		Permissions struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return 0, 0, ""
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range doc.Permissions.Allow {
		fam := a
		if inner, ok := strings.CutPrefix(a, "Bash("); ok {
			words := strings.Fields(strings.TrimSuffix(inner, ")"))
			for len(words) > 0 && strings.Contains(words[0], "=") {
				words = words[1:]
			}
			if len(words) == 0 {
				continue
			}
			fam = strings.TrimSuffix(filepath.Base(words[0]), ":*")
			if (fam == "hivemill" || fam == "gh") && len(words) > 1 {
				fam += " " + strings.TrimSuffix(strings.TrimSuffix(words[1], ":*"), "*")
			}
		} else if i := strings.Index(a, "("); i > 0 {
			fam = a[:i]
		}
		if fam != "" && !seen[fam] {
			seen[fam] = true
			out = append(out, fam)
		}
	}
	return len(doc.Permissions.Allow), len(doc.Permissions.Deny), strings.Join(out, ", ")
}

// agentTerm is how hc lists a session's terminal.
func (s *obsServer) agentTerm(name string) string {
	if s.r.Tools.HC == nil {
		return "unknown"
	}
	list, ok := Terminals(s.r.Tools)
	if !ok {
		return "unknown"
	}
	for _, t := range list {
		if t.Name == name && t.State == "live" {
			return "live"
		}
	}
	return "not running"
}

// agentRows builds the model and effort rows of a role; entered and errs re-show a refused form.
func (s *obsServer) agentRow(key, help string, edit bool, models []string, entered, errs map[string]string) setRow {
	v := strings.TrimSpace(s.r.Store.Cfg(key))
	r := setRow{Key: key, Name: agentCfgKeys[key].name, Help: help, Value: v, Shown: or(v, "not set"), Src: s.cfgSource(key),
		Edit: edit, Confirm: true}
	if strings.HasSuffix(key, "model") {
		r.Options = models
	} else {
		r.Options = agentEfforts
	}
	if x, ok := entered[key]; ok {
		r.Value = x
	}
	r.Err = errs[key]
	return r
}

func (s *obsServer) agentSettings(signed bool, entered, errs map[string]string) *agentSettingsView {
	models := s.agentModels()
	conc := strings.TrimSpace(s.r.Store.Cfg("max_concurrent"))
	shared := func(key, name string) setRow {
		v := strings.TrimSpace(s.r.Store.Cfg(key))
		return setRow{Key: key, Name: name, Help: "The same key as the worker's: the judge runs on it too.", Shown: or(v, "not set"),
			Src: s.cfgSource(key), Link: "#f-" + key, LinkText: "Change it under Worker"}
	}
	roles := []agentRole{
		{ID: "boss", Name: "Boss", Purpose: "Your chat with the factory. You type into it; the daemon only wakes it with a note on new asks and held runs.", Session: true,
			Rows: []setRow{s.agentRow("boss_model", "", signed, models, entered, errs), s.agentRow("boss_effort", "", signed, models, entered, errs)},
			Conc: "1 session", ConcHelp: "One chat, started and stopped by you.", ConcSrc: srcDefault},
		{ID: "planner", Name: "Planner", Purpose: "Keeps each project's ready queue full and turns failures into a next step. It never writes code.", Session: true,
			Rows: []setRow{s.agentRow("planner_model", "", signed, models, entered, errs), s.agentRow("planner_effort", "", signed, models, entered, errs)},
			Conc: "1 session", ConcHelp: "The daemon keeps it alive and wakes it on events while it is on.", ConcSrc: srcDefault},
		{ID: "task", Name: "Worker", Purpose: "One session per task: writes the change, runs the gate and opens the PR.",
			Rows: []setRow{s.agentRow("model", "Tasks that touch no sensitive path, T3 included unless risk_model_tier is all.", signed, models, entered, errs),
				s.agentRow("risk_model", "A sensitive path in scope or in the diff. T3 alone picks it for the judge only (risk_model_tier judge).", signed, models, entered, errs),
				s.agentRow("effort", "", signed, models, entered, errs)},
			Conc: or(conc, "-") + " at one time", ConcHelp: "max_concurrent: working and judging sessions together, over all machines. Change it on Limits.", ConcSrc: s.cfgSource("max_concurrent")},
		{ID: "task-judge", Name: "Judge", Purpose: "Reads one PR it did not write and answers MERGE, REJECT or HOLD. It never edits.",
			Rows: []setRow{shared("model", "Judge model"), shared("risk_model", "Judge model for risky work"), shared("effort", "Judge effort")},
			Conc: or(conc, "-") + " at one time, shared with workers", ConcHelp: "max_concurrent counts judging sessions too. The judge runs on this machine, not on a session machine.", ConcSrc: s.cfgSource("max_concurrent")},
	}
	for i := range roles {
		ro := &roles[i]
		switch {
		case ro.ID == BossName:
			st := s.bossState()
			ro.On, ro.Boss = s.r.bossOn(), &st
		case ro.Session:
			ro.On = strings.TrimSpace(s.r.Store.Meta(ro.ID)) == "on"
			ro.Term = s.agentTerm(ro.ID)
		}
		for _, r := range ro.Rows {
			ro.Edit = ro.Edit || r.Edit
		}
		prompt, tpl := ro.ID+".md", ro.ID+".json.in"
		ro.Prompt, ro.Template = "roles/hivemill/"+prompt, "roles/hivemill/"+tpl
		var b []byte
		b, ro.PromptSrc = s.roleFile(prompt)
		ro.PromptHead, ro.PromptLines = promptHead(b, 12)
		ro.PromptShown = min(12, ro.PromptLines)
		b, ro.TplSrc = s.roleFile(tpl)
		ro.Allow, ro.Deny, ro.Allowed = allowSummary(b)
	}
	return &agentSettingsView{Roles: roles}
}

// setFlashCookie carries the result of a settings POST to the page it redirects to. The page composes the text from
// the kind, so the cookie cannot carry text of its own.
const setFlashCookie = "hm_settings_flash"

func setFlash(w http.ResponseWriter, req *http.Request, v string) {
	http.SetCookie(w, &http.Cookie{Name: setFlashCookie, Value: v, Path: "/settings", MaxAge: 300, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
}

// takeFlash reads and clears the flash of a settings page.
func takeFlash(w http.ResponseWriter, req *http.Request) string {
	c, err := req.Cookie(setFlashCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: setFlashCookie, Path: "/settings", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	return setFlashText(c.Value)
}

func setFlashText(v string) string {
	kind, arg, _ := strings.Cut(v, ".")
	who := map[string]string{"planner": "planner", "boss": "boss chat"}[arg]
	switch kind {
	case "saved":
		return savedLine(arg)
	case "nochange":
		return "Nothing changed: every value was already set."
	case "started":
		if who == "" {
			return ""
		}
		return "The " + who + " started. Changes made from this page are listed under Audit."
	case "stopped":
		if who == "" {
			return ""
		}
		return "The " + who + " is off. Its transcript stays, and the next start resumes it."
	}
	return ""
}

// setConfirm is the confirm step of a reserved change or a start: it restates old -> new and the effect, and carries
// the same fields to the second POST.
type setConfirm struct {
	Action, Verb, Back string
	Changes            []setChange
	What               string
	Fields             [][2]string // hidden fields
}

type setChange struct{ Key, Name, Old, New, Effect string }

// settingsPage renders a console page of this file's kind.
func (s *obsServer) settingsPage(w http.ResponseWriter, req *http.Request, cv *consoleView, title string, code int) {
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, title, cv), code)
}

// getAgents answers GET /settings/agents.
func (s *obsServer) getAgents(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	cv.Tab = "agents"
	cv.Saved = takeFlash(w, req)
	cv.Agents = s.agentSettings(cv.Signed, nil, nil)
	s.settingsPage(w, req, cv, "Settings: agents", http.StatusOK)
}

// postAgents changes model and effort keys: all or nothing, and only after the confirm page.
func (s *obsServer) postAgents(w http.ResponseWriter, req *http.Request, sess string) {
	f := req.PostForm
	var keys []string
	for k := range f {
		switch k {
		case "csrf", "role", "confirm":
			continue
		}
		if _, ok := agentCfgKeys[k]; !ok {
			http.Error(w, k+" is not changed on this page", http.StatusForbidden)
			return
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	role := f.Get("role")
	if strings.ContainsAny(role, "/?#&\"<> ") {
		role = ""
	}
	entered, errs := map[string]string{}, map[string]string{}
	var changes []setChange
	for _, k := range keys {
		v, old := strings.TrimSpace(f.Get(k)), strings.TrimSpace(s.r.Store.Cfg(k))
		if v == old {
			continue
		}
		entered[k] = v
		if err := agentCheck(k, v); err != nil {
			errs[k] = err.Error()
			continue
		}
		changes = append(changes, setChange{Key: k, Name: agentCfgKeys[k].name, Old: or(old, "not set"), New: v, Effect: agentCfgKeys[k].effect})
	}
	cv := &consoleView{Tab: "agents", Signed: true, CSRF: csrfToken(sess)}
	if len(errs) > 0 {
		cv.Agents = s.agentSettings(true, entered, errs)
		for _, ro := range cv.Agents.Roles {
			for _, r := range ro.Rows {
				if r.Err != "" {
					cv.Errs = append(cv.Errs, consoleRow{Key: r.Key, Name: r.Name, Err: r.Err})
				}
			}
		}
		s.settingsPage(w, req, cv, "Settings: agents", http.StatusUnprocessableEntity)
		return
	}
	back := "/settings/agents"
	if role != "" {
		back += "#agent-" + role
	}
	if len(changes) == 0 {
		setFlash(w, req, "nochange")
		settingsRedirect(w, req, back)
		return
	}
	if f.Get("confirm") != "yes" {
		c := &setConfirm{Action: "/settings/agents", Verb: "Change " + strconv.Itoa(len(changes)) + " agent setting", Back: back, Changes: changes,
			Fields: [][2]string{{"role", role}}}
		if len(changes) > 1 {
			c.Verb += "s"
		}
		for _, ch := range changes {
			c.Fields = append(c.Fields, [2]string{ch.Key, ch.New})
		}
		cv.Confirm = c
		s.settingsPage(w, req, cv, "Confirm", http.StatusOK)
		return
	}
	saved := 0
	for _, ch := range changes {
		if err := s.r.Store.SetCfg(ch.Key, ch.New); err != nil {
			cv.Agents = s.agentSettings(true, entered, map[string]string{ch.Key: err.Error()})
			cv.Errs = []consoleRow{{Key: ch.Key, Name: ch.Name, Err: err.Error()}}
			if saved > 0 {
				cv.Saved = savedLine(strconv.Itoa(saved))
			}
			s.settingsPage(w, req, cv, "Settings: agents", http.StatusUnprocessableEntity)
			return
		}
		s.consoleAudit(req, ch.Key, ch.Old, ch.New)
		saved++
	}
	setFlash(w, req, "saved."+strconv.Itoa(saved))
	settingsRedirect(w, req, back)
}

// postAgentSession starts or stops the boss or the planner through the CLI's own functions. A start needs the
// confirm page; a stop does not (it is undone by a start, and the transcript stays).
func (s *obsServer) postAgentSession(w http.ResponseWriter, req *http.Request, sess string) {
	f := req.PostForm
	who, op := f.Get("who"), f.Get("op")
	if (who != PlannerName && who != BossName) || (op != "start" && op != "stop") {
		http.Error(w, "who is planner or boss, op is start or stop", http.StatusBadRequest)
		return
	}
	old := or(strings.TrimSpace(s.r.Store.Meta(who)), "off")
	if who == BossName && s.r.bossOn() {
		old = "on" // the boss is on when unset
	}
	back := "/settings/agents#agent-" + who
	if op == "stop" {
		var err error
		if who == PlannerName {
			err = s.r.PlannerStop()
		} else {
			err = s.r.BossStop()
		}
		if err != nil {
			s.agentStartFailed(w, req, sess, who, op, err)
			return
		}
		s.consoleAudit(req, who+" session", old, "off")
		setFlash(w, req, "stopped."+who)
		settingsRedirect(w, req, back)
		return
	}
	if f.Get("confirm") != "yes" {
		var model, effort, what string
		if who == PlannerName {
			model, effort = s.r.Store.Cfg("planner_model"), s.r.Store.Cfg("planner_effort")
			what = fmt.Sprintf("The planner starts with %s at %s effort. From then on the daemon keeps it alive and wakes it on events "+
				"until you stop it. It files and orders tasks and answers questions it may answer; it never writes code.", model, effort)
		} else {
			model, effort = s.r.Store.Cfg("boss_model"), s.r.Store.Cfg("boss_effort")
			what = fmt.Sprintf("The boss chat starts with %s at %s effort, resuming its last session when there is one. "+
				"It waits for you to type in its Herdr tab; the daemon only types a short note there on new asks and held runs (boss_wake).", model, effort)
		}
		name := map[string]string{PlannerName: "planner", BossName: "boss chat"}[who]
		cv := &consoleView{Tab: "agents", Signed: true, CSRF: csrfToken(sess), Confirm: &setConfirm{Action: "/settings/agents/session",
			Verb: "Start the " + name, Back: back, What: what, Changes: []setChange{{Key: who, Name: "The " + name, Old: old, New: "on"}},
			Fields: [][2]string{{"who", who}, {"op", "start"}}}}
		s.settingsPage(w, req, cv, "Confirm", http.StatusOK)
		return
	}
	var err error
	if who == PlannerName {
		err = s.r.PlannerStart(s.now())
	} else {
		err = s.r.BossStart()
	}
	if err != nil {
		s.agentStartFailed(w, req, sess, who, op, err)
		return
	}
	s.consoleAudit(req, who+" session", old, "on")
	setFlash(w, req, "started."+who)
	settingsRedirect(w, req, back)
}

func (s *obsServer) agentStartFailed(w http.ResponseWriter, req *http.Request, sess, who, op string, err error) {
	cv := &consoleView{Tab: "agents", Signed: true, CSRF: csrfToken(sess), Agents: s.agentSettings(true, nil, nil)}
	cv.Agents.Err = fmt.Sprintf("Could not %s the %s: %s", op, who, firstLine(err.Error()))
	s.settingsPage(w, req, cv, "Settings: agents", http.StatusUnprocessableEntity)
}
