package hm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/guard"
)

// /settings/guardrails: the effective guard, read from what the factory runs (the role templates, the guard export,
// the guard package and config), and the only two edits the page offers, both tightening: add a deny rule (the guard
// overlay, guard_overlay.go) and lower a usage stop. Anything else, a removal, an allow, a raise, is refused with
// guardLoosenMsg. The 95% halt is a constant and stays read-only.

const guardLoosenMsg = "loosening guardrails is the owner's decision through a PR"

// guardRoles are the role templates of roles/hivemill, with the name the page shows.
var guardRoles = [][2]string{{"task", "Coder (task)"}, {"task-judge", "Judge"}, {"planner", "Planner"}, {"boss", "Boss"}}

// guardStopKeys are the usage stops the page may lower (owner-reserved: each change goes through the confirm step).
var guardStopKeys = []string{"max_five_hour_pct", "max_seven_day_pct"}

// guardUsageKeys are the other usage-hold keys the page may only tighten, each through the confirm step: the daily
// cap may be set or lowered (never cleared), the reading age only lowered, and the 5-hour check only turned on.
var guardUsageKeys = []string{"max_day_pct", "usage_max_age_s", "usage_require_5h"}

// guardAgeMin and guardAgeMax bound usage_max_age_s here. The reading is refreshed only while an interactive Claude
// session renders its status line, so a low value holds dispatch more often.
const guardAgeMin, guardAgeMax = 300, 3600

// guardUsageCheck refuses a value of a guardUsageKeys key that is malformed (err) or loosens (loosen) the hold.
func guardUsageCheck(k, old, v string) (msg string, loosen bool) {
	switch k {
	case "max_day_pct":
		n, err := strconv.Atoi(v)
		if v == "" || v == "off" {
			return "clearing the daily cap loosens it: do it in the boss chat", true
		}
		if err != nil || n < 1 || n > 100 {
			return "enter a whole number of percentage points from 1 to 100", false
		}
		if old == "" {
			return "", false // setting a cap where there was none tightens
		}
		o, err := strconv.ParseFloat(old, 64)
		if err != nil {
			return "the current cap could not be verified; change it in the boss chat", false
		}
		if float64(n) > o {
			return "", true
		}
	case "usage_max_age_s":
		n, err := strconv.Atoi(v)
		if err != nil || n < guardAgeMin || n > guardAgeMax {
			return fmt.Sprintf("enter a whole number of seconds from %d to %d", guardAgeMin, guardAgeMax), false
		}
		o, err := strconv.Atoi(old)
		if err != nil || o <= 0 {
			return "the current value could not be verified; change it in the boss chat", false
		}
		if n > o {
			return "", true
		}
	case "usage_require_5h":
		if v != "on" {
			return "", true
		}
	default:
		return "", true
	}
	return "", false
}

type guardRole struct{ Role, Name, Mode, DefaultMode string }

type guardRule struct {
	Rule  string // the template's text, tokens shown as <live home>, ~ and ~/.config
	Roles string // "all roles" or the names
	Added bool   // from the console's overlay
}

type guardGroup struct {
	ID, Name, Why string
	Rules         []guardRule
}

type guardStopRow struct {
	Key, Name, Help, Value, Source, Entered, Err string
	Lower                                        bool   // the page may change it, only to the safe side
	Unit                                         string // "%", "s" or "" (an on/off switch)
	Input                                        string // the input's value: "" when the cap is off
	Btn                                          string // the button: Lower, Set, Turn on
}

type guardKV struct{ K, V, Note string }

type guardPage struct {
	Roles       []guardRole
	Deny, Allow []guardGroup
	DenyN       int
	AllowN      int
	Overlay     []string
	OverlayErr  string
	OverlayPath string
	Entered     string // the rule a failed form entered
	RuleErr     string
	Export      []guardKV
	ExportState string // ok | warn | bad
	ExportLine  string
	Checks      []guardKV
	Protected   []string
	Network     string
	Stops       []guardStopRow
	HaltPct     int
	TemplateErr string
}

// guardDisplay shows a template rule without the machine's paths.
func guardDisplay(rule string) string {
	return strings.NewReplacer("@FACTORY_LIVE_HOME@", "<live home>", "@FACTORY_USER_CONFIG@", "~/.config",
		"@FACTORY_HOME_DIR@", "~").Replace(rule)
}

// guardGroups classify the rules by purpose; a rule nothing matches goes to Other, never to a made-up group.
var guardGroupDefs = []struct {
	id, name, why string
	match         func(string) bool
}{
	{"pr", "Pull requests and merges", "Who may open, ready and merge pull requests. Merging stays with the runner and the owner.",
		func(r string) bool {
			return strings.HasPrefix(r, "Bash(gh pr") || strings.HasPrefix(r, "Bash(hivemill pr")
		}},
	{"gh", "Other GitHub calls", "Reading issues and CI runs; any --admin override is denied.",
		func(r string) bool { return strings.HasPrefix(r, "Bash(gh ") || strings.Contains(r, "--admin") }},
	{"tools", "Whole tools", "A tool denied or allowed outright: a role that reviews reads but never edits.",
		func(r string) bool {
			return r == "Edit" || r == "Write" || r == "MultiEdit" || r == "NotebookEdit" || r == "Read"
		}},
	{"push", "Pushes", "Where a session may push: its own factory/* branch only, never main, never a force push.",
		func(r string) bool { return strings.HasPrefix(r, "Bash(git push") }},
	{"term", "Terminal sessions (hc, herdr)", "Starting, stopping and typing into other agents' terminals is the runner's job.",
		func(r string) bool { return strings.HasPrefix(r, "Bash(hc ") || strings.HasPrefix(r, "Bash(herdr") }},
	{"priv", "Privilege and containers", "No sudo, su, doas, pkexec or docker: a session runs as the factory user only.",
		func(r string) bool {
			for _, p := range []string{"Bash(sudo", "Bash(su:", "Bash(doas", "Bash(pkexec", "Bash(docker"} {
				if strings.HasPrefix(r, p) {
					return true
				}
			}
			return false
		}},
	{"db", "The factory DB", "Sessions never open factory.db directly; they go through hivemill and factory commands.",
		func(r string) bool { return strings.HasPrefix(r, "Bash(sqlite3") }},
	{"rm", "Deleting the factory", "No recursive delete of the live home.",
		func(r string) bool { return strings.HasPrefix(r, "Bash(rm ") }},
	{"files", "Files of the live home and config", "The live home and ~/.config/factory belong to the owner and the tick; sessions edit their own worktree.",
		func(r string) bool {
			return strings.HasPrefix(r, "Edit(") || strings.HasPrefix(r, "Write(") || strings.HasPrefix(r, "Read(")
		}},
	{"git", "Git, read only", "Reading history and state in a worktree.",
		func(r string) bool { return strings.HasPrefix(r, "Bash(git ") }},
	{"go", "Go toolchain", "Build, test, vet and format with the pinned toolchain, offline.",
		func(r string) bool { return strings.Contains(r, "/go/bin/go") || strings.Contains(r, "gofmt") }},
	{"factory", "Factory and hivemill commands", "The CLI the session uses to report and ask.",
		func(r string) bool {
			return strings.HasPrefix(r, "Bash(factory") || strings.HasPrefix(r, "Bash(hivemill")
		}},
	{"workflow", "Workflows", "Workflow tool runs.",
		func(r string) bool { return strings.HasPrefix(r, "Workflow") }},
	{"web", "Network tools", "Web fetch and search.",
		func(r string) bool { return strings.HasPrefix(r, "WebFetch") || strings.HasPrefix(r, "WebSearch") }},
}

func guardGroupOf(rule string) int {
	for i, g := range guardGroupDefs {
		if g.match(rule) {
			return i
		}
	}
	return -1
}

// roleRules reads permissions.allow and .deny of each role template of the factory home.
func roleRules(home string) (map[string][2][]string, error) {
	out := map[string][2][]string{}
	for _, r := range guardRoles {
		p := filepath.Join(home, "roles", "hivemill", r[0]+".json.in")
		b, err := readRoleFile(p)
		if err != nil {
			return nil, fmt.Errorf("cannot read the %s template", r[0])
		}
		var doc struct {
			Permissions struct {
				Allow       []string `json:"allow"`
				Deny        []string `json:"deny"`
				DefaultMode string   `json:"defaultMode"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("the %s template is not valid JSON", r[0])
		}
		out[r[0]] = [2][]string{doc.Permissions.Allow, doc.Permissions.Deny}
		if doc.Permissions.DefaultMode != "" {
			out[r[0]+"#mode"] = [2][]string{{doc.Permissions.DefaultMode}}
		}
	}
	return out, nil
}

// guardGrouped groups the rules of one list (0 allow, 1 deny) across the roles, with the roles that have each rule.
func guardGrouped(rules map[string][2][]string, list int, added map[string]bool) ([]guardGroup, int) {
	roles := map[string][]string{}
	var order []string
	for _, r := range guardRoles {
		for _, x := range rules[r[0]][list] {
			if roles[x] == nil {
				order = append(order, x)
			}
			roles[x] = append(roles[x], r[1])
		}
	}
	if list == 1 {
		for x := range added {
			if roles[x] == nil {
				order = append(order, x)
				roles[x] = nil
			}
		}
	}
	groups := make([]guardGroup, len(guardGroupDefs)+1)
	for i, g := range guardGroupDefs {
		groups[i] = guardGroup{ID: g.id, Name: g.name, Why: g.why}
	}
	groups[len(guardGroupDefs)] = guardGroup{ID: "other", Name: "Other", Why: "Rules no group above describes."}
	for _, x := range order {
		i := guardGroupOf(x)
		if i < 0 {
			i = len(guardGroupDefs)
		}
		who := strings.Join(roles[x], ", ")
		if len(roles[x]) == len(guardRoles) || (added[x] && list == 1) {
			who = "all roles"
		}
		groups[i].Rules = append(groups[i].Rules, guardRule{Rule: guardDisplay(x), Roles: who, Added: added[x] && list == 1})
	}
	var out []guardGroup
	for _, g := range groups {
		if len(g.Rules) > 0 {
			out = append(out, g)
		}
	}
	return out, len(order)
}

// guardPage builds the page. entered and errs re-show a failed form.
func (s *obsServer) guardPage(entered, errs map[string]string) *guardPage {
	home := s.r.Env.Home
	g := &guardPage{HaltPct: usageHaltPct, OverlayPath: "state/hivemill/console/guard-deny.json", Entered: entered["rule"], RuleErr: errs["rule"]}
	overlay, err := readGuardOverlay(home)
	if err != nil {
		g.OverlayErr = "The overlay file is damaged, so every session launch is refused until it is fixed or deleted on the factory's machine."
	}
	g.Overlay = make([]string, 0, len(overlay))
	added := map[string]bool{}
	for _, d := range overlay {
		g.Overlay = append(g.Overlay, guardDisplay(d))
		added[d] = true
	}
	rules, err := roleRules(home)
	if err != nil {
		g.TemplateErr = err.Error()
		rules = map[string][2][]string{}
	}
	for _, r := range guardRoles {
		dm := "not set"
		if m := rules[r[0]+"#mode"]; len(m[0]) > 0 {
			dm = m[0][0]
		}
		g.Roles = append(g.Roles, guardRole{Role: r[0], Name: r[1], Mode: SessionPermissionMode, DefaultMode: dm})
	}
	g.Deny, g.DenyN = guardGrouped(rules, 1, added)
	g.Allow, g.AllowN = guardGrouped(rules, 0, nil)
	g.Network = "None. No role allows or denies WebFetch or WebSearch, and every session starts with an empty MCP config (--strict-mcp-config)."
	for _, gr := range append(append([]guardGroup{}, g.Deny...), g.Allow...) {
		if gr.ID == "web" {
			g.Network = "The role templates carry WebFetch or WebSearch rules (see Network tools above). Every session starts with an empty MCP config (--strict-mcp-config)."
		}
	}
	g.Export, g.ExportState, g.ExportLine = s.guardExportSummary()
	g.Protected = guard.ProtectedMarkers()
	g.Checks = []guardKV{
		{K: "Protected trees", V: "Edits and writes under the trees below are blocked; reads and runs stay allowed."},
		{K: "Privilege words", V: "sudo, su, doas, pkexec and docker are blocked anywhere in a command, including inside scripts and substitutions."},
		{K: "Push pin", V: "A coder pushes only its own task branch, from its own worktree (from the guard export)."},
		{K: "Public text", V: "Pushes to public repos are scanned for private names and terms (public_text_repos, scrub_terms_file)."},
		{K: "Own goal", V: "A worker reads and changes only its own goal's tasks (from the guard export)."},
		{K: "Fail closed", V: "A missing or stale guard export, a crash or a timeout blocks the call; it never allows it."},
	}
	for _, k := range guardStopKeys {
		def := limitDefFor(k)
		st := guardStopRow{Key: k, Name: def.name, Help: def.help, Value: strings.TrimSpace(s.r.Store.Cfg(k)), Source: s.settingsSource(k), Lower: true}
		if v, ok := entered[k]; ok {
			st.Entered = v
		}
		st.Err = errs[k]
		g.Stops = append(g.Stops, st)
	}
	for i := range g.Stops {
		g.Stops[i].Unit, g.Stops[i].Input, g.Stops[i].Btn = "%", g.Stops[i].Value, "Lower"
	}
	for _, k := range guardUsageKeys {
		t := guardUsageText[k]
		raw := strings.TrimSpace(s.r.Store.Cfg(k))
		st := guardStopRow{Key: k, Name: t[0], Help: t[1], Unit: t[2], Value: or(raw, "off"), Input: raw, Source: s.settingsSource(k),
			Lower: true, Btn: "Lower", Entered: entered[k], Err: errs[k]}
		switch {
		case k == "max_day_pct" && raw == "":
			st.Btn = "Set"
		case k == "usage_require_5h":
			st.Lower, st.Btn = raw != "on", "Turn on"
		}
		g.Stops = append(g.Stops, st)
	}
	return g
}

// guardUsageText is the name, help and unit of each guardUsageKeys row.
var guardUsageText = map[string][3]string{
	"max_day_pct": {"Daily usage cap", "No new run once the weekly plan usage has risen this many percentage points since the day began " +
		"(day_start_hour). Off: no daily cap. Whole points from 1 to 100; set or lower it here, clear or raise it in the boss chat.", "%"},
	"usage_max_age_s": {"Oldest usage reading trusted", "An older reading counts as unknown and holds new runs. The reading is refreshed " +
		"only while an interactive Claude session renders its status line, so a low value holds dispatch more often. " +
		fmt.Sprintf("Whole seconds from %d to %d; only lowers here.", guardAgeMin, guardAgeMax), "s"},
	"usage_require_5h": {"Require the 5-hour reading", "On: a reading with no 5-hour field counts as unknown and holds new runs. " +
		"Only turns on here; turning it off is the owner's decision in the boss chat.", ""},
}

// limitDefFor is the Limits page's name and help of a key, or an empty def.
func limitDefFor(k string) limitDef {
	for _, g := range limitDefs {
		for _, d := range g.defs {
			if d.key == k {
				return d
			}
		}
	}
	return limitDef{key: k, name: k}
}

// guardExportSummary reads run/guard-export.json: its age against the guard's limit, test_sandbox, whether each
// secret-like key is set, and counts. Never a path or a repo list.
func (s *obsServer) guardExportSummary() ([]guardKV, string, string) {
	p := filepath.Join(s.r.Env.Home, "run", "guard-export.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, "bad", "No guard export on this machine. Where the factory DB exists the guard then blocks what needs it; `hivemill guard export` writes it, and the daemon rewrites it every minute."
	}
	var ex struct {
		Version     int                 `json:"version"`
		GeneratedAt string              `json:"generated_at"`
		Config      map[string]string   `json:"config"`
		AgentGoals  map[string]string   `json:"agent_goals"`
		LeadGoals   map[string][]string `json:"lead_goals"`
		Worktrees   map[string]string   `json:"task_worktrees"`
	}
	if json.Unmarshal(b, &ex) != nil {
		return nil, "bad", "The guard export is damaged: the guard blocks what needs it until `hivemill guard export` rewrites it."
	}
	state, line := "ok", ""
	at, err := time.Parse(time.RFC3339, ex.GeneratedAt)
	age := s.now().Sub(at)
	switch {
	case err != nil:
		state, line = "bad", "The guard export has no valid time: the guard treats it as stale and blocks what needs it."
	case age > guard.GuardExportMaxAge:
		state, line = "bad", fmt.Sprintf("Stale: written %s ago, over the %s the guard accepts. It blocks pushes and goal reads until the export is fresh.", ageText(age), ageText(guard.GuardExportMaxAge))
	default:
		line = fmt.Sprintf("Fresh: written %s ago. The guard accepts up to %s and fails closed after that.", ageText(age), ageText(guard.GuardExportMaxAge))
	}
	kv := []guardKV{{K: "Version", V: strconv.Itoa(ex.Version)}}
	sb := ex.Config["test_sandbox"]
	kv = append(kv, guardKV{K: "test_sandbox", V: or(sb, "0"), Note: "1 = tests run in the sandbox"})
	keys := make([]string, 0, len(ex.Config))
	for k := range ex.Config {
		if k != "test_sandbox" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := strings.TrimSpace(ex.Config[k])
		shown := "not set"
		if v != "" {
			shown = "set"
			if !consoleSecret(k) {
				shown = fmt.Sprintf("%d entries", len(csv(v)))
			}
		}
		kv = append(kv, guardKV{K: k, V: shown})
	}
	kv = append(kv, guardKV{K: "Agents with a goal", V: strconv.Itoa(len(ex.AgentGoals))},
		guardKV{K: "Leads with goals", V: strconv.Itoa(len(ex.LeadGoals))},
		guardKV{K: "Task worktrees", V: strconv.Itoa(len(ex.Worktrees)), Note: "paths not shown"})
	return kv, state, line
}

// ageText is a short duration: 40s, 4m, 3h.
func ageText(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// postGuardrails takes the two tightening edits; anything else is refused with guardLoosenMsg.
func (s *obsServer) postGuardrails(w http.ResponseWriter, req *http.Request, sess string) {
	f := req.PostForm
	for k := range f {
		switch k {
		case "csrf", "op", "rule", "key", "value", "confirm":
		default: // allow, remove, ask, defaultMode, ...: never accepted here
			http.Error(w, guardLoosenMsg, http.StatusForbidden)
			return
		}
	}
	confirmed := f.Get("confirm") == "yes"
	switch f.Get("op") {
	case "deny":
		rule := strings.TrimSpace(f.Get("rule"))
		if err := CheckDenyRule(rule); err != nil {
			s.guardFail(w, req, sess, map[string]string{"rule": rule}, map[string]string{"rule": err.Error()})
			return
		}
		if !confirmed {
			s.settingsRender(w, req, sess, "guardrails", "Settings: guardrails", &settingsExt{Confirm: &settingsConfirm{
				Action: "/settings/guardrails", Verb: "Add deny rule", New: guardDisplay(rule), Back: "/settings/guardrails",
				What: "Every role (coder, judge, planner, boss) gets this deny rule in the settings of its next session, on every machine. " +
					"A running session keeps its settings until it restarts. Removing the rule later is not offered here: " +
					"edit state/hivemill/console/guard-deny.json on the factory's machine.",
				Fields: [][2]string{{"op", "deny"}, {"rule", rule}}}}, http.StatusOK)
			return
		}
		added, err := AddGuardDeny(s.r.Env.Home, rule)
		if err != nil {
			s.guardFail(w, req, sess, map[string]string{"rule": rule}, map[string]string{"rule": err.Error()})
			return
		}
		if !added {
			settingsDone(w, req, "/settings/guardrails", "deny-had")
			return
		}
		s.consoleAudit(req, "guard deny", "", rule)
		settingsDone(w, req, "/settings/guardrails", "deny-added")
	case "lower":
		k := f.Get("key")
		if slicesContains(guardUsageKeys, k) {
			s.guardUsage(w, req, sess, k, strings.TrimSpace(f.Get("value")), confirmed)
			return
		}
		ok := false
		for _, x := range guardStopKeys {
			ok = ok || x == k
		}
		if !ok {
			http.Error(w, guardLoosenMsg, http.StatusForbidden)
			return
		}
		v := strings.TrimSpace(f.Get("value"))
		old := strings.TrimSpace(s.r.Store.Cfg(k))
		o, oerr := strconv.Atoi(old)
		n, err := strconv.Atoi(v)
		switch {
		case err != nil || n < 1 || n > 100:
			s.guardFail(w, req, sess, map[string]string{k: v}, map[string]string{k: "enter a whole percentage from 1 to 100"})
			return
		case oerr == nil && n > o:
			http.Error(w, guardLoosenMsg, http.StatusForbidden)
			return
		case oerr == nil && n == o:
			settingsDone(w, req, "/settings/guardrails", "nochange")
			return
		}
		if !confirmed {
			def := limitDefFor(k)
			s.settingsRender(w, req, sess, "guardrails", "Settings: guardrails", &settingsExt{Confirm: &settingsConfirm{
				Action: "/settings/guardrails", Verb: "Lower " + strings.ToLower(def.name), Old: old + "%", New: v + "%", Back: "/settings/guardrails",
				What: def.help + " Lowering it from " + old + "% to " + v + "% holds new runs sooner; runs already going finish. " +
					"Raising it again is the owner's decision in the boss chat.",
				Fields: [][2]string{{"op", "lower"}, {"key", k}, {"value", v}}}}, http.StatusOK)
			return
		}
		if err := s.r.Store.SetCfg(k, v); err != nil {
			s.guardFail(w, req, sess, map[string]string{k: v}, map[string]string{k: err.Error()})
			return
		}
		s.consoleAudit(req, k, old, v)
		settingsDone(w, req, "/settings/guardrails", "limit-lowered."+k)
	default: // remove, allow, raise, edit: loosening, or nothing this page does
		http.Error(w, guardLoosenMsg, http.StatusForbidden)
	}
}

func (s *obsServer) guardFail(w http.ResponseWriter, req *http.Request, sess string, entered, errs map[string]string) {
	x := &settingsExt{Guard: s.guardPage(entered, errs), Err: "Nothing was saved."}
	s.settingsRender(w, req, sess, "guardrails", "Settings: guardrails", x, http.StatusUnprocessableEntity)
}

func slicesContains(list []string, x string) bool {
	for _, v := range list {
		if v == x {
			return true
		}
	}
	return false
}

// guardUsage tightens one guardUsageKeys key: a malformed value re-shows the form, a loosening one is refused, and
// a tightening one goes through the confirm step, then Store.SetCfg and console.change.
func (s *obsServer) guardUsage(w http.ResponseWriter, req *http.Request, sess, k, v string, confirmed bool) {
	raw := strings.TrimSpace(s.r.Store.Cfg(k))
	if msg, loosen := guardUsageCheck(k, raw, v); loosen {
		http.Error(w, guardLoosenMsg, http.StatusForbidden)
		return
	} else if msg != "" {
		s.guardFail(w, req, sess, map[string]string{k: v}, map[string]string{k: msg})
		return
	}
	if v == raw {
		settingsDone(w, req, "/settings/guardrails", "nochange")
		return
	}
	t := guardUsageText[k]
	show := func(x string) string {
		if x == "" || x == "off" {
			return "off"
		}
		if t[2] == "%" {
			return x + " points"
		}
		if t[2] == "s" {
			return x + " s"
		}
		return x
	}
	if !confirmed {
		effect := map[string]string{
			"max_day_pct":      "New runs wait once today's rise in weekly usage reaches the new cap; runs already going finish.",
			"usage_max_age_s":  "A usage reading older than the new limit holds new runs. With no interactive session open, the reading ages and dispatch holds sooner.",
			"usage_require_5h": "A reading with no 5-hour field holds new runs; runs already going finish.",
		}[k]
		verb := "Lower " + strings.ToLower(t[0])
		if k == "usage_require_5h" {
			verb = t[0]
		} else if raw == "" {
			verb = "Set " + strings.ToLower(t[0])
		}
		s.settingsRender(w, req, sess, "guardrails", "Settings: guardrails", &settingsExt{Confirm: &settingsConfirm{
			Action: "/settings/guardrails", Verb: verb, Old: show(raw), New: show(v), Back: "/settings/guardrails",
			What:   effect + " Loosening it again is the owner's decision in the boss chat.",
			Fields: [][2]string{{"op", "lower"}, {"key", k}, {"value", v}}}}, http.StatusOK)
		return
	}
	if err := s.r.Store.SetCfg(k, v); err != nil {
		s.guardFail(w, req, sess, map[string]string{k: v}, map[string]string{k: err.Error()})
		return
	}
	s.consoleAudit(req, k, raw, v)
	settingsDone(w, req, "/settings/guardrails", "limit-tightened."+k)
}
