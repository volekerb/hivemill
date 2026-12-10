package hm

import (
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Navigation groups the console by the owner's job. All-factories is a scope
// with an overview, not a second set of writable factory pages.
type obsNavItem struct {
	Label, Href, Icon, Current string
}

func (p *obsPage) NavGroup() string {
	if p.NotFound != "" || p.LoadErr != "" || p.Kind == "missing" || p.Kind == "error" {
		return ""
	}
	if p.Kind == "project" || p.path == "/goal" {
		return "Work"
	}
	switch p.Section {
	case "spend", "flow", "quality", "changelog":
		return "Insights"
	case "settings", "limits":
		return "Settings"
	case "tasks", "board", "goals", "machines":
		return "Work"
	}
	return "Home"
}

func (p *obsPage) FleetScope() bool { return p.HubOnly || p.Kind == "hub" }

func (p *obsPage) PrimaryNav() []obsNavItem {
	home := p.Q("/")
	if p.FleetScope() {
		home = p.AllFactoriesQ()
	}
	items := []obsNavItem{{"Home", home, "home", ""}}
	if !p.FleetScope() {
		items = append(items, obsNavItem{"Work", p.Q("/tasks"), "tasks", ""},
			obsNavItem{"Insights", p.Q("/flow"), "flow", ""},
			obsNavItem{"Settings", p.Q("/settings/limits"), "limits", ""})
	}
	for i := range items {
		if items[i].Label == p.NavGroup() {
			items[i].Current = "true"
			if items[i].Label == "Home" || items[i].Label == "Settings" {
				items[i].Current = "page"
			}
		}
	}
	return items
}

func (p *obsPage) SectionNav() []obsNavItem {
	if p.FleetScope() {
		return nil
	}
	var names [][2]string
	switch p.NavGroup() {
	case "Work":
		names = [][2]string{{"tasks", "Tasks"}, {"board", "Board"}, {"goals", "Goals"}, {"machines", "Machines"}}
	case "Insights":
		names = [][2]string{{"flow", "Flow"}, {"quality", "Quality"}, {"spend", "Spend & tokens"}, {"changelog", "Changelog"}}
	}
	var items []obsNavItem
	for _, n := range names {
		item := obsNavItem{Label: n[1], Href: p.Q("/" + n[0])}
		if p.Current(n[0]) {
			item.Current = "page"
		}
		items = append(items, item)
	}
	if p.NavGroup() == "Work" {
		// Investigate is always one click from Work: a task's own view, or the
		// task list in investigate mode where every row opens that view.
		item := obsNavItem{Label: "Investigate", Href: p.Q("/tasks", "view", "investigate")}
		if p.Task != nil {
			item.Href = p.InvestigateQ("")
		}
		if p.Investigation != nil || p.InvestigateList() {
			item.Current = "page"
			for i := range items {
				items[i].Current = ""
			}
		}
		items = append(items, item)
		// A task page pairs its two views: Investigate (the default) and the
		// full history with every phase, prompt, session and event.
		if p.Kind == "task" && p.Task != nil {
			hist := obsNavItem{Label: "Full history", Href: p.HistoryQ()}
			if p.TaskHistory() {
				hist.Current = "page"
				for i := range items {
					items[i].Current = ""
				}
			}
			items = append(items, hist)
		}
	}
	return items
}

// TaskHistory is the task page's long view (view=history). Any other view of
// /task is Investigate, the default.
func (p *obsPage) TaskHistory() bool {
	return p.path == "/task" && p.Sel.Get("view") == "history"
}

// HistoryQ is this task's full history view, keeping origin evidence context.
func (p *obsPage) HistoryQ() string {
	return p.EvidenceQ("/task", "k", p.Task.Key, "view", "history")
}

// TaskHistoryQ is a task's full history view, keeping the page's filters. Links
// that jump to a history section (#steps, #phases, #sessions) use it.
func (p *obsPage) TaskHistoryQ(key string) string {
	return p.Q("/task", "k", key, "view", "history")
}

// InvestigateList is /tasks in investigate mode: each row links to the task's
// investigate view.
func (p *obsPage) InvestigateList() bool {
	return p.path == "/tasks" && p.Sel.Get("view") == "investigate"
}

// InvestigateTaskQ is a task's investigate view, keeping the page's filters.
func (p *obsPage) InvestigateTaskQ(key string) string {
	return p.Q("/task", "k", key, "view", "investigate")
}

func (p *obsPage) ScopeLabel() string {
	if p.FleetScope() {
		return "All factories"
	}
	label := or(p.Label, "This factory")
	if p.Scoped() {
		label += " / " + or(p.PFilter, "All projects")
	}
	return label
}

// scopePath keeps a destination that exists on another factory, never a task,
// session or goal key belonging to the factory being left.
func (p *obsPage) scopePath() string {
	if p.Kind == "settings" {
		if p.Console != nil && p.Console.Tab != "login" && strings.HasPrefix(p.path, "/settings/") {
			return p.path
		}
		return "/settings/limits"
	}
	switch p.path {
	case "/board", "/tasks", "/goals", "/machines", "/flow", "/quality", "/spend", "/changelog", "/limits":
		return p.path
	case "/task", "/session", "/project":
		return "/tasks"
	case "/goal":
		return "/goals"
	}
	return "/"
}

// scopeView transfers view choices, never factory-local object identifiers or
// pagination. Each destination still validates its own filter and sort values.
func (p *obsPage) scopeView() []string {
	var keys []string
	switch p.scopePath() {
	case "/spend":
		by := p.Sel.Get("by")
		if by == "agent" {
			by = "role"
		}
		if slices.Contains(SpendGroups, by) {
			return []string{"by", by}
		}
	case "/board":
		if p.Sel.Get("view") == "all" {
			return []string{"view", "all"}
		}
	case "/flow":
		keys = []string{"view", "status", "stage", "sort", "dir"}
	case "/tasks":
		if p.path == "/tasks" {
			keys = []string{"status", "sort", "dir"}
			if p.InvestigateList() {
				keys = append(keys, "view")
			}
		}
	case "/goals":
		if p.path == "/goals" {
			keys = []string{"show"}
		}
	case "/quality":
		keys = []string{"sort", "dir"}
	case "/changelog":
		keys = []string{"group"}
	case "/settings/search", "/settings/skills":
		keys = []string{"q"}
	}
	var args []string
	for _, key := range keys {
		if value := p.Sel.Get(key); value != "" {
			args = append(args, key, value)
		}
	}
	return args
}

// setNavigationContext carries a reading selection through pages whose own data
// is not filtered by it, including Settings and the fleet overview.
func (p *obsPage) setNavigationContext(q url.Values) {
	p.PFilter = q.Get("project")
	if days, err := strconv.Atoi(q.Get("days")); err == nil && days > 0 && days <= 3650 {
		p.Days = days
	}
	if rng, err := parseObsRange(q); err == nil {
		p.Range = rng
	}
}

// SettingsQ carries the reading context between settings categories and search
// results. Settings still belong to the factory; project never scopes a write.
func (p *obsPage) SettingsQ(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return href
	}
	var args []string
	for key, values := range u.Query() {
		for _, value := range values {
			args = append(args, key, value)
		}
	}
	path := p.Q(u.Path, args...)
	if u.Fragment != "" {
		path += "#" + u.EscapedFragment()
	}
	return path
}

func (p *obsPage) SettingsContext() []hiddenField {
	u, _ := url.Parse(p.Q("/settings/search"))
	var fields []hiddenField
	for _, key := range []string{"project", "days", "from", "to", "theme"} {
		if value := u.Query().Get(key); value != "" {
			fields = append(fields, hiddenField{key, value})
		}
	}
	return fields
}

func (p *obsPage) FactoryQ(peer railPeer) template.URL {
	q := *p
	q.F.Machine, q.F.Harness = "", ""
	q.PFilter = ""
	for _, project := range peer.Projects {
		if project == p.PFilter {
			q.PFilter = project
			break
		}
	}
	path := q.Q(p.scopePath(), append(p.scopeView(), "theme", or(p.Theme, "auto"))...)
	return peerHref(string(peer.Href), path)
}

func (p *obsPage) LocalFactoryQ() string {
	q := *p
	q.PFilter = ""
	if p.FleetScope() && p.Rail != nil && slices.Contains(p.Rail.KnownProjects, p.PFilter) {
		q.PFilter = p.PFilter
	}
	return q.Q(p.scopePath(), p.scopeView()...)
}

func (p *obsPage) AllFactoriesQ() string {
	base := "/all"
	if !p.HasHub && !p.HubOnly && p.HubURL != "" {
		base = p.HubURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return "/all"
	}
	q := *p
	q.F.Machine, q.F.Harness = "", ""
	context, _ := url.Parse(q.Q("/all", "theme", or(p.Theme, "auto")))
	v := u.Query()
	for key, values := range context.Query() {
		v[key] = values
	}
	u.RawQuery = v.Encode()
	return u.String()
}
