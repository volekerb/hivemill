package hm

import (
	"html"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestNavigationGroupsAndScopeBeforeContent(t *testing.T) {
	r, _ := summaryRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	_, body := obsGet(t, h, "/flow?project=www&days=7&theme=dark")
	nav := shellSection(t, body, `<nav class="screens" aria-label="Primary">`, `</nav>`)
	for _, label := range []string{"Home", "Work", "Insights", "Settings"} {
		if !strings.Contains(nav, ">"+label+"</a>") {
			t.Errorf("primary lacks %s: %s", label, nav)
		}
	}
	if strings.Count(nav, "<a ") != 4 {
		t.Errorf("primary must have four destinations: %s", nav)
	}
	if !strings.Contains(body, `<nav class="section-nav" aria-label="Insights">`) {
		t.Error("current section pages must be contextual")
	}
	scope := strings.Index(body, `<details class="scope-choice">`)
	main := strings.Index(body, `<main id="main"`)
	if scope < 0 || scope > main {
		t.Error("scope chooser must precede content on desktop and phone")
	}
	if !strings.Contains(body, `href="/settings/limits?days=7&amp;project=www&amp;theme=dark"`) {
		t.Error("navigation must retain explicit selection into Settings")
	}
	// Investigate is reachable from Work without opening a task, and never a primary destination.
	for _, path := range []string{"/tasks", "/board", "/goals", "/machines"} {
		_, page := obsGet(t, h, path)
		sub := shellSection(t, page, `<nav class="section-nav" aria-label="Work">`, `</nav>`)
		if !strings.Contains(sub, `<a href="/tasks?view=investigate">Investigate</a>`) {
			t.Errorf("%s: Work sub-nav lacks Investigate: %s", path, sub)
		}
		if strings.Contains(shellSection(t, page, `<nav class="screens" aria-label="Primary">`, `</nav>`), "Investigate") {
			t.Errorf("%s: Investigate must stay out of the primary nav", path)
		}
	}
	_, task := obsGet(t, h, "/task?k=box-a%2FT-4&view=history")
	if !strings.Contains(shellSection(t, task, `<nav class="section-nav" aria-label="Work">`, `</nav>`), `<a href="/task?k=box-a%2FT-4&amp;view=investigate">Investigate</a>`) {
		t.Error("a task page's Investigate item opens that task's view, with no empty step")
	}
}

func TestInvestigateQOmitsEmptyStep(t *testing.T) {
	p := &obsPage{Days: 30, Task: &ObsTask{Key: "box-a/T-4"}}
	if got := p.InvestigateQ(""); got != "/task?k=box-a%2FT-4&view=investigate" {
		t.Errorf("InvestigateQ(\"\") = %s", got)
	}
	if got := p.InvestigateQ("abc"); got != "/task?k=box-a%2FT-4&step=abc&view=investigate" {
		t.Errorf("InvestigateQ(abc) = %s", got)
	}
	if got := p.InvestigateTaskQ("box-a/T-9"); got != "/task?k=box-a%2FT-9&view=investigate" {
		t.Errorf("InvestigateTaskQ = %s", got)
	}
}

func TestHomeAttentionHasOnePrimaryDisplay(t *testing.T) {
	r, _ := summaryRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	_, body := obsGet(t, h, "/")
	header := shellSection(t, body, `<header class="top">`, `</header>`)
	if strings.Contains(header, `class="you"`) || strings.Contains(header, "waiting in this factory") {
		t.Error("Home header repeats its attention queue")
	}
	if !strings.Contains(body, `<details class="machine-status">`) {
		t.Error("machine telemetry must disclose on demand rather than repeat on every view")
	}
	h.(*obsServer).hub = NewHub(nil)
	for _, path := range []string{"/tasks?project=www", "/spend?project=www", "/settings/limits?project=www"} {
		_, page := obsGet(t, h, path)
		top := shellSection(t, page, `<header class="top">`, `</header>`)
		if strings.Count(top, `class="you"`) != 1 || strings.Contains(top, "waiting in this factory") || strings.Contains(top, "in all factories") {
			t.Errorf("%s must have one attention link without repeating its count: %s", path, top)
		}
		if !strings.Contains(path, "/settings/") && !strings.Contains(top, "in all projects</a>") {
			t.Errorf("%s must label the factory-wide count", path)
		}
	}
}

func TestFactoryScopeKeepsTransferableContext(t *testing.T) {
	for _, tc := range []struct{ path, kind, query, want string }{
		{"/spend", "spend", "by=task&k=old-task&s=old-session&t=old-task&machine=box-a&harness=local", "/spend?by=task&days=7&project=www&theme=dark"},
		{"/flow", "flow", "view=timing&sort=total&dir=desc&status=held&stage=ci&page=3", "/flow?days=7&dir=desc&project=www&sort=total&stage=ci&status=held&theme=dark&view=timing"},
		{"/board", "board", "view=all&t=old-task", "/board?days=7&project=www&theme=dark&view=all"},
		{"/tasks", "tasks", "view=investigate&status=failed&k=old-task", "/tasks?days=7&project=www&status=failed&theme=dark&view=investigate"},
		{"/tasks", "tasks", "view=all", "/tasks?days=7&project=www&theme=dark"},
		{"/task", "task", "k=old-task", "/tasks?days=7&project=www&theme=dark"},
		{"/session", "session", "s=old-session", "/tasks?days=7&project=www&theme=dark"},
		{"/goal", "goals", "g=old-goal&p=www", "/goals?days=7&project=www&theme=dark"},
		{"/project", "project", "p=www", "/tasks?days=7&project=www&theme=dark"},
		{"/settings/search", "settings", "q=machine&token=private", "/settings/search?days=7&project=www&q=machine&theme=dark"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			sel, _ := url.ParseQuery(tc.query)
			p := &obsPage{path: tc.path, Kind: tc.kind, Days: 7, PFilter: "www", Theme: "dark", Sel: sel, F: ObsFilter{Machine: "box-a", Harness: "local"}, Console: &consoleView{Tab: "search"}}
			peer := railPeer{Href: "https://factory.example/", Projects: []string{"docs", "www"}}
			if got := string(p.FactoryQ(peer)); got != "https://factory.example"+tc.want {
				t.Errorf("known project: %s", got)
			}
			peer.Projects = []string{"docs"}
			if got := string(p.FactoryQ(peer)); got != "https://factory.example"+strings.Replace(tc.want, "project=www&", "", 1) {
				t.Errorf("foreign project must clear: %s", got)
			}
			peer.Projects = nil
			if got := string(p.FactoryQ(peer)); strings.Contains(got, "project=") {
				t.Errorf("unknown peer must clear project: %s", got)
			}
			if p.PFilter != "www" || p.F.Machine != "box-a" {
				t.Fatal("scope switching mutated the current page")
			}
		})
	}
	p := &obsPage{path: "/spend", Kind: "spend", Days: 7, PFilter: "www", Theme: "dark", Sel: url.Values{"by": {"task"}}}
	if got := p.LocalFactoryQ(); got != "/spend?by=task&days=7&theme=dark" {
		t.Errorf("clear project must keep Spend view: %s", got)
	}
	p.Sel.Set("by", "invalid")
	if got := p.LocalFactoryQ(); strings.Contains(got, "by=") {
		t.Errorf("invalid grouping transferred: %s", got)
	}
	p.Kind, p.path, p.Console = "settings", "/settings/login", &consoleView{Tab: "login"}
	p.Sel = url.Values{"token": {"private"}}
	if got := string(p.FactoryQ(railPeer{Href: "https://factory.example"})); got != "https://factory.example/settings/limits?days=7&theme=dark" {
		t.Errorf("login is local to a factory: %s", got)
	}
}

func TestSettingsNavigationRetainsReadingContext(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	spendWrite(t, filepath.Join(c.r.Env.Home, "kit", "skills.json"), map[string]any{"schemaVersion": 1, "skills": []map[string]string{{"name": "demo", "repo": "https://example.com/demo", "commit": strings.Repeat("a", 40), "path": "skills/demo", "license": "MIT"}}})
	for _, query := range []string{"project=www&days=30&theme=dark", "project=www&from=2026-11-01&to=2026-11-07&theme=light"} {
		for _, tab := range []string{"limits", "agents", "models", "search", "skills"} {
			path := "/settings/" + tab + "?" + query
			if tab == "search" {
				path += "&q=machine"
			} else if tab == "skills" {
				path += "&q=no-matching-skill"
			}
			w := c.do(http.MethodGet, path, nil, "", nil)
			body := html.UnescapeString(w.Body.String())
			if w.Code != 200 {
				t.Fatalf("%s: %d", path, w.Code)
			}
			context, _ := url.ParseQuery(query)
			for _, dest := range []string{"/tasks", "/flow", "/settings/agents"} {
				if !strings.Contains(body, `href="`+dest+"?"+context.Encode()+`"`) {
					t.Errorf("%s lost context to %s", path, dest)
				}
			}
			search := shellSection(t, body, `<form class="fbar set-search"`, "</form>")
			for key, values := range context {
				if !strings.Contains(search, `name="`+key+`" value="`+values[0]+`"`) {
					t.Errorf("%s search lost %s", path, key)
				}
			}
			if tab == "skills" {
				skillSearch := shellSection(t, body, `<form class="fbar skill-search"`, "</form>")
				for key, values := range context {
					if !strings.Contains(skillSearch, `name="`+key+`" value="`+values[0]+`"`) {
						t.Errorf("registered skills search lost %s", key)
					}
				}
				for _, label := range []string{"Clear search", "Show all skills"} {
					if !strings.Contains(body, `href="/settings/skills?`+context.Encode()+`">`+label+`</a>`) {
						t.Errorf("%s lost skills context", label)
					}
				}
			}
			if tab == "models" && !strings.Contains(body, `href="/settings/agents?`+context.Encode()+`#agent-`) {
				t.Error("model role editor lost reading context")
			}
			if !strings.Contains(body, "Settings apply to this factory.") {
				t.Error("project context must not imply project-scoped settings")
			}
			if tab == "search" && !strings.Contains(body, `href="/settings/machines?`+context.Encode()+`#`) {
				t.Errorf("search result lost context: %s", path)
			}
		}
	}
}

func TestFleetScopeIsAnOverviewWithContextualFactoryLinks(t *testing.T) {
	peer := peerServer(t, "Pilot", nil, func(s *Summary) { s.Runner.Projects = []string{"www"} })
	hub := NewHub([]string{peer.URL})
	h, err := HubHandler(hub, false)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = obsGet(t, h, "/all")
	hub.wait()
	_, body := obsGet(t, h, "/all?days=7&project=www&theme=dark&machine=foreign&harness=foreign")
	nav := shellSection(t, body, `<nav class="screens" aria-label="Primary">`, `</nav>`)
	if strings.Count(nav, "<a ") != 1 || !strings.Contains(nav, ">Home</a>") {
		t.Errorf("fleet has no writable destinations: %s", nav)
	}
	if !strings.Contains(body, "Choose a factory for Work, Insights and Settings.") {
		t.Error("fleet needs a way into factory tools")
	}
	if !strings.Contains(body, `href="`+peer.URL+`/?days=7&amp;project=www&amp;theme=dark"`) {
		t.Error("standalone hub lost reading context to the known project")
	}
	if strings.Contains(body, `<details class="machine-status">`) {
		t.Error("standalone hub must not show local machine telemetry")
	}
	p := &obsPage{HasHub: true, Days: 7, Theme: "dark", PFilter: "www", F: ObsFilter{Machine: "foreign", Harness: "foreign"}}
	if got := p.AllFactoriesQ(); got != "/all?days=7&project=www&theme=dark" {
		t.Errorf("local fleet link: %s", got)
	}
	p.HasHub = false
	p.HubURL = "https://hub.example/all"
	if got := p.AllFactoriesQ(); got != "https://hub.example/all?days=7&project=www&theme=dark" {
		t.Errorf("external fleet link: %s", got)
	}
}

func TestFleetReturnToLocalFactoryRetainsOnlyKnownProject(t *testing.T) {
	r, _ := summaryRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	h.(*obsServer).hub = NewHub(nil)
	_, tasks := obsGet(t, h, "/tasks?project=www&days=30&theme=dark")
	if !strings.Contains(tasks, `href="/all?days=30&amp;project=www&amp;theme=dark"`) {
		t.Fatal("Tasks must retain reading context into fleet")
	}
	for _, project := range []string{"www", "foreign-project"} {
		_, fleet := obsGet(t, h, "/all?project="+project+"&days=30&theme=dark")
		want := "/?days=30&amp;theme=dark"
		if project == "www" {
			want = "/?days=30&amp;project=www&amp;theme=dark"
		}
		if !strings.Contains(fleet, `<a class="fac" href="`+want+`">`) {
			t.Errorf("fleet to local factory lost or invented project %q", project)
		}
	}
	// On an ordinary factory page the factory root still means all projects.
	if !strings.Contains(tasks, `<a class="fac" href="/tasks?days=30&amp;theme=dark">`) {
		t.Fatal("local factory root must clear project on a scoped factory page")
	}
}
