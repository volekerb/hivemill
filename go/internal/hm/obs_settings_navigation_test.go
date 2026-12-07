package hm

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var settingsPostForms = regexp.MustCompile(`(?s)<form\b[^>]*method="post"[^>]*>.*?</form>`)
var settingsAction = regexp.MustCompile(`action="([^"]+)"`)

func settingsPostAction(t *testing.T, body, path string) string {
	t.Helper()
	for _, form := range settingsPostForms.FindAllString(body, -1) {
		m := settingsAction.FindStringSubmatch(form)
		if len(m) == 2 {
			action := html.UnescapeString(m[1])
			u, err := url.Parse(action)
			if err == nil && u.Path == path {
				return action
			}
		}
	}
	t.Fatalf("no POST form for %s", path)
	return ""
}

func assertSettingsNavigation(t *testing.T, target, path, context string) *url.URL {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := url.ParseQuery(context)
	if u.Scheme != "" || u.Host != "" || u.Path != path {
		t.Fatalf("unexpected destination %q", target)
	}
	for _, key := range []string{"project", "days", "from", "to", "theme"} {
		if u.Query().Get(key) != want.Get(key) {
			t.Errorf("%s lost %s: got %q want %q", target, key, u.Query().Get(key), want.Get(key))
		}
	}
	return u
}

func TestSettingsPostFormsCarryOnlyNavigationQuery(t *testing.T) {
	useFileStore(t)
	c := newConsoleRig(t)
	sess := c.login()
	const context = "project=www&days=30&theme=dark"
	for _, tab := range (&consoleView{}).Tabs() {
		w := c.do(http.MethodGet, "/settings/"+tab[0]+"?"+context+"&back=https://outside.example/&saved=99&model=ignored", nil, sess, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", tab[0], w.Code)
		}
		forms := settingsPostForms.FindAllString(w.Body.String(), -1)
		if len(forms) == 0 {
			t.Errorf("%s has no signed-in forms", tab[0])
		}
		for _, form := range forms {
			m := settingsAction.FindStringSubmatch(form)
			if len(m) != 2 {
				t.Fatalf("form without action: %s", form)
			}
			target := html.UnescapeString(m[1])
			u, err := url.Parse(target)
			if err != nil {
				t.Fatal(err)
			}
			assertSettingsNavigation(t, target, u.Path, context)
			if !strings.HasPrefix(u.Path, "/settings/") {
				t.Errorf("unexpected settings action %s", target)
			}
			for _, key := range []string{"back", "saved", "model"} {
				if u.Query().Has(key) {
					t.Errorf("%s forwarded non-navigation key %s", target, key)
				}
			}
			for _, key := range []string{"project", "days", "from", "to", "theme"} {
				if strings.Contains(form, `name="`+key+`"`) {
					t.Errorf("%s put navigation %s into the mutation body", tab[0], key)
				}
			}
		}
	}
}

func TestSettingsLimitsSaveAndErrorRetainContext(t *testing.T) {
	t.Parallel()
	for _, context := range []string{"project=www&days=30&theme=dark", "project=www&from=2026-11-01&to=2026-11-07&theme=light"} {
		t.Run(context, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			if err := c.sq.SetCfg("max_concurrent", "3"); err != nil {
				t.Fatal(err)
			}
			page := c.do(http.MethodGet, "/settings/limits?"+context, nil, sess, nil)
			action := settingsPostAction(t, page.Body.String(), "/settings/limits")
			assertSettingsNavigation(t, action, "/settings/limits", context)
			form := url.Values{"csrf": {csrfToken(sess)}, "group": {"capacity"}, "max_concurrent": {"2"}}
			w := c.post(action, form, sess)
			if w.Code != http.StatusSeeOther || c.sq.Cfg("max_concurrent") != "2" {
				t.Fatalf("save: status %d value %s", w.Code, c.sq.Cfg("max_concurrent"))
			}
			dest := assertSettingsNavigation(t, w.Header().Get("Location"), "/settings/limits", context)
			if dest.Query().Get("saved") != "1" || dest.Fragment != "lim-capacity" {
				t.Errorf("server result metadata lost: %s", dest)
			}
			if len(c.changes()) != 1 {
				t.Fatal("successful write must audit once")
			}
			dest.Fragment = "" // Browsers do not send the redirect anchor to the server.
			saved := c.do(http.MethodGet, dest.String(), nil, sess, nil).Body.String()
			q, _ := url.ParseQuery(context)
			if !strings.Contains(html.UnescapeString(saved), `href="/tasks?`+q.Encode()+`"`) {
				t.Error("saved page lost the return to scoped Work")
			}
			form.Set("max_concurrent", "invalid")
			invalid := c.post(action, form, sess)
			if invalid.Code != http.StatusUnprocessableEntity || c.sq.Cfg("max_concurrent") != "2" || len(c.changes()) != 1 {
				t.Fatalf("invalid write changed state: %d", invalid.Code)
			}
			retry := settingsPostAction(t, invalid.Body.String(), "/settings/limits")
			assertSettingsNavigation(t, retry, "/settings/limits", context)
			if !strings.Contains(invalid.Body.String(), `value="invalid"`) {
				t.Error("validation lost the entered value")
			}
		})
	}
}

func TestSettingsAgentConfirmationRetainsContext(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	const context = "project=www&from=2026-11-01&to=2026-11-07&theme=dark"
	page := c.do(http.MethodGet, "/settings/agents?"+context, nil, sess, nil)
	action := settingsPostAction(t, page.Body.String(), "/settings/agents")
	form := url.Values{"csrf": {csrfToken(sess)}, "role": {"task"}, "model": {"claude-opus-5-5"}}
	before := c.sq.Cfg("model")
	confirm := c.post(action, form, sess)
	if confirm.Code != http.StatusOK || c.sq.Cfg("model") != before || len(c.changes()) != 0 {
		t.Fatalf("first POST must only confirm: %d", confirm.Code)
	}
	next := settingsPostAction(t, confirm.Body.String(), "/settings/agents")
	assertSettingsNavigation(t, next, "/settings/agents", context)
	want, _ := url.ParseQuery(context)
	if !strings.Contains(html.UnescapeString(confirm.Body.String()), `href="/settings/agents?`+want.Encode()+`#agent-task">Cancel</a>`) {
		t.Error("confirmation cancel lost context/anchor")
	}
	form.Set("confirm", "yes")
	saved := c.post(next, form, sess)
	if saved.Code != http.StatusSeeOther || c.sq.Cfg("model") != "claude-opus-5-5" || len(c.changes()) != 1 {
		t.Fatalf("confirmed write: %d value %s", saved.Code, c.sq.Cfg("model"))
	}
	dest := assertSettingsNavigation(t, saved.Header().Get("Location"), "/settings/agents", context)
	if dest.Fragment != "agent-task" {
		t.Error("role anchor lost")
	}
	form.Set("effort", "invalid-effort")
	invalid := c.post(action, form, sess)
	if invalid.Code != http.StatusUnprocessableEntity || len(c.changes()) != 1 {
		t.Fatalf("invalid agent setting changed state: %d", invalid.Code)
	}
	assertSettingsNavigation(t, settingsPostAction(t, invalid.Body.String(), "/settings/agents"), "/settings/agents", context)
}

func TestSettingsNavigationCannotAuthorizeOrRescopeWrites(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"missing-session", "stale-session", "bad-csrf", "cross-origin", "owner-only"} {
		t.Run(kind, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			_ = c.sq.SetCfg("max_concurrent", "3")
			path := "/settings/limits?project=foreign-project&days=30&theme=dark&csrf=" + url.QueryEscape(csrfToken(sess)) + "&max_concurrent=1&saved=99&back=https://outside.example/"
			form := url.Values{"csrf": {csrfToken(sess)}, "max_concurrent": {"2"}}
			hdr := map[string]string{"Origin": consoleOrigin}
			want := http.StatusForbidden
			switch kind {
			case "missing-session":
				sess = ""
				want = http.StatusUnauthorized
			case "stale-session":
				endSession(c.h.(*obsServer).consoleDir(), sess)
				want = http.StatusUnauthorized
			case "bad-csrf":
				form.Set("csrf", "invalid")
			case "cross-origin":
				hdr["Origin"] = "https://outside.example"
			case "owner-only":
				form.Set("weekly_budget_usd", "1")
			}
			w := c.do(http.MethodPost, path, form, sess, hdr)
			if w.Code != want || c.sq.Cfg("max_concurrent") != "3" || len(c.changes()) != 0 {
				t.Fatalf("%s: status %d, config %s, changes %d", kind, w.Code, c.sq.Cfg("max_concurrent"), len(c.changes()))
			}
		})
	}
	// Navigation query fields cannot override the form binding or server-owned result.
	c := newConsoleRig(t)
	sess := c.login()
	_ = c.sq.SetCfg("max_concurrent", "3")
	w := c.post("/settings/limits?project=foreign-project&days=30&theme=dark&max_concurrent=1&saved=99&back=https://outside.example/", url.Values{"csrf": {csrfToken(sess)}, "max_concurrent": {"2"}, "group": {"capacity"}}, sess)
	if w.Code != http.StatusSeeOther || c.sq.Cfg("max_concurrent") != "2" {
		t.Fatalf("query changed mutation binding: %d %s", w.Code, c.sq.Cfg("max_concurrent"))
	}
	u := assertSettingsNavigation(t, w.Header().Get("Location"), "/settings/limits", "project=foreign-project&days=30&theme=dark")
	if u.Query().Get("saved") != "1" || u.Query().Has("back") || u.Query().Has("max_concurrent") || u.Fragment != "lim-capacity" {
		t.Fatalf("query overrode server destination: %s", u)
	}
}

func TestSettingsConfirmationStillRequiresLiveSessionAndBodyCSRF(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"expired-session", "bad-csrf"} {
		t.Run(kind, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			page := c.do(http.MethodGet, "/settings/agents?project=www&days=30&theme=dark", nil, sess, nil)
			action := settingsPostAction(t, page.Body.String(), "/settings/agents")
			form := url.Values{"csrf": {csrfToken(sess)}, "role": {"task"}, "model": {"claude-opus-5-5"}}
			before := c.sq.Cfg("model")
			confirm := c.post(action, form, sess)
			if confirm.Code != http.StatusOK || c.sq.Cfg("model") != before || len(c.changes()) != 0 {
				t.Fatal("first POST wrote before confirmation")
			}
			next := settingsPostAction(t, confirm.Body.String(), "/settings/agents")
			form.Set("confirm", "yes")
			want := http.StatusForbidden
			if kind == "expired-session" {
				endSession(c.h.(*obsServer).consoleDir(), sess)
				want = http.StatusUnauthorized
			} else {
				form.Set("csrf", "invalid")
				next += "&csrf=" + url.QueryEscape(csrfToken(sess))
			}
			w := c.post(next, form, sess)
			if w.Code != want || c.sq.Cfg("model") != before || len(c.changes()) != 0 {
				t.Fatalf("confirmation bypassed %s: %d", kind, w.Code)
			}
		})
	}
}

func TestSettingsNavigationValidatesContextAndFixedDestination(t *testing.T) {
	for _, tc := range []struct{ name, query, want string }{
		{"explicit default", "project=www&days=30&theme=dark&saved=99&back=https://outside.example/&model=opus", "days=30&project=www&theme=dark"},
		{"custom beats preset", "project=www&days=30&from=2026-11-01&to=2026-11-07&theme=auto", "from=2026-11-01&project=www&theme=auto&to=2026-11-07"},
		{"invalid date pair", "days=7&from=2026-11-07&to=2026-11-01", "days=7"},
		{"partial range", "from=2026-11-01", ""},
		{"duplicate range", "from=2026-11-01&from=2026-11-02&to=2026-11-07", ""},
		{"invalid days and theme", "days=3651&theme=unexpected", ""},
		{"duplicate selection", "project=one&project=two&days=7&days=30&theme=dark&theme=light", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := url.ParseQuery(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			got := settingsNavigationFrom(q).Q("/settings/limits?saved=1#lim-capacity")
			want := "/settings/limits?saved=1#lim-capacity"
			if tc.want != "" {
				v, _ := url.ParseQuery(tc.want)
				v.Set("saved", "1")
				want = "/settings/limits?" + v.Encode() + "#lim-capacity"
			}
			if got != want {
				t.Errorf("got %s want %s", got, want)
			}
		})
	}
	n := settingsNavigationFrom(url.Values{"project": {"www"}, "days": {"30"}})
	if got := n.Q("/settings/limits?project=server&saved=1#lim-capacity"); got != "/settings/limits?days=30&project=server&saved=1#lim-capacity" {
		t.Errorf("server context overwritten: %s", got)
	}
	for _, target := range []string{"https://outside.example/settings/limits", "//outside.example/settings/limits", "/settings/../tasks", "/tasks", "/settings/\\outside", "/settings/%0d%0aLocation:evil"} {
		if got := n.Q(target); got != "/settings/limits" {
			t.Errorf("accepted non-settings destination %q: %s", target, got)
		}
	}
}
