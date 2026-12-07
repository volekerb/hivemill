package hm

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// obsErrorMarks are what a page that did not load or render carries: the shell's load-error section (loadFail) and
// renderObs's line after a template that failed half way, which still answers 200.
var obsErrorMarks = []string{`class="loaderr"`, "<p>render: "}

// obsNotOK are the routes whose GET is not a 200: redirects, a sign-in link without its token, and the POST-only
// actions, which a GET does not find.
var obsNotOK = map[string]int{
	"/settings":                http.StatusSeeOther,
	"/settings/":               http.StatusSeeOther,
	"/settings/login":          http.StatusForbidden,
	"/settings/theme":          http.StatusNotFound,
	"/settings/logout":         http.StatusNotFound,
	"/settings/agents/session": http.StatusNotFound,
	"/act/answer":              http.StatusNotFound,
	"/act/approve":             http.StatusNotFound,
	"/act/hold":                http.StatusNotFound,
}

// smokeHome is the demo factory of the screenshots (goals, tasks, asks, a held run on two machines) with a failed run
// added and a peer factory, so the All factories routes exist.
func smokeHome(t *testing.T) *consoleRig {
	t.Helper()
	c := shotDemo(t)
	now := time.Now().UTC()
	ts := now.Add(-2 * time.Hour).Format(time.RFC3339)
	putRuns(t, c.sq, &Run{Task: "T-112", Goal: "G-003", Project: "demo-app", State: Failed, Round: 1, Dispatched: ts, Ended: ts})
	writeEvents(t, c.r.Log.Path,
		ev(ts, "task.dispatched", "T-112", "G-003", "demo-app", "", "", nil),
		ev(ts, "session.started", "T-112", "G-003", "demo-app", "s-t-112-build", "task", nil),
		ev(ts, "task.failed", "T-112", "G-003", "demo-app", "", "", map[string]any{"reason": "gate"}),
		// the demo's held run is a DB row: these put its task on the pages too
		ev(ts, "task.dispatched", "T-108", "G-002", "demo-app", "", "", nil),
		ev(ts, "run.held", "T-108", "G-002", "demo-app", "", "", map[string]any{"why": "T3 hard limits: guard path"}))
	peer := httptest.NewServer(c.h)
	t.Cleanup(peer.Close)
	if err := c.r.Store.SetCfg("obs_peers", peer.URL); err != nil {
		t.Fatal(err)
	}
	h, err := c.r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	c.h = h
	// wait for the background reads, so every run renders the same branches: priced sessions and an answered peer
	s := h.(*obsServer)
	s.warmUsages()
	waitUsageRefresh(t, s)
	obsGet(t, h, "/all")
	s.hub.wait()
	return c
}

func TestObsEveryRouteServes(t *testing.T) {
	t.Parallel()
	c := smokeHome(t)
	sess := c.login()
	srv := httptest.NewServer(c.h)
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	o, _, err := c.h.(*obsServer).load(ObsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	// the routes that show one thing are asked for every thing the seeded factory has
	queries := map[string][]string{}
	add := func(key, val string, routes ...string) {
		for _, r := range routes {
			queries[r] = append(queries[r], url.Values{key: {val}}.Encode())
		}
	}
	projects, goals, failed, held := map[string]bool{}, map[string]bool{}, false, false
	for key, task := range o.Tasks {
		add("k", key, "/task", "/api/obs/task", "/api/obs/v1/task")
		add("t", key, "/board")
		projects[or(task.Project, NoProject)] = true
		if task.Goal != "" {
			goals[task.Goal] = true
		}
		failed = failed || task.Task == "T-112"
		held = held || task.Task == "T-108"
	}
	for id := range o.Sessions {
		add("s", id, "/session")
	}
	rows, err := c.sq.Goals("")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range rows {
		goals[g.ID] = true
	}
	for p := range projects {
		add("p", p, "/project")
		add("project", p, "/", "/board", "/tasks", "/goals", "/spend", "/flow")
	}
	for g := range goals {
		add("g", g, "/goal")
	}
	for _, tab := range []string{"needs", "look", "activity", "results"} {
		add("tab", tab, "/")
	}
	for _, by := range SpendGroups {
		add("by", by, "/spend", "/api/obs/spend")
	}
	add("q", "model", "/settings/search")
	if !failed || !held || len(o.Sessions) == 0 || len(goals) == 0 {
		t.Fatalf("the seed is thin: failed %v held %v sessions %d goals %d", failed, held, len(o.Sessions), len(goals))
	}

	get := func(target, session string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if session != "" {
			req.AddCookie(&http.Cookie{Name: consoleCookie, Value: session})
			req.AddCookie(&http.Cookie{Name: consoleFormCookie, Value: csrfToken(session)})
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		return res.StatusCode, string(body)
	}
	for _, route := range obsRoutes() {
		want := obsNotOK[route]
		if want == 0 {
			want = http.StatusOK
		}
		var targets []string
		for _, q := range queries[route] {
			targets = append(targets, route+"?"+q)
		}
		switch route {
		case "/task", "/api/obs/task", "/api/obs/v1/task", "/session", "/project", "/goal": // nothing to show without a query
		default:
			targets = append(targets, route)
		}
		if len(targets) == 0 {
			t.Errorf("%s: nothing seeded to ask for", route)
		}
		for _, session := range []string{"", sess} {
			for _, target := range targets {
				code, body := get(target, session)
				if code != want {
					t.Errorf("GET %s (signed in %v): %d, want %d\n%.300s", target, session != "", code, want, body)
				}
				// an encoding that failed leaves a 200 with no JSON
				if code == http.StatusOK && strings.HasPrefix(route, "/api/") && !json.Valid([]byte(body)) {
					t.Errorf("GET %s (signed in %v): not JSON: %.300s", target, session != "", body)
				}
				for _, mark := range obsErrorMarks {
					if i := strings.Index(body, mark); i >= 0 {
						t.Errorf("GET %s (signed in %v): error page: %.300s", target, session != "", body[i:])
					}
				}
			}
		}
	}

	// a fresh sign-in link redirects to the settings
	tok, err := ConsoleLogin(c.r.Env, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code, body := get("/settings/login?t="+url.QueryEscape(tok), ""); code != http.StatusSeeOther {
		t.Errorf("sign-in link: %d, want 303\n%.300s", code, body)
	}

	// the load-error mark is the one a broken page really carries
	broken, err := brokenLogRunner(t).ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	if _, body := obsGet(t, broken, "/"); !strings.Contains(body, obsErrorMarks[0]) {
		t.Errorf("the error page lacks %q", obsErrorMarks[0])
	}
}

// isPathExpr reports whether e is the request path as the obs handlers hold it: req.URL.Path, path or p.path.
func isPathExpr(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "path"
	case *ast.SelectorExpr:
		if x.Sel.Name == "path" {
			return true
		}
		u, ok := x.X.(*ast.SelectorExpr)
		return ok && x.Sel.Name == "Path" && u.Sel.Name == "URL"
	}
	return false
}

// obsPrefixes are the path prefixes the handlers test. A route family under a new one needs its entries in obsRoutes.
var obsPrefixes = map[string]bool{"/api/": true, "/act/": true, "/settings/": true, "/assets/obs/fonts/": true}

// TestObsRouteListComplete reads the obs handlers' source: every path they match (a case of a switch on the request
// path, or a comparison with it) is in obsRoutes, every listed route but the fonts is matched somewhere, and no handler
// tests a new prefix of the path.
func TestObsRouteListComplete(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("obs*.go")
	if err != nil {
		t.Fatal(err)
	}
	matched := map[string]string{} // path -> where
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		take := func(e ast.Expr) {
			lit, ok := e.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return
			}
			if s, err := strconv.Unquote(lit.Value); err == nil && strings.HasPrefix(s, "/") {
				matched[s] = fset.Position(lit.Pos()).String()
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				fn, ok := x.Fun.(*ast.SelectorExpr)
				if ok && (fn.Sel.Name == "HasPrefix" || fn.Sel.Name == "CutPrefix") && isPathExpr(x.Args[0]) {
					lit, ok := x.Args[1].(*ast.BasicLit)
					if !ok || !obsPrefixes[strings.Trim(lit.Value, `"`)] {
						t.Errorf("%s: a new path prefix: list its routes in obsRoutes, then add it to obsPrefixes", fset.Position(x.Pos()))
					}
				}
			case *ast.SwitchStmt:
				if x.Tag != nil && isPathExpr(x.Tag) {
					for _, c := range x.Body.List {
						for _, e := range c.(*ast.CaseClause).List {
							take(e)
						}
					}
				}
			case *ast.BinaryExpr:
				if x.Op == token.EQL || x.Op == token.NEQ {
					if isPathExpr(x.X) {
						take(x.Y)
					}
					if isPathExpr(x.Y) {
						take(x.X)
					}
				}
			}
			return true
		})
	}
	listed := map[string]bool{}
	for _, r := range obsRoutes() {
		listed[r] = true
		if matched[r] == "" && !strings.HasPrefix(r, "/assets/obs/fonts/") {
			t.Errorf("obsRoutes lists %s, which no handler matches", r)
		}
	}
	for path, where := range matched {
		if !listed[path] {
			t.Errorf("%s: route %s is not in obsRoutes", where, path)
		}
	}
}
