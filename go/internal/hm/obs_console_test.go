package hm

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const consoleOrigin = "http://127.0.0.1:7461"

type consoleRig struct {
	t  *testing.T
	r  *Runner
	sq *SQLite
	h  http.Handler
}

func newConsoleRig(t *testing.T) *consoleRig {
	t.Helper()
	r, sq := testRunner(t, "")
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	return &consoleRig{t: t, r: r, sq: sq, h: h}
}

func (c *consoleRig) do(method, target string, form url.Values, sess string, hdr map[string]string) *httptest.ResponseRecorder {
	c.t.Helper()
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.Host = "127.0.0.1:7461"
	req.RemoteAddr = "192.0.2.7:51000"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if sess != "" {
		req.AddCookie(&http.Cookie{Name: consoleCookie, Value: sess})
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	return w
}

// post is a same-origin form POST.
func (c *consoleRig) post(target string, form url.Values, sess string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.do("POST", target, form, sess, map[string]string{"Origin": consoleOrigin})
}

// login signs in through a fresh link and returns the session cookie's value.
func (c *consoleRig) login() string {
	c.t.Helper()
	tok, err := ConsoleLogin(c.r.Env, time.Now())
	if err != nil {
		c.t.Fatal(err)
	}
	w := c.do("GET", "/settings/login?t="+url.QueryEscape(tok), nil, "", nil)
	if w.Code != http.StatusSeeOther {
		c.t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	for _, ck := range w.Result().Cookies() {
		if ck.Name == consoleCookie {
			return ck.Value
		}
	}
	c.t.Fatal("login set no session cookie")
	return ""
}

func TestConsoleLoginLinkSingleUseAndExpiry(t *testing.T) {
	c := newConsoleRig(t)
	tok, err := ConsoleLogin(c.r.Env, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w := c.do("GET", "/settings/login?t="+url.QueryEscape(tok), nil, "", nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/limits" {
		t.Fatalf("first use: %d %q", w.Code, w.Header().Get("Location"))
	}
	paths := map[string]bool{}
	sess := ""
	for _, ck := range w.Result().Cookies() {
		if ck.Name != consoleCookie {
			continue
		}
		paths[ck.Path], sess = true, ck.Value
		if !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Secure || ck.MaxAge != 12*3600 {
			t.Errorf("cookie %+v: want HttpOnly, SameSite=Strict, 12 h, not Secure over http", ck)
		}
	}
	if len(paths) != 2 || !paths["/settings"] || !paths["/act"] {
		t.Errorf("cookie paths %v, want /settings and /act only", paths)
	}
	if w := c.do("GET", "/settings/login?t="+url.QueryEscape(tok), nil, "", nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "used or expired") {
		t.Errorf("second use: %d, want 403 used or expired", w.Code)
	}
	old, _ := ConsoleLogin(c.r.Env, time.Now().Add(-11*time.Minute))
	if w := c.do("GET", "/settings/login?t="+url.QueryEscape(old), nil, "", nil); w.Code != http.StatusForbidden {
		t.Errorf("expired link: %d, want 403", w.Code)
	}
	if w := c.do("GET", "/settings/login?t=forged", nil, "", nil); w.Code != http.StatusForbidden {
		t.Errorf("unknown link: %d, want 403", w.Code)
	}
	// At rest: hashes only, in a 0600 file under state/hivemill/console, not in factory.db.
	f := filepath.Join(c.r.Env.StateDir(), "console", "sessions.json")
	st, err := os.Stat(f)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("session file %v %v, want mode 0600", st, err)
	}
	b, _ := os.ReadFile(f)
	if strings.Contains(string(b), tok) || strings.Contains(string(b), sess) || !strings.Contains(string(b), tokenHash(sess)) {
		t.Error("the session file holds a raw token, or not the session's hash")
	}
	// `hivemill console logout` revokes every session.
	if n, err := ConsoleLogout(c.r.Env, time.Now()); err != nil || n != 1 {
		t.Errorf("logout: %d %v, want 1 session", n, err)
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "max_concurrent": {"3"}}, sess); w.Code != http.StatusUnauthorized {
		t.Errorf("after logout: %d, want 401", w.Code)
	}
}

func TestConsolePostNeedsSessionAndToken(t *testing.T) {
	c := newConsoleRig(t)
	form := url.Values{"max_concurrent": {"3"}}
	if w := c.post("/settings/limits", form, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d, want 401", w.Code)
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken("made-up")}, "max_concurrent": {"3"}}, "made-up"); w.Code != http.StatusUnauthorized {
		t.Errorf("unknown session: %d, want 401", w.Code)
	}
	sess := c.login()
	if w := c.post("/settings/limits", form, sess); w.Code != http.StatusForbidden {
		t.Errorf("no form token: %d, want 403", w.Code)
	}
	bad := url.Values{"csrf": {csrfToken("another-session")}, "max_concurrent": {"3"}}
	if w := c.post("/settings/limits", bad, sess); w.Code != http.StatusForbidden {
		t.Errorf("another session's token: %d, want 403", w.Code)
	}
	if got := c.r.Store.Cfg("max_concurrent"); got == "3" {
		t.Fatal("a refused POST changed the config")
	}
	if w := c.post("/act/anything", url.Values{"csrf": {csrfToken(sess)}}, sess); w.Code != http.StatusNotFound {
		t.Errorf("/act with no actions yet: %d, want 404", w.Code)
	}
}

func TestConsoleCrossOriginRefused(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	form := url.Values{"csrf": {csrfToken(sess)}, "max_concurrent": {"3"}}
	for name, hdr := range map[string]map[string]string{
		"other origin":    {"Origin": "http://evil.example"},
		"other port":      {"Origin": "http://127.0.0.1:9999"},
		"null origin":     {"Origin": "null"},
		"neither header":  {},
		"other referer":   {"Referer": "http://evil.example/settings/limits"},
		"cross-site":      {"Origin": consoleOrigin, "Sec-Fetch-Site": "cross-site"},
		"https downgrade": {"Origin": "https://127.0.0.1:7461"},
	} {
		if w := c.do("POST", "/settings/limits", form, sess, hdr); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, w.Code)
		}
	}
	if w := c.do("POST", "/settings/theme", url.Values{"theme": {"dark"}}, "", map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusForbidden {
		t.Errorf("cross-origin theme: %d, want 403", w.Code)
	}
	if got := c.r.Store.Cfg("max_concurrent"); got == "3" {
		t.Fatal("a cross-origin POST changed the config")
	}
	// A same-origin Referer alone is accepted.
	if w := c.do("POST", "/settings/limits", form, sess, map[string]string{"Referer": consoleOrigin + "/settings/limits"}); w.Code != http.StatusSeeOther {
		t.Errorf("same-origin referer: %d, want 303", w.Code)
	}
}

func TestConsoleChangeIsAuditedThroughSetCfg(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "group": {"capacity"}, "max_concurrent": {"3"}, "max_waiting": {Defaults["max_waiting"]}}, sess)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/limits?saved=1#lim-capacity" {
		t.Fatalf("save: %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if got := c.r.Store.Cfg("max_concurrent"); got != "3" {
		t.Fatalf("max_concurrent = %q, want 3", got)
	}
	evs, _ := c.r.Log.Read()
	var got []Event
	for _, e := range evs {
		if e.Event == "console.change" {
			got = append(got, e)
		}
	}
	if len(got) != 1 {
		t.Fatalf("console.change events: %d, want 1 (an unchanged field is not a change)", len(got))
	}
	d := got[0].Data
	if d["by"] != "owner-ui" || d["what"] != "max_concurrent" || d["old"] != Defaults["max_concurrent"] || d["new"] != "3" || d["ip"] != "192.0.2.7" {
		t.Errorf("event data %v", d)
	}
	// The audit page lists the change for a signed-in owner only.
	if w := c.do("GET", "/settings/audit", nil, sess, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "<code>max_concurrent</code>") || !strings.Contains(w.Body.String(), "192.0.2.7") {
		t.Errorf("audit page: %d", w.Code)
	}
	if w := c.do("GET", "/settings/audit", nil, "", nil); w.Code != 200 || strings.Contains(w.Body.String(), "192.0.2.7") {
		t.Errorf("audit page without a session shows the changes")
	}
}

func TestConsoleOwnerReservedRefused(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	for _, k := range []string{"weekly_budget_usd", "task_budget_usd", "max_five_hour_pct", "max_seven_day_pct", "usage_max_age_s",
		"alert_cmd", "backup_target", "t3_auto_merge", "frozen_repos", "obs_listen", "max_day_pct",
		"model", "risk_model", "effort", "planner_model", "planner_effort"} {
		before := c.r.Store.Cfg(k)
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"1"}, "max_concurrent": {"5"}}, sess)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", k, w.Code)
		}
		if c.r.Store.Cfg(k) != before || c.r.Store.Cfg("max_concurrent") == "5" {
			t.Errorf("%s: a refused form changed the config", k)
		}
	}
	// A guardrail only tightens: retry_max may fall, not rise; the form comes back with the entered value and the error.
	w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "retry_max": {"9"}}, sess)
	body := w.Body.String()
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, `id="f-retry_max" name="retry_max" value="9"`) ||
		!strings.Contains(body, `aria-invalid="true" aria-describedby="e-retry_max h-retry_max"`) || !strings.Contains(body, "only tightens") {
		t.Errorf("raising retry_max: %d\n%s", w.Code, body)
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "retry_max": {"1"}}, sess); w.Code != http.StatusSeeOther || c.r.Store.Cfg("retry_max") != "1" {
		t.Errorf("lowering retry_max: %d", w.Code)
	}
	// The reserved groups render read-only with the note.
	page := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	if strings.Contains(page, `name="weekly_budget_usd"`) || strings.Contains(page, `name="max_five_hour_pct"`) || strings.Contains(page, `name="model"`) ||
		strings.Contains(page, `name="effort"`) || !strings.Contains(page, "other changes stay in the boss chat") ||
		!strings.Contains(page, `name="max_concurrent"`) {
		t.Error("money and usage keys must render read-only, capacity editable")
	}
}

func TestConsoleSecretNeverRendered(t *testing.T) {
	c := newConsoleRig(t)
	const hiddenValue = "notify-owner-7f3a"
	if err := c.r.Store.SetCfg("alert_cmd", hiddenValue); err != nil {
		t.Fatal(err)
	}
	if err := c.r.Store.SetCfg("backup_target", "s3://bucket/"+hiddenValue); err != nil {
		t.Fatal(err)
	}
	// An older log line that carried a value is still shown by name only.
	_ = c.r.Log.Emit("console.change", nil, Event{Data: map[string]any{"by": "owner-ui", "what": "alert_cmd", "old": "", "new": hiddenValue, "ip": "192.0.2.7"}})
	sess := c.login()
	for _, path := range []string{"/settings/limits", "/settings/audit", "/limits", "/api/obs/v1/limits"} {
		for _, s := range []string{"", sess} {
			w := c.do("GET", path, nil, s, nil)
			if strings.Contains(w.Body.String(), hiddenValue) {
				t.Errorf("GET %s (signed in %v) renders a hiddenValue value", path, s != "")
			}
		}
	}
	page := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	if !regexp.MustCompile(`(?s)<span class="lbl">alert_cmd</span></div>\s*<div class="ctl"><span class="val">set</span>\s*<span class="src locked"[^>]*>value hidden</span>`).MatchString(page) {
		t.Error("alert_cmd shows only that it is set")
	}
	if a := c.do("GET", "/settings/audit", nil, sess, nil).Body.String(); !strings.Contains(a, "value not logged") {
		t.Error("the audit page names a hiddenValue change without a value")
	}
	// A hiddenValue changed through the console's audit path logs the name only.
	req := httptest.NewRequest("POST", "/settings/limits", nil)
	c.h.(*obsServer).consoleAudit(req, "alert_cmd", "a", hiddenValue)
	b, _ := os.ReadFile(c.r.Log.Path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if last := lines[len(lines)-1]; strings.Contains(last, hiddenValue) || !strings.Contains(last, `"what":"alert_cmd"`) {
		t.Errorf("hiddenValue audit line %s", last)
	}
}

func TestConsoleGetPagesWithoutLogin(t *testing.T) {
	h := obsFixtureHandler(t)
	for _, path := range append(obsShellPages, "/settings/limits", "/settings/projects", "/settings/audit") {
		code, body := obsGet(t, h, path)
		if code != 200 && !(code == 404 && path == "/nope") {
			t.Errorf("GET %s without a session: %d", path, code)
		}
		if strings.HasPrefix(path, "/settings/") && (strings.Contains(body, `name="csrf"`) || !strings.Contains(body, "hivemill console login")) {
			t.Errorf("GET %s without a session: no form, a note on how to sign in", path)
		}
		if strings.Contains(strings.ToLower(body), "<script") || regexp.MustCompile(`\sstyle=`).MatchString(body) {
			t.Errorf("%s: a script tag or a style attribute", path)
		}
	}
	for path, entry := range map[string]string{"/settings/limits": `<a href="/limits" class="on" aria-current="page">Limits</a>`,
		"/settings/projects": `<a href="/settings/projects" class="on" aria-current="page">Projects</a>`,
		"/settings/audit":    `<a href="/settings/audit" class="on" aria-current="page">Audit</a>`} {
		if code, body := obsGet(t, h, path); code != 200 || !strings.Contains(body, entry) || strings.Count(body, `aria-current="page"`) != 1 {
			t.Errorf("%s: the sidebar's Settings group marks %s as current", path, entry)
		}
	}
}

func TestConsoleNonConsolePostIs405(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	for _, path := range []string{"/", "/limits", "/board", "/api/obs/v1/summary", "/api/obs/task", "/settingsx", "/actions", "/api/settings/limits"} {
		w := c.post(path, url.Values{"csrf": {csrfToken(sess)}, "max_concurrent": {"4"}}, sess)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s with a session: %d, want 405", path, w.Code)
		}
	}
	if w := c.do("PUT", "/settings/limits", url.Values{"max_concurrent": {"4"}}, sess, map[string]string{"Origin": consoleOrigin}); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT /settings/limits: %d, want 405", w.Code)
	}
	if w := c.post("/settings/audit", url.Values{"csrf": {csrfToken(sess)}}, sess); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /settings/audit: %d, want 405", w.Code)
	}
}

func TestConsoleThemeCookie(t *testing.T) {
	c := newConsoleRig(t)
	w := c.post("/settings/theme", url.Values{"theme": {"dark"}, "back": {"/spend?by=task&theme=light"}}, "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/spend?by=task" {
		t.Fatalf("theme: %d %q", w.Code, w.Header().Get("Location"))
	}
	cookie := func(w *httptest.ResponseRecorder) *http.Cookie {
		for _, x := range w.Result().Cookies() {
			if x.Name == obsThemeCookie {
				return x
			}
		}
		return nil
	}
	// One mechanism: the POST sets the same obs_theme cookie as ?theme= (pageTheme), and auto clears it.
	if ck := cookie(w); ck == nil || ck.Value != "dark" || ck.Path != "/" || !ck.HttpOnly {
		t.Fatalf("theme cookie %+v", ck)
	}
	if ck := cookie(c.post("/settings/theme", url.Values{"theme": {"auto"}}, "")); ck == nil || ck.MaxAge >= 0 {
		t.Errorf("auto clears the cookie: %+v", ck)
	}
	if w := c.post("/settings/theme", url.Values{"theme": {"blue"}}, ""); w.Code != http.StatusBadRequest {
		t.Errorf("unknown theme: %d", w.Code)
	}
	for _, back := range []string{"//evil.example/", "https://evil.example/", "javascript:alert(1)"} {
		if w := c.post("/settings/theme", url.Values{"theme": {"light"}, "back": {back}}, ""); w.Header().Get("Location") != "/" {
			t.Errorf("back %q: redirect %q, want /", back, w.Header().Get("Location"))
		}
	}
	page := func(target, theme string) string {
		req := httptest.NewRequest("GET", target, nil)
		req.Host = "127.0.0.1:7461"
		if theme != "" {
			req.AddCookie(&http.Cookie{Name: obsThemeCookie, Value: theme})
		}
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	for _, path := range []string{"/limits", "/settings/limits"} {
		if b := page(path, "dark"); !strings.Contains(b, `<html lang="en" data-theme="dark">`) || !strings.Contains(b, `data-current="dark"`) {
			t.Errorf("%s: the cookie sets data-theme and marks its choice", path)
		}
		if b := page(path, ""); !strings.Contains(b, `<html lang="en">`) || !strings.Contains(b, `data-current="auto"`) {
			t.Errorf("%s: no cookie follows the system", path)
		}
		if b := page(path+"?theme=light", "dark"); !strings.Contains(b, `data-theme="light"`) {
			t.Errorf("%s: ?theme= wins over the cookie", path)
		}
	}
}

func TestConsoleProjects(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	tok := csrfToken(sess)
	if w := c.post("/settings/projects", url.Values{"csrf": {tok}, "op": {"enable"}, "id": {"www"}}, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	if got := c.r.Store.Cfg("projects"); got != "www" {
		t.Fatalf("projects = %q", got)
	}
	if w := c.post("/settings/projects", url.Values{"csrf": {tok}, "op": {"enable"}, "id": {"nope"}}, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unregistered project: %d, want 422", w.Code)
	}
	if b := c.do("GET", "/settings/projects", nil, sess, nil).Body.String(); !strings.Contains(b, `aria-label="Turn off www"`) {
		t.Error("an enabled project offers Turn off")
	}
	if w := c.post("/settings/projects", url.Values{"csrf": {tok}, "op": {"disable"}, "id": {"www"}}, sess); w.Code != http.StatusSeeOther || c.r.Store.Cfg("projects") != "" {
		t.Errorf("disable: %d, projects %q", w.Code, c.r.Store.Cfg("projects"))
	}
	n := 0
	evs, _ := c.r.Log.Read()
	for _, e := range evs {
		if e.Event == "console.change" && e.Data["what"] == "projects" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("projects changes audited: %d, want 2", n)
	}
}

func TestConsoleSignOut(t *testing.T) {
	c := newConsoleRig(t)
	a, b := c.login(), c.login()
	if w := c.post("/settings/logout", url.Values{"csrf": {csrfToken(a)}}, a); w.Code != http.StatusSeeOther {
		t.Fatalf("sign out: %d", w.Code)
	}
	if validSession(ConsoleDir(c.r.Env), a, time.Now()) || !validSession(ConsoleDir(c.r.Env), b, time.Now()) {
		t.Error("the page's Sign out ends its own session only")
	}
}

func TestConsoleLoginHeadKeepsTheLinkAndHubHasNoConsole(t *testing.T) {
	c := newConsoleRig(t)
	tok, _ := ConsoleLogin(c.r.Env, time.Now())
	if w := c.do("HEAD", "/settings/login?t="+url.QueryEscape(tok), nil, "", nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("HEAD login: %d, want 405", w.Code)
	}
	if w := c.do("GET", "/settings/login?t="+url.QueryEscape(tok), nil, "", nil); w.Code != http.StatusSeeOther {
		t.Errorf("GET after HEAD: %d, want 303 (the link is still unused)", w.Code)
	}
	hub, err := HubHandler(NewHub(nil), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/settings/limits", "/settings/theme", "/act/x"} {
		req := httptest.NewRequest("POST", path, strings.NewReader("theme=dark"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", consoleOrigin)
		req.Host = "127.0.0.1:7461"
		w := httptest.NewRecorder()
		hub.ServeHTTP(w, req)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("hub POST %s: %d, want 405", path, w.Code)
		}
	}
}
