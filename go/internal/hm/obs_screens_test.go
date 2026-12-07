package hm

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// shotServer serves a page handler to the headless browser. Signed in, it sends the session and form cookies a
// browser holds after `hivemill console login`. A path under /__shot/ is a page captured earlier from a POST (a
// confirm step), which a --screenshot run cannot send itself.
type shotServer struct {
	h       http.Handler
	sess    string
	confirm map[string]string
}

func (s *shotServer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if body, ok := s.confirm[req.URL.Path]; ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
		return
	}
	if s.sess != "" {
		req.AddCookie(&http.Cookie{Name: consoleCookie, Value: s.sess})
		req.AddCookie(&http.Cookie{Name: consoleFormCookie, Value: csrfToken(s.sess)})
	}
	s.h.ServeHTTP(w, req)
}

// shotDemo is the demo factory behind the screenshots: the two machines' event logs of testdata/obs_fixture, a
// project with four goals and twelve tasks, a run held on a T3 hard limit with its question, a planner question
// with options, a release question and a usage reading. Every name is made up.
func shotDemo(t *testing.T) *consoleRig {
	t.Helper()
	h, r := obsFixture(t)
	s := r.Store.(*SQLite)
	ago := func(d time.Duration) string { return time.Now().UTC().Add(-d).Format(time.RFC3339) }
	c := ago(72 * time.Hour)
	tallyExec(t, s, `ALTER TABLE goals ADD COLUMN intent TEXT`) // the test schema predates it
	tallyExec(t, s, `INSERT OR IGNORE INTO projects(id,name,created) VALUES('demo-app','demo-app',?)`, c)
	for _, g := range [][6]string{
		{"G-001", "Onboarding checklist", "New users finish setup without help.", "1. Every step has a check\n2. The checklist survives a reload", "done", "1"},
		{"G-002", "Faster search", "Search answers in under 200 ms for a project of 10k items.\n\nThe index is rebuilt in the background, never on a request.",
			"1. p95 search latency under 200 ms\n2. The index rebuilds in the background\n3. The docs explain the index", "active", "1"},
		{"G-003", "Export to CSV", "People take their data with them.", "1. Every table exports\n2. Exports stream", "active", "2"},
		{"G-004", "Dark mode for the editor", "", "", "proposed", "3"},
	} {
		tallyExec(t, s, `INSERT OR REPLACE INTO goals(id,project_id,title,intent,success_criteria,status,priority,created,updated) VALUES(?,?,?,?,?,?,?,?,?)`,
			g[0], "demo-app", g[1], g[2], g[3], g[4], g[5], c, c)
	}
	for _, x := range [][4]string{
		{"T-101", "G-001", "[SC1] Checklist steps", "done"}, {"T-102", "G-001", "[SC2] Keep progress", "done"},
		{"T-103", "G-002", "[SC1] Search index", "done"}, {"T-104", "G-002", "[SC1] Query cache", "done"},
		{"T-105", "G-001", "Step copy", "done"}, {"T-106", "G-002", "Search box", "done"},
		{"T-107", "G-002", "[SC2] Background rebuild", "in_progress"}, {"T-108", "G-002", "Ranking by recency", "in_review"},
		{"T-109", "G-003", "[SC1] CSV writer", "in_review"}, {"T-110", "G-003", "[SC2] Streaming export", "cancelled"},
		{"T-111", "G-002", "[SC3] Index docs", "todo"}, {"T-112", "G-003", "Export button", "blocked"},
	} {
		tallyExec(t, s, `INSERT OR REPLACE INTO tasks(id,goal_id,title,spec,status,created,updated) VALUES(?,?,?,?,?,?,?)`, x[0], x[1], x[2], "s", x[3], c, c)
	}
	head := strings.Repeat("4d2c", 10)
	run := &Run{Task: "T-108", Goal: "G-002", Project: "demo-app", State: Held, Round: 1, Head: head, JudgeHead: head,
		PRURL: "https://github.com/demo-org/demo-app/pull/58", MergeHold: "T3 hard limits: guard path", Dispatched: ago(9 * time.Hour), Ended: ago(3 * time.Hour)}
	putRuns(t, s, run)
	if err := s.Verdict(run.Task, run.PRURL, head, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	r.fileHeldAsk(s, run, run.MergeHold)
	for _, a := range []Ask{
		{Project: "demo-app", Goal: "G-002", Task: "T-107", Question: "Keep the old ranking as a fallback while the new index warms up? (a) keep it for a week (b) drop it now", AskedBy: "planner"},
		{Project: "demo-app", Question: "Build 41 passed beta testing. Submit it for public release? Answer release build 41 to release it.", AskedBy: "planner"},
	} {
		if _, _, err := s.AddAsk(a); err != nil {
			t.Fatal(err)
		}
	}
	spendWrite(t, filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json"),
		map[string]any{"five_hour_pct": 38, "seven_day_pct": 61, "updated_at": time.Now().Unix()})
	return &consoleRig{t: t, r: r, sq: s, h: h}
}

// homeForm is the hidden fields of the Home form that posts to action and carries key=value, as a signed-in browser
// sends them (the T3 approval, for one, binds the hold it shows: hold_ask, head and round).
func homeForm(t *testing.T, c *consoleRig, sess, action, key, value string) url.Values {
	t.Helper()
	page := homeGet(c, "/", &http.Cookie{Name: consoleFormCookie, Value: csrfToken(sess)}).Body.String()
	input := regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	for _, m := range regexp.MustCompile(`(?s)<form method="post" action="`+regexp.QuoteMeta(action)+`"[^>]*>(.*?)</form>`).FindAllStringSubmatch(page, -1) {
		f := url.Values{}
		for _, in := range input.FindAllStringSubmatch(m[1], -1) {
			f.Set(in[1], html.UnescapeString(in[2]))
		}
		if f.Get(key) == value {
			return f
		}
	}
	t.Fatalf("Home has no %s form with %s=%s", action, key, value)
	return nil
}

// confirmPage is the page a signed-in POST answers with when the action needs a second step.
func confirmPage(t *testing.T, c *consoleRig, target string, form url.Values, sess, theme string) string {
	t.Helper()
	form.Set("csrf", csrfToken(sess))
	w := c.do("POST", target, form, sess, map[string]string{"Origin": consoleOrigin, "Cookie": obsThemeCookie + "=" + theme})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="confirm" value="yes"`) {
		t.Fatalf("POST %s: %d, want a confirm page", target, w.Code)
	}
	return w.Body.String()
}

// TestObsConsoleScreens re-shoots docs/images/obs-v2 from demo fixtures when OBS_SHOTS names that directory and
// CHROME a chrome-headless-shell: light and dark at 1440px, phone at 390px, signed in where the console allows
// writes, plus the signed-out and confirm-step views. The Machines page's own shots come from
// TestObsMachinesV2Screens. Demo data only.
func TestObsConsoleScreens(t *testing.T) {
	dir, chrome := os.Getenv("OBS_SHOTS"), os.Getenv("CHROME")
	if dir == "" || chrome == "" {
		t.Skip("OBS_SHOTS and CHROME are not set")
	}
	demo := shotDemo(t)
	sess := demo.login()
	var heldAsk, releaseAsk int64
	asks, err := demo.sq.Asks("open")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range asks {
		switch {
		case strings.HasPrefix(a.Ref, "held:T-108"):
			heldAsk = a.ID
		case strings.Contains(a.Question, "release build 41"):
			releaseAsk = a.ID
		}
	}
	if heldAsk == 0 || releaseAsk == 0 {
		t.Fatalf("demo asks: %+v", asks)
	}
	confirm := map[string]string{
		"/__shot/confirm-t3-light":      confirmPage(t, demo, "/act/approve", homeForm(t, demo, sess, "/act/approve", "task", "T-108"), sess, "light"),
		"/__shot/confirm-release-dark":  confirmPage(t, demo, "/act/answer", withAnswer(homeForm(t, demo, sess, "/act/answer", "id", strconv.FormatInt(releaseAsk, 10)), "go ahead"), sess, "dark"),
		"/__shot/confirm-agents-light":  confirmPage(t, demo, "/settings/agents", url.Values{"role": {"task"}, "model": {"claude-opus-5-5"}, "effort": {Defaults["effort"]}}, sess, "light"),
		"/__shot/confirm-agents-dark":   confirmPage(t, demo, "/settings/agents", url.Values{"role": {"task"}, "model": {"claude-opus-5-5"}, "effort": {Defaults["effort"]}}, sess, "dark"),
		"/__shot/confirm-agents-phone":  confirmPage(t, demo, "/settings/agents", url.Values{"role": {"task"}, "model": {"claude-opus-5-5"}, "effort": {Defaults["effort"]}}, sess, "light"),
		"/__shot/confirm-release-phone": confirmPage(t, demo, "/act/answer", withAnswer(homeForm(t, demo, sess, "/act/answer", "id", strconv.FormatInt(releaseAsk, 10)), "go ahead"), sess, "dark"),
	}
	machines, ms := machinesV2Fixture(t)
	mrig := &consoleRig{t: t, r: machines.r, sq: ms, h: machines}
	servers := map[string]*httptest.Server{
		"in":       httptest.NewServer(&shotServer{h: demo.h, sess: sess, confirm: confirm}),
		"out":      httptest.NewServer(&shotServer{h: demo.h}),
		"machines": httptest.NewServer(&shotServer{h: machines, sess: mrig.login()}),
	}
	for _, s := range servers {
		defer s.Close()
	}
	type shot struct{ name, srv, path string }
	pages := []shot{
		{"home", "in", "/"}, {"now", "out", "/"}, {"board", "in", "/board"}, {"tasks", "in", "/tasks"}, {"goals", "in", "/goals"},
		{"goal", "in", "/goal?g=G-002"}, {"task", "in", "/task?k=T-101"}, {"spend", "in", "/spend"}, {"flow", "in", "/flow"},
		{"quality", "in", "/quality"}, {"changelog", "in", "/changelog"}, {"limits", "in", "/limits"},
		{"settings-agents", "in", "/settings/agents"}, {"settings-review", "in", "/settings/review"},
		{"settings-guardrails", "in", "/settings/guardrails"}, {"settings-keys", "in", "/settings/keys"},
		{"settings-notifications", "in", "/settings/notifications"}, {"settings-skills", "in", "/settings/skills"},
		{"settings-mcp", "in", "/settings/mcp"}, {"settings-machines-solo", "in", "/settings/machines"},
		{"settings-machines", "machines", "/settings/machines"}, {"machines", "machines", "/machines"},
	}
	snap := func(file, srv, path, theme, size string) {
		t.Helper()
		u := servers[srv].URL + path
		if !strings.HasPrefix(path, "/__shot/") {
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}
			u += sep + "theme=" + theme
		}
		out := filepath.Join(dir, file+".png")
		cmd := exec.Command(chrome, "--headless", "--no-sandbox", "--hide-scrollbars", "--window-size="+size, "--screenshot="+out, u)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", out, err, b)
		}
	}
	for _, p := range pages {
		if p.name != "machines" { // TestObsMachinesV2Screens owns machines-{light,dark,phone}
			snap(p.name+"-light-desktop", p.srv, p.path, "light", "1440,2000")
			snap(p.name+"-dark-desktop", p.srv, p.path, "dark", "1440,2000")
			snap(p.name+"-light-phone", p.srv, p.path, "light", "390,1600")
		}
		snap(p.name+"-dark-phone", p.srv, p.path, "dark", "390,1600")
	}
	snap("home-signed-out-light", "out", "/", "light", "1440,2000")
	snap("settings-agents-signed-out-light", "out", "/settings/agents", "light", "1440,2000")
	for name, size := range map[string]string{"confirm-t3-light": "1440,1000", "confirm-release-dark": "1440,1000",
		"confirm-agents-light": "1440,1000", "confirm-agents-dark": "1440,1000", "confirm-agents-phone": "390,1000", "confirm-release-phone": "390,1000"} {
		file := "home-" + name
		if strings.HasPrefix(name, "confirm-agents") {
			file = "settings-agents-" + strings.TrimPrefix(name, "confirm-agents-") + "-confirm"
		}
		snap(file, "in", "/__shot/"+name, "", size)
	}
	fmt.Println("obs screens written to", dir)
}

func withAnswer(f url.Values, answer string) url.Values {
	f.Set("answer", answer)
	return f
}

// TestObsScreenScriptsParse checks that both screenshot scripts are valid shell, without running them.
func TestObsScreenScriptsParse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not on PATH")
	}
	for _, name := range []string{"obs_screens.sh", "obs_work_screens.sh"} {
		path := filepath.Join("..", "..", "..", "ci", name)
		if out, err := exec.Command(bash, "-n", path).CombinedOutput(); err != nil {
			t.Errorf("bash -n %s: %v\n%s", name, err, out)
		}
	}
}
