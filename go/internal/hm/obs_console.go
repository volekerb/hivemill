package hm

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The obs console: the only routes of `hivemill obs` that write (docs/adr/0010-obs-console-writes.md). Every POST is
// on /settings/* or /act/*, comes from a page of this server (Origin), carries an open session and its form token,
// changes config through Store.SetCfg (the path `hivemill config KEY VALUE` takes, with its checks) and is written to
// the event log as console.change. Owner-reserved keys stay read-only here, and a guardrail may only tighten.

// consoleBy names the writer in a console.change event.
const consoleBy = "owner-ui"

// consoleReservedGroups are the limit groups shown read-only: money caps, the usage halt and the models (every model
// and effort key) are the owner's, set in the boss chat.
var consoleReservedGroups = map[string]bool{"money": true, "usage": true, "models": true, "workflow": true}

// consoleOwnerKeys are the owner-reserved keys outside the Limits groups, shown read-only in "Owner only". A secret-like
// one shows only whether it is set.
var consoleOwnerKeys = []string{"max_day_pct", "day_start_hour", "usage_require_5h", "t3_auto_merge", "auto_revert",
	"alert_cmd", "backup_target", "backup_dir", "standby_from", "obs_listen", "session_machines", "upstream",
	"noreply_email", "scrub_terms_file", "public_text_repos", "frozen_repos", "required_checks",
	"judge_ci_gate", "red_main_freeze", "stale_policy", "upstream_goal", "machine_name", "boss_quote_ttl_s",
	"obs_port", "obs_hub_url", "obs_peers", "otel_endpoint"}

// consoleFactoryFlags are merge-gate flags of the factory's config table that the runner reads (FactoryCfg) but neither
// `hivemill config` nor the console sets, with the value an unset key means. They are listed in Owner only so they are
// not invisible; there is no CLI write path the console could reuse (ADR 0010).
var consoleFactoryFlags = map[string]string{"judge_ci_gate": "pr", "red_main_freeze": "0", "stale_policy": "behind_ok"}

// consoleOwnerWhy says, for each Owner only row, what the key does and why the page does not change it.
var consoleOwnerWhy = map[string]string{
	"max_day_pct":       "Daily usage cap. Set or lower it on Guardrails; raising or clearing it stays in the boss chat.",
	"day_start_hour":    "The hour the usage day starts. It moves the daily cap's window, so it stays in the boss chat.",
	"usage_require_5h":  "Hold new runs without a 5-hour reading. Turn it on on Guardrails; turning it off stays in the boss chat.",
	"t3_auto_merge":     "Merge T3 tasks on a judge MERGE. Turn it off on Review bot; turning it on stays in the boss chat.",
	"auto_revert":       "Revert a merge that turns main red. A merge rule, so it stays in the boss chat.",
	"alert_cmd":         "The command owner alerts run. A command, so the value is never shown here.",
	"backup_target":     "Where backups are copied. An address, so the value is never shown here.",
	"backup_dir":        "Where backups are written. A path, so the value is never shown here.",
	"standby_from":      "The warm standby's source. An address, so the value is never shown here.",
	"obs_listen":        "The address this page listens on. Changing it from the page could lock you out or open it wider.",
	"session_machines":  "Which machines take task sessions. Change the placement on Machines, through a confirm step.",
	"upstream":          "The factory that upstream tasks are filed to. An address, so the value is never shown here.",
	"noreply_email":     "The commit identity of every session, checked by the gate and the merge.",
	"scrub_terms_file":  "The owner terms file the public-text checks read. A path, so the value is never shown here.",
	"public_text_repos": "Repos whose pushes and PR text are checked for owner terms. Opening it as add-only needs the owner's decision.",
	"frozen_repos":      "Repos the runner never merges into. A merge guard: opening it as add-only needs the owner's decision.",
	"required_checks":   "CI checks every PR needs before a merge. A merge guard: opening it as add-only needs the owner's decision.",
	"judge_ci_gate":     "pr reads the PR's checks before a merge; none merges without them (a project's ci_gate wins). A merge gate with no hivemill config setter, so it stays the owner's.",
	"red_main_freeze":   "1 holds merges into a repo while its main is red. A merge gate with no hivemill config setter, so it stays the owner's.",
	"stale_policy":      "behind_ok may merge a clean PR behind main without a refresh; strict always refreshes, which restarts CI and adds cost. A merge rule with no hivemill config setter, so it stays the owner's.",
	"upstream_goal":     "The goal `upstream add` files tasks under on the upstream factory. It routes work into another factory, so it stays the owner's.",
	"machine_name":      "This machine's name in every event line and in machine matching; empty uses the host name. Renaming it re-keys the runner and its machine matching, so it stays the owner's.",
	"boss_quote_ttl_s":  "How long an owner quote stays valid for an owner-only approval. It decides how long approvals last, so it stays the owner's.",
	"obs_port":          "The port of this page. Changing it from the page could lock you out; set it on the machine.",
	"obs_hub_url":       "The All factories hub's address. An address, so the value is never shown here.",
	"obs_peers":         "Other factories' page addresses for the All factories page. Addresses, so the value is never shown here.",
	"otel_endpoint":     "Where finished tasks are sent as traces. An address, so the value is never shown here.",
}

// consoleReservedWords mark a key as owner-reserved by its name: guard and deny rules, budgets, the usage halt and its
// override, and keys that hold a command, an address or a credential.
var consoleReservedWords = []string{"model", "effort", "guard", "deny", "budget", "usd", "halt", "override", "usage", "_cmd", "secret",
	"token", "password", "email", "url", "endpoint", "target", "upstream", "listen", "machines", "file", "repos", "checks"}

// consoleSecretWords mark a key whose value is never shown: commands, hosts, paths and credentials.
var consoleSecretWords = []string{"_cmd", "secret", "token", "password", "key", "url", "endpoint", "target", "from",
	"file", "dir", "email", "listen", "machines", "upstream"}

// consoleSecretKeys are keys whose value is never shown although no word above matches: a list of addresses.
var consoleSecretKeys = map[string]bool{"obs_peers": true, "build_slot_wrapper": true}

// consoleSecret reports whether a key's value must never be rendered or logged.
func consoleSecret(k string) bool {
	if k == "goal_token_tally_s" {
		return false
	} // numeric timer; never a token value
	if plannerConfigSecret[k] || consoleSecretKeys[k] {
		return true
	}
	for _, w := range consoleSecretWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// consoleReserved reports whether a key is the owner's: never changed from the page.
func consoleReserved(k string) bool {
	if k == "goal_token_tally_s" || k == "waste_alert_usd" {
		return false
	} // exact numeric-only allowlist exceptions: a timer, and an alert threshold that only lowers (routineRules)
	if consoleSecret(k) {
		return true
	}
	if _, f := FactoryKeys[k]; f {
		return true
	}
	for _, x := range consoleOwnerKeys {
		if x == k {
			return true
		}
	}
	for _, g := range limitDefs {
		if consoleReservedGroups[g.id] {
			for _, d := range g.defs {
				if d.key == k {
					return true
				}
			}
		}
	}
	for _, w := range consoleReservedWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// consoleEditable is the allowlist: a key of a Limits group that is not reserved.
func consoleEditable(k string) (limitDef, bool) {
	for _, g := range limitDefs {
		for _, d := range g.defs {
			if d.key == k {
				return d, !consoleReserved(k)
			}
		}
	}
	return limitDef{}, false
}

// consoleTighten are the guardrails among the editable keys and the way they tighten: "down" may only fall (and
// never to off), "up" may only rise.
var consoleTighten = map[string]string{
	"retry_max": "down", "resume_max": "down", "judge_rounds_max": "down", "ci_rounds_max": "down",
	"gate_max_blocks": "down", "run_max_working_min": "down", "mem_floor_mb": "up",
	// more sessions or more waiting runs add cost: raising them is the owner's (ADR 0010)
	"max_concurrent": "down", "max_waiting": "down",
}

// consoleOffOK are the editable keys where off (or 0) is a valid setting.
var consoleOffOK = map[string]bool{"run_max_working_min": true, "clean_every_min": true, "go_cache_max_gb": true, "backup_interval": true}

// consoleZeroOK are the editable keys where 0 is a valid setting: no retries or resumes (tighter), no cleanup timer.
var consoleZeroOK = map[string]bool{"retry_max": true, "resume_max": true, "clean_every_min": true, "go_cache_max_gb": true}

// consoleCheck refuses a value the page does not accept for an editable key; Store.SetCfg checks again (models, ...).
func consoleCheck(k, old, v string) error {
	if rule, ok := routineRules[k]; ok {
		return rule.check(old, v)
	}
	switch k {
	case "obs_label": // display text; empty shows no name
		return checkMachineLabel(v)
	case "obs_machine_labels": // display names only; keys and links keep the machine names
		return checkObsMachineLabels(v)
	case "herdr_spaces":
		if v != "on" && v != "off" {
			return fmt.Errorf("enter on or off")
		}
		return nil
	}
	if v == "" {
		return fmt.Errorf("enter a value")
	}
	switch k {
	case "backup_interval":
		if v == "off" {
			return nil
		}
		if d, err := time.ParseDuration(v); err != nil || d <= 0 {
			return fmt.Errorf("use a duration such as 6h or 30m, or off")
		}
		return nil
	case "local_ci_jobs":
		if v == "auto" {
			return nil
		}
	}
	if v == "off" && consoleOffOK[k] && consoleTighten[k] == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		if consoleOffOK[k] && consoleTighten[k] == "" {
			return fmt.Errorf("enter a whole number, or off")
		}
		return fmt.Errorf("enter a whole number")
	}
	if n == 0 && !consoleZeroOK[k] {
		if k == "run_max_working_min" {
			return fmt.Errorf("a guardrail only tightens here: no limit is set in the boss chat")
		}
		return fmt.Errorf("enter a number above 0")
	}
	if k == "disk_trim_pct" && n > 100 {
		return fmt.Errorf("enter a percentage up to 100")
	}
	return consoleDirection(k, old, n)
}

// consoleOffIsLoosest are the decrease-only keys where 0 or off means no limit at all, so setting any number from
// there tightens. For every other decrease-only key 0 is the tightest value (a hold, no retries, no rounds), so a
// raise from 0 loosens like any other raise.
var consoleOffIsLoosest = map[string]bool{"run_max_working_min": true}

// consoleDirection refuses a value that moves a consoleTighten key to the unsafe side of its current value. A
// current value that does not parse (or is negative) cannot be compared and refuses every change.
func consoleDirection(k, old string, n int) error {
	dir := consoleTighten[k]
	if dir == "" {
		return nil
	}
	old = strings.TrimSpace(old)
	if dir == "down" && consoleOffIsLoosest[k] && (old == "off" || old == "0") {
		return nil // no limit now: any limit tightens
	}
	o, err := strconv.Atoi(old)
	if err != nil || o < 0 {
		return fmt.Errorf("the current limit could not be verified; correct it in the boss chat")
	}
	if dir == "down" && n > o {
		return fmt.Errorf("a guardrail only tightens here: at most %d; raise it in the boss chat", o)
	}
	if dir == "up" && n < o {
		return fmt.Errorf("a guardrail only tightens here: at least %d; lower it in the boss chat", o)
	}
	return nil
}

// consoleRow is one setting on /settings/limits.
type consoleRow struct {
	EditorLink, EditorLabel string
	Key, Name, Help, Unit   string
	Value                   string // the raw value, or what was entered when it failed; "" for a secret
	Shown                   string // the value as the read-only table shows it
	Default                 string
	Reserved, Secret        bool
	Changed                 bool   // differs from the default: the "set" badge
	Why                     string // an Owner only row: what the key does and why the page does not change it
	Err                     string
}

type consoleGroup struct {
	ID, Name string
	Reserved bool
	Rows     []consoleRow
}

type consoleProject struct {
	ID         string
	Registered bool
	On         bool
}

type consoleChange struct {
	When, What, Old, New, IP string
	Secret                   bool
}

// consoleView is the model of a /settings page.
type consoleView struct {
	Navigation settingsNavigation // navigation-only context for forms and confirmations
	Tab        string             // limits | projects | audit | login
	Signed     bool
	CSRF       string
	Saved      string // the line after a successful save
	Errs       []consoleRow
	LoginErr   string
	Groups     []consoleGroup
	Projects   []consoleProject
	Changes    []consoleChange
	Agents     *agentSettingsView // /settings/agents (obs_settings_agents.go)
	Models     *modelsView        // /settings/models (obs_models.go), read-only
	Review     *reviewView        // /settings/review (obs_settings_review.go)
	Confirm    *setConfirm        // the confirm step of a reserved change on those pages
	Machines   *setMachines       // /settings/machines (obs_settings_machines.go)
	Skills     *setSkills         // /settings/skills (obs_settings_skills.go)
	MCP        *setMCP            // /settings/mcp (obs_settings_mcp.go)
	SysConfirm *sysConfirm        // the confirm step of a placement change on /settings/machines
	Ext        *settingsExt       // guardrails, keys, notifications (obs_settings_more.go)
	Search     *setSearch         // /settings/search (obs_settings_search.go)
}

// Tabs are the console's own screens.
func (c *consoleView) Tabs() [][2]string {
	return [][2]string{{"limits", "Limits"}, {"projects", "Projects"}, {"agents", "Agents"}, {"models", "Models"}, {"review", "Review bot"},
		{"machines", "Machines"}, {"skills", "Skills & plugins"}, {"mcp", "Connectors / MCP"}, {"guardrails", "Guardrails"},
		{"keys", "API keys & secrets"}, {"notifications", "Notifications"}, {"audit", "Audit"}}
}

func (s *obsServer) consoleDir() string { return ConsoleDir(s.r.Env) }

func isConsolePath(p string) bool {
	return strings.HasPrefix(p, "/settings/") || p == "/settings" || strings.HasPrefix(p, "/act/")
}

// clientIP is the request's peer address without the port.
func clientIP(req *http.Request) string {
	if h, _, err := net.SplitHostPort(req.RemoteAddr); err == nil {
		return h
	}
	return req.RemoteAddr
}

// consoleAudit writes one console.change event. A secret key logs its name only.
func (s *obsServer) consoleAudit(req *http.Request, what, old, val string) {
	d := map[string]any{"by": consoleBy, "what": what, "ip": clientIP(req)}
	if !consoleSecret(what) {
		d["old"], d["new"] = old, val
	}
	_ = s.r.Log.Emit("console.change", nil, Event{Data: d})
}

// consoleShell is the shell around a /settings page.
func (s *obsServer) consoleShell(w http.ResponseWriter, req *http.Request, title string, cv *consoleView, snapshot ...*Summary) *obsPage {
	p := &obsPage{Days: 30, Now: s.now().Format("2006-01-02 15:04 MST"), AsOf: s.now(), Me: s.r.Machine(), path: req.URL.Path,
		Section: "settings", Kind: "settings", Title: title, Sel: obsReadingQuery(req), reload: obsReloadRequested(req), HasHub: s.hub != nil, Console: cv,
		Label: strings.TrimSpace(s.r.Store.Cfg("obs_label"))}
	if len(snapshot) > 0 {
		p.snapshot, p.snapshotRead = snapshot[0], true
	}
	if hu := strings.TrimSpace(s.r.Store.Cfg("obs_hub_url")); !p.HasHub && (strings.HasPrefix(hu, "http://") || strings.HasPrefix(hu, "https://")) {
		p.HubURL = strings.TrimRight(hu, "/") + "/all"
	}
	p.Theme = pageTheme(w, req)
	// Reading context only: settings editors remain factory-wide.
	p.setNavigationContext(req.URL.Query())
	if cv != nil {
		cv.Navigation = settingsNavigationFrom(req.URL.Query())
		if cv.Navigation.values.Get("theme") == "" && p.Theme != "" {
			cv.Navigation.values.Set("theme", p.Theme)
		}
		if cv.Ext != nil {
			cv.Ext.Navigation = cv.Navigation
		}
	}
	if ids, err := s.r.Store.ProjectIDs(); err == nil {
		p.Projects = ids
	}
	p.Crumbs = []crumb{{"now", p.Q("/")}}
	p.Rail = s.rail(p)
	return p
}

// console answers /settings/* and /act/*.
func (s *obsServer) console(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	if req.Method == http.MethodPost {
		req.Body = http.MaxBytesReader(w, req.Body, 64<<10)
		if !sameOrigin(req) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		if err := req.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if path == "/settings/theme" { // a view preference: no session needed
			s.setTheme(w, req)
			return
		}
		sess := sessionOf(req)
		if !validSession(s.consoleDir(), sess, s.now()) {
			http.Error(w, "sign in first: run `hivemill console login` on the factory's machine", http.StatusUnauthorized)
			return
		}
		if !csrfOK(sess, req.PostForm.Get("csrf")) {
			http.Error(w, "form token refused: reload the page and try again", http.StatusForbidden)
			return
		}
		if s.settingsMorePost(w, req, sess) {
			return
		}
		switch path {
		case "/settings/limits":
			s.postLimits(w, req, sess)
		case "/settings/projects":
			s.postProjects(w, req, sess)
		case "/settings/agents":
			s.postAgents(w, req, sess)
		case "/settings/agents/session":
			s.postAgentSession(w, req, sess)
		case "/settings/review":
			s.postReview(w, req, sess)
		case "/settings/machines":
			s.postMachines(w, req, sess)
		case "/act/answer", "/act/approve", "/act/hold":
			s.act(w, req)
		case "/settings/logout":
			endSession(s.consoleDir(), sess)
			setSessionCookies(w, req, "", -1)
			settingsRedirect(w, req, "/settings/limits")
		default:
			if strings.HasPrefix(path, "/act/") {
				http.Error(w, "no such action", http.StatusNotFound)
				return
			}
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
		}
		return
	}
	switch path {
	case "/settings", "/settings/":
		settingsRedirect(w, req, "/settings/limits")
		return
	case "/settings/login":
		if req.Method != http.MethodGet { // a HEAD (a link preview) must not use up the one-time link
			w.Header().Set("Allow", "GET")
			http.Error(w, "open the link in a browser", http.StatusMethodNotAllowed)
			return
		}
		s.login(w, req)
		return
	}
	sess := sessionOf(req)
	cv := &consoleView{Signed: validSession(s.consoleDir(), sess, s.now())}
	if cv.Signed {
		cv.CSRF = csrfToken(sess)
	}
	if s.settingsMoreGet(w, req, cv) {
		return
	}
	switch path {
	case "/settings/limits":
		cv.Tab = "limits"
		cv.Groups = s.consoleGroups(nil, nil)
		cv.Saved = savedLine(req.URL.Query().Get("saved"))
		renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: limits", cv), http.StatusOK)
	case "/settings/projects":
		cv.Tab = "projects"
		cv.Projects = s.consoleProjects()
		cv.Saved = savedLine(req.URL.Query().Get("saved"))
		renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: projects", cv), http.StatusOK)
	case "/settings/agents":
		s.getAgents(w, req, cv)
	case "/settings/models":
		s.getModels(w, req, cv)
	case "/settings/review":
		s.getReview(w, req, cv)
	case "/settings/machines":
		s.machinesConsole(w, req, cv)
	case "/settings/skills":
		s.skillsConsole(w, req, cv)
	case "/settings/mcp":
		s.mcpConsole(w, req, cv)
	case "/settings/search":
		s.searchConsole(w, req, cv)
	case "/settings/audit":
		cv.Tab = "audit"
		if cv.Signed {
			cv.Changes = s.consoleChanges(200)
		}
		renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: audit", cv), http.StatusOK)
	default:
		p := s.consoleShell(w, req, "Not found", nil)
		p.Kind, p.NotFound = "missing", "no page "+path
		renderObs(w, req, s.tmpl, p, http.StatusNotFound)
	}
}

func savedLine(n string) string {
	switch n {
	case "", "0":
		return ""
	case "1":
		return "Saved 1 change."
	}
	if _, err := strconv.Atoi(n); err != nil {
		return ""
	}
	return "Saved " + n + " changes."
}

// login trades the one-time link for a session cookie, then opens the settings.
func (s *obsServer) login(w http.ResponseWriter, req *http.Request) {
	sess, err := consumeLogin(s.consoleDir(), req.URL.Query().Get("t"), s.now())
	if err != nil {
		cv := &consoleView{Tab: "login", LoginErr: err.Error()}
		renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Sign in", cv), http.StatusForbidden)
		return
	}
	setSessionCookies(w, req, sess, int(consoleSessionTTL/time.Second))
	_ = s.r.Log.Emit("console.login", nil, Event{Data: map[string]any{"by": consoleBy, "ip": clientIP(req)}})
	http.Redirect(w, req, "/settings/limits", http.StatusSeeOther)
}

// setTheme is the POST form of ?theme= (pageTheme): the same obs_theme cookie, light or dark for a year, auto clears
// it. It returns to the page it was made on, without its ?theme=.
func (s *obsServer) setTheme(w http.ResponseWriter, req *http.Request) {
	th := req.PostForm.Get("theme")
	if th != "auto" && th != "light" && th != "dark" {
		http.Error(w, "theme is auto, light or dark", http.StatusBadRequest)
		return
	}
	c := &http.Cookie{Name: obsThemeCookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: req.TLS != nil}
	if th == "auto" {
		c.MaxAge = -1
	} else {
		c.Value, c.MaxAge = th, 365*24*3600
	}
	http.SetCookie(w, c)
	http.Redirect(w, req, safeBack(req.PostForm.Get("back")), http.StatusSeeOther)
}

// safeBack is a local path to return to ("/" for anything else), with its theme parameter dropped.
func safeBack(b string) string {
	u, err := url.Parse(b)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") ||
		strings.ContainsAny(b, "\\\r\n") {
		return "/"
	}
	q := u.Query()
	q.Del("theme")
	u.RawQuery = q.Encode()
	u.Fragment = ""
	return u.String()
}

// consoleGroups are the Limits groups as rows, plus Owner only. entered and errs re-show a failed form.
func (s *obsServer) consoleGroups(entered map[string]string, errs map[string]string) []consoleGroup {
	var out []consoleGroup
	for _, g := range limitDefs {
		grp := consoleGroup{ID: g.id, Name: g.name, Reserved: consoleReservedGroups[g.id]}
		for _, d := range g.defs {
			def, known := Defaults[d.key]
			raw := s.limitValue(d.key)
			if raw == "" {
				raw = def
			}
			if !known && raw == "" {
				continue
			}
			row := consoleRow{Key: d.key, Name: d.name, Help: d.help, Unit: d.unit, Value: raw,
				Shown: limitShowKey(d.key, raw, d.unit), Default: limitShowKey(d.key, def, d.unit), Reserved: consoleReserved(d.key)}
			row.EditorLink, row.EditorLabel = consoleEditor(d.key)
			if rule, ok := routineRules[d.key]; ok {
				row.Help += fmt.Sprintf(" Whole numbers from %d to %d%s.", rule.Min, rule.Max, rule.disabledHelp())
			}
			row.Changed = row.Shown != row.Default
			if v, ok := entered[d.key]; ok {
				row.Value = v
			}
			row.Err = errs[d.key]
			grp.Rows = append(grp.Rows, row)
		}
		out = append(out, grp)
	}
	own := consoleGroup{ID: "owner", Name: "Owner only", Reserved: true}
	for _, k := range consoleOwnerKeys {
		_, factory := FactoryKeys[k]
		_, known := Defaults[k]
		flagDef, flag := consoleFactoryFlags[k]
		if !factory && !known && !flag {
			continue
		}
		raw := ""
		if factory || flag {
			raw = strings.TrimSpace(s.r.Store.FactoryCfg(k))
		} else {
			raw = strings.TrimSpace(s.r.Store.Cfg(k))
		}
		row := consoleRow{Key: k, Name: k, Why: consoleOwnerWhy[k], Reserved: true, Secret: consoleSecret(k)}
		row.EditorLink, row.EditorLabel = consoleEditor(k)
		switch {
		case row.Secret && raw == "":
			row.Shown = "not set"
		case row.Secret:
			row.Shown = "set"
		case flag:
			row.Shown = or(raw, flagDef)
		case k == "machine_name":
			row.Shown = or(raw, "not set")
		default:
			row.Shown = or(raw, "off")
		}
		own.Rows = append(own.Rows, row)
	}
	// Lead with the groups this editor can change. Keep the reference groups and
	// their anchors available without making them the first editing experience.
	sort.SliceStable(out, func(i, j int) bool { return !out[i].Reserved && out[j].Reserved })
	return append(out, own)
}

// postLimits applies the changed values of one group's form. A reserved or unknown key refuses the whole form.
func (s *obsServer) postLimits(w http.ResponseWriter, req *http.Request, sess string) {
	type change struct{ key, old, val string }
	var changes []change
	entered, errs := map[string]string{}, map[string]string{}
	keys := make([]string, 0, len(req.PostForm))
	for k := range req.PostForm {
		if k != "csrf" && k != "group" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := consoleEditable(k); !ok {
			msg := fmt.Sprintf("%s is not editable here", k)
			if consoleReserved(k) {
				msg = fmt.Sprintf("%s is owner-reserved: change it in the boss chat", k)
			}
			http.Error(w, msg, http.StatusForbidden)
			return
		}
	}
	for _, k := range keys {
		v := strings.TrimSpace(req.PostForm.Get(k))
		old := s.limitValue(k)
		if old == "" {
			old = Defaults[k]
		}
		if v == old {
			continue
		}
		entered[k] = v
		if err := consoleCheck(k, old, v); err != nil {
			errs[k] = err.Error()
			continue
		}
		changes = append(changes, change{k, old, v})
	}
	saved := 0
	if len(errs) == 0 { // all or nothing: a form with one bad value changes nothing
		for _, c := range changes {
			if err := s.r.Store.SetCfg(c.key, c.val); err != nil {
				errs[c.key] = err.Error()
				continue
			}
			s.consoleAudit(req, c.key, c.old, c.val)
			saved++
		}
	}
	if len(errs) > 0 {
		cv := &consoleView{Tab: "limits", Signed: true, CSRF: csrfToken(sess), Groups: s.consoleGroups(entered, errs)}
		if saved > 0 {
			cv.Saved = savedLine(strconv.Itoa(saved))
		}
		for _, g := range cv.Groups {
			for _, r := range g.Rows {
				if r.Err != "" {
					cv.Errs = append(cv.Errs, r)
				}
			}
		}
		renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: limits", cv), http.StatusUnprocessableEntity)
		return
	}
	target := "/settings/limits?saved=" + strconv.Itoa(saved)
	if g := req.PostForm.Get("group"); g != "" && !strings.ContainsAny(g, "/?#&") {
		target += "#lim-" + url.PathEscape(g)
	}
	settingsRedirect(w, req, target)
}

// consoleProjects are the registered projects, each with whether `hivemill run` picks from it (config projects),
// then ids in that list with no project row.
func (s *obsServer) consoleProjects() []consoleProject {
	on := map[string]bool{}
	list := csv(s.r.Store.Cfg("projects"))
	for _, id := range list {
		on[id] = true
	}
	var out []consoleProject
	seen := map[string]bool{}
	if ids, err := s.r.Store.ProjectIDs(); err == nil {
		for _, id := range ids {
			out = append(out, consoleProject{ID: id, Registered: true, On: on[id]})
			seen[id] = true
		}
	}
	for _, id := range list {
		if !seen[id] {
			out = append(out, consoleProject{ID: id, On: true})
		}
	}
	return out
}

// postProjects adds a registered project to config projects, or removes one, through Store.SetCfg.
func (s *obsServer) postProjects(w http.ResponseWriter, req *http.Request, sess string) {
	id, op := strings.TrimSpace(req.PostForm.Get("id")), req.PostForm.Get("op")
	old := strings.TrimSpace(s.r.Store.Cfg("projects"))
	list := csv(old)
	has := false
	for _, x := range list {
		has = has || x == id
	}
	switch op {
	case "enable":
		ids, err := s.r.Store.ProjectIDs()
		known := false
		for _, x := range ids {
			known = known || x == id
		}
		if err != nil || !known {
			http.Error(w, fmt.Sprintf("no project %q: register it with `hivemill project add`", id), http.StatusUnprocessableEntity)
			return
		}
		if !has {
			list = append(list, id)
		}
	case "disable":
		out := list[:0]
		for _, x := range list {
			if x != id {
				out = append(out, x)
			}
		}
		list = out
	default:
		http.Error(w, "op is enable or disable", http.StatusBadRequest)
		return
	}
	val := strings.Join(list, ",")
	saved := 0
	if val != old {
		if err := s.r.Store.SetCfg("projects", val); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		s.consoleAudit(req, "projects", old, val)
		saved = 1
	}
	settingsRedirect(w, req, "/settings/projects?saved="+strconv.Itoa(saved))
}

// consoleChanges are the newest console.change events, newest first. A secret key never shows a value, even if an
// older line carried one.
func (s *obsServer) consoleChanges(n int) []consoleChange {
	evs, err := s.r.Log.Read()
	if err != nil {
		return nil
	}
	var out []consoleChange
	for i := len(evs) - 1; i >= 0 && len(out) < n; i-- {
		e := evs[i]
		if e.Event != "console.change" {
			continue
		}
		str := func(k string) string {
			if v, ok := e.Data[k].(string); ok {
				return v
			}
			return ""
		}
		c := consoleChange{When: e.TS, What: str("what"), IP: str("ip")}
		if c.Secret = consoleSecret(c.What); !c.Secret {
			c.Old, c.New = str("old"), str("new")
		}
		out = append(out, c)
	}
	return out
}
