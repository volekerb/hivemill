package hm

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// consoleChanges returns the console.change events, oldest first.
func (c *consoleRig) changes() []map[string]any {
	c.t.Helper()
	evs, _ := c.r.Log.Read()
	var out []map[string]any
	for _, e := range evs {
		if e.Event == "console.change" {
			out = append(out, e.Data)
		}
	}
	return out
}

// flashOf is the settings flash a POST set, sent back on the next GET.
func flashOf(w *http.Response) *http.Cookie {
	for _, ck := range w.Cookies() {
		if ck.Name == setFlashCookie && ck.MaxAge > 0 {
			return ck
		}
	}
	return nil
}

func TestSettingsAgentsReviewSignedOutReadOnly(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	for path, nav := range map[string]string{
		"/settings/agents": `<a href="/settings/agents" aria-current="true">Agents</a>`,
		"/settings/review": `<a href="/settings/review" aria-current="true">Review bot</a>`,
	} {
		w := c.do("GET", path, nil, "", nil)
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		for _, bad := range []string{`method="post" action="/settings/agents"`, `method="post" action="/settings/review"`,
			`action="/settings/agents/session"`, "<select", "<input id=", "<script", `style=`, "fable"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s signed out has %q", path, bad)
			}
		}
		if !strings.Contains(body, "Read-only without sign-in") || !strings.Contains(body, nav) || strings.Count(body, `aria-current="page"`) != 1 {
			t.Errorf("%s: no sign-in line, or aria-current not exactly once on its nav entry", path)
		}
	}
	body := c.do("GET", "/settings/agents", nil, "", nil).Body.String()
	for _, want := range []string{`id="agent-boss"`, `id="agent-planner"`, `id="agent-task"`, `id="agent-task-judge"`,
		"<code>roles/hivemill/planner.md</code>", "<code>roles/hivemill/task-judge.json.in</code>", "# Role: task judge",
		"allowed,", "denied", "Stop the boss"} {
		if want == "Stop the boss" {
			if strings.Contains(body, want) {
				t.Error("signed out shows a stop button")
			}
			continue
		}
		if !strings.Contains(body, want) {
			t.Errorf("agents page lacks %q", want)
		}
	}
	rv := c.do("GET", "/settings/review", nil, "", nil).Body.String()
	for _, want := range []string{"Judge rejections", "Red CI rounds", "Gate blocks per round", "Merge T3 on a judge MERGE",
		"Revert a merge that turns main red", "Who merges each tier", "<code>roles/hivemill/task-judge.md</code>",
		"built-in ci/tier_rules.json", "hivemill config merge_train"} {
		if !strings.Contains(rv, want) {
			t.Errorf("review page lacks %q", want)
		}
	}
}

func TestSettingsSourceBadges(t *testing.T) {
	c := newConsoleRig(t)
	if err := c.r.Store.SetCfg("planner_model", "claude-sonnet-5-5"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.r.Env.Home, "roles", "hivemill")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "boss.md"), []byte("# zz-test boss prompt\nline two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := c.do("GET", "/settings/agents", nil, "", nil).Body.String()
	sec := func(id string) string {
		i := strings.Index(body, `id="agent-`+id+`"`)
		if i < 0 {
			t.Fatalf("no section %s", id)
		}
		rest := body[i:]
		if j := strings.Index(rest[1:], "<section"); j > 0 {
			rest = rest[:j]
		}
		return rest
	}
	planner, boss := sec("planner"), sec("boss")
	if !strings.Contains(planner, `<code>claude-sonnet-5-5</code></span><span class="src set" title="Where this value comes from">config</span>`) {
		t.Error("a configured model has no config badge")
	}
	if !strings.Contains(planner, `<code>medium</code></span><span class="src" title="Where this value comes from">default</span>`) {
		t.Error("a default effort has no default badge")
	}
	if !strings.Contains(boss, `<code>roles/hivemill/boss.md</code><span class="src set" title="Where this value comes from">project file</span>`) ||
		!strings.Contains(boss, "zz-test boss prompt") {
		t.Error("the home's boss.md has no project file badge or preview")
	}
	if !strings.Contains(planner, `<code>roles/hivemill/planner.md</code><span class="src" title="Where this value comes from">default</span>`) {
		t.Error("the built-in planner prompt has no default badge")
	}
	if n := strings.Count(c.do("GET", "/settings/review", nil, "", nil).Body.String(), `class="src`); n < 15 {
		t.Errorf("review page has %d source badges, want one per row", n)
	}
}

func TestSettingsAgentModelNeedsConfirm(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	page := c.do("GET", "/settings/agents", nil, sess, nil).Body.String()
	if !strings.Contains(page, `<select id="f-model" name="model"`) || strings.Contains(strings.ToLower(page), "fable") {
		t.Fatal("signed in: no model select, or a Fable model is offered")
	}
	form := url.Values{"csrf": {csrfToken(sess)}, "role": {"task"}, "model": {"claude-opus-5-5"}, "effort": {Defaults["effort"]}}
	w := c.post("/settings/agents", form, sess)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Change 1 agent setting?") || !strings.Contains(w.Body.String(), "<code>claude-sonnet-5-5</code></td><td><code>claude-opus-5-5</code>") {
		t.Fatalf("first POST: %d, want the confirm page restating old -> new", w.Code)
	}
	if c.r.Store.Cfg("model") != Defaults["model"] || len(c.changes()) != 0 {
		t.Fatal("the confirm page saved the change")
	}
	form.Set("confirm", "yes")
	w = c.post("/settings/agents", form, sess)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/agents#agent-task" {
		t.Fatalf("confirmed: %d %q", w.Code, w.Header().Get("Location"))
	}
	if got := c.r.Store.Cfg("model"); got != "claude-opus-5-5" {
		t.Fatalf("model = %q", got)
	}
	ch := c.changes()
	if len(ch) != 1 || ch[0]["what"] != "model" || ch[0]["old"] != "claude-sonnet-5-5" || ch[0]["new"] != "claude-opus-5-5" || ch[0]["by"] != "owner-ui" {
		t.Fatalf("audit %v", ch)
	}
	ck := flashOf(w.Result())
	if ck == nil {
		t.Fatal("no flash cookie")
	}
	req := map[string]string{"Cookie": ck.Name + "=" + ck.Value}
	if b := c.do("GET", "/settings/agents", nil, sess, req).Body.String(); !strings.Contains(b, "Saved 1 change.") {
		t.Error("the flash is not shown")
	}
}

func TestSettingsAgentFableAndReservedRefused(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for _, k := range []string{"model", "risk_model", "planner_model", "boss_model"} {
		w := c.post("/settings/agents", url.Values{"csrf": {csrfToken(sess)}, k: {"claude-fable-5"}, "confirm": {"yes"}}, sess)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "never Fable") {
			t.Errorf("%s=fable: %d, want 422 never Fable", k, w.Code)
		}
		if strings.Contains(c.r.Store.Cfg(k), "fable") {
			t.Fatalf("%s took a Fable model", k)
		}
	}
	if w := c.post("/settings/agents", url.Values{"csrf": {csrfToken(sess)}, "boss_effort": {"turbo"}, "confirm": {"yes"}}, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown effort: %d, want 422", w.Code)
	}
	for _, k := range []string{"alert_cmd", "max_seven_day_pct", "t3_auto_merge", "max_concurrent"} {
		if w := c.post("/settings/agents", url.Values{"csrf": {csrfToken(sess)}, k: {"1"}, "confirm": {"yes"}}, sess); w.Code != http.StatusForbidden {
			t.Errorf("%s through the agents confirm: %d, want 403", k, w.Code)
		}
	}
	if n := len(c.changes()); n != 0 {
		t.Fatalf("%d console.change events for refused changes", n)
	}
}

func TestSettingsAgentSessionNeedsSessionAndToken(t *testing.T) {
	r, sq, f := plannerRunner(t, "")
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	c := &consoleRig{t: t, r: r, sq: sq, h: h}
	_ = sq.SetMeta("planner", "on")
	stop := url.Values{"who": {"planner"}, "op": {"stop"}}
	if w := c.post("/settings/agents/session", stop, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d, want 401", w.Code)
	}
	sess := c.login()
	if w := c.post("/settings/agents/session", stop, sess); w.Code != http.StatusForbidden {
		t.Errorf("no form token: %d, want 403", w.Code)
	}
	stop.Set("csrf", csrfToken(sess))
	if w := c.do("POST", "/settings/agents/session", stop, sess, map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusForbidden {
		t.Errorf("cross-origin: %d, want 403", w.Code)
	}
	if sq.Meta("planner") != "on" {
		t.Fatal("a refused POST stopped the planner")
	}
	if w := c.post("/settings/agents/session", stop, sess); w.Code != http.StatusSeeOther || sq.Meta("planner") != "off" {
		t.Fatalf("stop: %d, planner %q", w.Code, sq.Meta("planner"))
	}
	// A start shows the confirm page first, then goes through BossStart.
	start := url.Values{"csrf": {csrfToken(sess)}, "who": {"boss"}, "op": {"start"}}
	w := c.post("/settings/agents/session", start, sess)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Start the boss chat?") || sq.Meta("boss") == "on" {
		t.Fatalf("start without confirm: %d, boss %q", w.Code, sq.Meta("boss"))
	}
	f.terms = []Terminal{{Name: BossName, Agent: "claude-code", Status: "idle"}}
	start.Set("confirm", "yes")
	if w := c.post("/settings/agents/session", start, sess); w.Code != http.StatusSeeOther || sq.Meta("boss") != "on" {
		t.Fatalf("start: %d %s, boss %q", w.Code, w.Body.String(), sq.Meta("boss"))
	}
	ch := c.changes()
	if len(ch) != 2 || ch[0]["what"] != "planner session" || ch[0]["old"] != "on" || ch[0]["new"] != "off" ||
		ch[1]["what"] != "boss session" || ch[1]["new"] != "on" {
		t.Fatalf("audit %v", ch)
	}
}

func TestSettingsReviewTightenOnly(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	tok := csrfToken(sess)
	w := c.post("/settings/review", url.Values{"csrf": {tok}, "group": {"rounds"}, "judge_rounds_max": {"5"}, "ci_rounds_max": {"1"}}, sess)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "a guardrail only tightens here") {
		t.Fatalf("raise: %d, want 422 tighten-only", w.Code)
	}
	if c.r.Store.Cfg("judge_rounds_max") != Defaults["judge_rounds_max"] || c.r.Store.Cfg("ci_rounds_max") != Defaults["ci_rounds_max"] {
		t.Fatal("a refused form saved a value (all or nothing)")
	}
	if w := c.post("/settings/review", url.Values{"csrf": {tok}, "group": {"rounds"}, "risk_model": {"claude-opus-5-5"}}, sess); w.Code != http.StatusForbidden {
		t.Errorf("a reserved key in the rounds form: %d, want 403", w.Code)
	}
	w = c.post("/settings/review", url.Values{"csrf": {tok}, "group": {"rounds"}, "judge_rounds_max": {"1"}}, sess)
	if w.Code != http.StatusSeeOther || c.r.Store.Cfg("judge_rounds_max") != "1" {
		t.Fatalf("lower: %d", w.Code)
	}
	// t3_auto_merge: off through the confirm page; on is refused.
	off := url.Values{"csrf": {tok}, "group": {"merge"}, "t3_auto_merge": {"off"}}
	if w := c.post("/settings/review", off, sess); w.Code != 200 || !strings.Contains(w.Body.String(), "Turn T3 auto-merge off?") || c.r.Store.Cfg("t3_auto_merge") != "on" {
		t.Fatalf("t3 off without confirm: %d", w.Code)
	}
	off.Set("confirm", "yes")
	if w := c.post("/settings/review", off, sess); w.Code != http.StatusSeeOther || c.r.Store.Cfg("t3_auto_merge") != "off" {
		t.Fatalf("t3 off: %d", w.Code)
	}
	on := url.Values{"csrf": {tok}, "group": {"merge"}, "t3_auto_merge": {"on"}, "confirm": {"yes"}}
	if w := c.post("/settings/review", on, sess); w.Code != http.StatusUnprocessableEntity || c.r.Store.Cfg("t3_auto_merge") != "off" {
		t.Fatalf("t3 on: %d, want 422 and still off", w.Code)
	}
	ch := c.changes()
	if len(ch) != 2 || ch[0]["what"] != "judge_rounds_max" || ch[1]["what"] != "t3_auto_merge" || ch[1]["new"] != "off" {
		t.Fatalf("audit %v", ch)
	}
	if b := c.do("GET", "/settings/review", nil, sess, nil).Body.String(); strings.Contains(b, `name="t3_auto_merge"`) {
		t.Error("t3_auto_merge off still has a control: turning it on is the boss chat's")
	}
}
