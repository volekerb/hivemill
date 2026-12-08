package hm

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// shellSection is the rail from one heading to the next block.
func shellSection(t *testing.T, body, from, to string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, from)
	if !ok {
		t.Fatalf("no %q in the page:\n%s", from, body)
	}
	rest, _, _ = strings.Cut(rest, to)
	return rest
}

func TestObsShellRailProjectsMachinesAndWaits(t *testing.T) {
	oldMem := MemAvailableMB
	MemAvailableMB = func() int { return 10240 } // 10.0 GB must not match the absent-reading assertion.
	t.Cleanup(func() { MemAvailableMB = oldMem })
	r, _ := summaryRunner(t) // project www: four open runs, one of them held, and one open question
	writeEvents(t, r.Log.Path, ev(time.Now().UTC().Add(-time.Minute).Format(time.RFC3339), "task.dispatched", "T-9", "G-2", "docs", "", "", nil))
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	// This case expects absent readings, not the host's valid zero swap usage.
	railReadings(t, h, 10240, -1, Load{}, -1, "")
	_, body := obsGet(t, h, "/machines")
	tree := shellSection(t, body, `<nav aria-label="Factories and projects">`, "</nav>")
	waits := `<i class="dot"></i><span class="vh">Waits for you: </span>`
	for _, want := range []string{
		`<a class="fac" href="/machines">` + waits + `Workshop<span class="n">5 open</span></a>`,
		`<a class="prj" href="/board?project=www">` + waits + `www<span class="n">4</span></a>`,
		`<a class="prj" href="/board?project=docs"><i class="nodot"></i>docs<span class="n">1</span></a>`,
		`<p class="legend"><i class="dot"></i>something waits for you</p>`,
	} {
		if !strings.Contains(tree, want) {
			t.Errorf("the rail's tree lacks %s\n%s", want, tree)
		}
	}
	mach := shellSection(t, body, `<section class="mach"`, "</section>")
	if !regexp.MustCompile(`Machines<span class="n">(\d+) of (\d+) sessions?</span></p>\s*<progress max="(\d+)" value="(\d+)" aria-label="Sessions running on all machines"></progress>\s*<div class="mc">\s*<p><b>Bench 1</b><span>(\d+) running</span></p>`).MatchString(mach) {
		t.Errorf("the machines block: the factory's sessions of the cap once with a meter, then what runs on the machine:\n%s", mach)
	}
	if strings.Count(mach, "session") != 1 || strings.Contains(mach, "unknown") || strings.Contains(mach, `<dd>0.0 GB</dd>`) {
		t.Errorf("the cap is said once, and a reading that was not taken is left out:\n%s", mach)
	}
	if !strings.Contains(body, `<a class="you" href="/"><i class="dot"></i>2 things wait for you</a>`) {
		t.Errorf("the top bar links what waits for the owner to the first screen:\n%s", shellSection(t, body, `<header class="top">`, "</header>"))
	}
	// nothing waits: no dot, no legend, no link in the bar
	quiet, _ := testRunner(t, "")
	hq, err := quiet.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	if _, body := obsGet(t, hq, "/"); strings.Contains(body, `class="dot"`) || strings.Contains(body, `class="you"`) || !strings.Contains(body, `This factory<span class="n">0 open</span>`) {
		t.Errorf("a quiet factory has no dot and no count in the bar:\n%s", body)
	}
}

func TestObsShellTopBarOnAFilteredPage(t *testing.T) {
	r, _ := summaryRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	code, body := obsGet(t, h, "/spend?project=www&days=7&theme=dark&by=task")
	if code != 200 {
		t.Fatalf("/spend: %d", code)
	}
	for _, want := range []string{
		`<html lang="en" data-theme="dark">`,
		`<nav aria-label="Breadcrumb"><a href="/?theme=dark">Workshop</a><span class="sl">/</span><span>www</span><span class="sl">/</span></nav>`,
		`<h1>Spend &amp; tokens</h1>`, // v2: Spend became Spend & tokens (docs/design/obs-ui.md, sidebar)
		`<details class="filters"><summary>Filters <span class="n on">Last 7 days</span></summary>`,
		`<form method="get" action="/spend">`,
		`<input type="hidden" name="by" value="task">`,
		`<input type="hidden" name="theme" value="dark">`,
		`<input type="hidden" name="project" value="www">`,
		`<a href="/spend?by=task&amp;days=7&amp;project=www&amp;theme=dark" aria-current="true">Last 7 days</a>`,
		`<a href="/spend?by=task&amp;days=7&amp;project=www&amp;theme=light">light</a>`,
		`<a class="fac" href="/spend?by=task&amp;days=7&amp;theme=dark">`,
		`<a class="prj" href="/spend?by=task&amp;days=7&amp;project=www&amp;theme=dark" aria-current="true">`,
		`<a href="/tasks?days=7&amp;project=www&amp;theme=dark">Work</a>`,
		`<a href="/spend?days=7&amp;project=www&amp;theme=dark" class="on" aria-current="page">Spend &amp; tokens</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the filtered page lacks %s", want)
		}
	}
	// a page with no project filter of its own sends a project to the board, and its trail names the way down
	_, task := obsGet(t, h, "/task?k=box-a%2FT-4")
	for _, want := range []string{`<a class="prj" href="/board?project=www">`, `<a href="/project?p=www">www</a><span class="sl">/</span><a href="/goal?g=G-1&amp;p=www">G-1</a><span class="sl">/</span></nav>`, `<h1>Task T-4</h1>`} {
		if !strings.Contains(task, want) {
			t.Errorf("the task page lacks %s", want)
		}
	}
	if _, all := obsGet(t, h, "/board"); !strings.Contains(all, `<span class="muted">all projects</span><span class="sl">/</span></nav>`) {
		t.Error("an unfiltered board says all projects in its trail")
	}
}

func TestObsShellRailListsTheHubsOtherFactories(t *testing.T) {
	r, s := summaryRunner(t)
	peer := peerServer(t, "Pilot", nil, nil)
	_ = s.SetCfg("obs_peers", peer.URL)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	hub := h.(*obsServer).hub
	hub.quiet = true // the rail starts no ask in this test
	if _, body := obsGet(t, h, "/"); !strings.Contains(body, `<a class="fac" href="`+peer.URL+`/?theme=auto"><i class="nodot"></i>Factory 2<span class="n">no answer</span></a>`) {
		t.Errorf("a peer that was never asked is listed without numbers, and the page did not wait for it:\n%s", shellSection(t, body, `<nav aria-label="Factories and projects">`, "</nav>"))
	}
	_, _ = obsGet(t, h, "/all") // the hub page asks the peers, in the background
	hub.wait()
	_, body := obsGet(t, h, "/")
	want := `<a class="fac" href="` + peer.URL + `/?theme=auto"><i class="dot"></i><span class="vh">Waits for you: </span>Pilot<span class="n">3 open</span></a>`
	if !strings.Contains(body, want) || !strings.Contains(body, `>All factories</a>`) {
		t.Errorf("the rail links the other factory's own dashboard:\n%s", shellSection(t, body, `<nav aria-label="Factories and projects">`, "</nav>"))
	}
	// a hub with no factory behind it lists the factories and no factory screen
	aloneHub := NewHub([]string{peer.URL})
	alone, err := HubHandler(aloneHub, false)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = obsGet(t, alone, "/all") // asks in the background
	aloneHub.wait()
	_, body = obsGet(t, alone, "/all")
	if !strings.Contains(body, want) || strings.Contains(body, ">Board</a>") || strings.Contains(body, `class="you"`) || !strings.Contains(body, "Choose a factory for Work, Insights and Settings.") {
		t.Errorf("the hub's own rail:\n%s", shellSection(t, body, `<aside class="side">`, "</aside>"))
	}
}

// The theme a reader picks is kept in a cookie, so it holds on the next visit without ?theme=; auto clears it.
func TestObsShellThemeCookie(t *testing.T) {
	t.Parallel()
	h := obsFixtureHandler(t)
	get := func(path string, cookie *http.Cookie) (*httptest.ResponseRecorder, string) {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "127.0.0.1:7461"
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w, w.Body.String()
	}
	w, body := get("/spend?theme=dark", nil)
	set := w.Result().Cookies()
	if len(set) != 1 || set[0].Name != obsThemeCookie || set[0].Value != "dark" || set[0].MaxAge <= 0 || !set[0].HttpOnly ||
		!strings.Contains(body, `data-current="dark"`) {
		t.Fatalf("?theme=dark saves the choice: %v", set)
	}
	if _, body := get("/flow", set[0]); !strings.Contains(body, `<html lang="en" data-theme="dark">`) || !strings.Contains(body, `data-current="dark"`) {
		t.Error("a saved theme applies to a page without ?theme=")
	}
	w, body = get("/?theme=auto", set[0])
	if c := w.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 || strings.Contains(body, "data-theme") || !strings.Contains(body, `data-current="auto"`) {
		t.Errorf("?theme=auto clears the cookie and follows the system: %v", c)
	}
	if _, body := get("/", &http.Cookie{Name: obsThemeCookie, Value: "neon"}); strings.Contains(body, "data-theme") {
		t.Error("an unknown saved value is ignored")
	}
}
