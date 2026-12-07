package hm

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Every settings page but Models has the search form, a plain GET form with a label.
func TestSettingsSearchFormOnEveryPage(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	form := regexp.MustCompile(`<form class="fbar set-search" method="get" action="/settings/search" role="search" aria-label="Search settings"><label for="set-q">Search settings</label><input type="search" id="set-q" name="q"`)
	// Models holds no form at all (TestObsModelsReadOnlyNavigationAndEmptyState): it is the one tab without it.
	for _, tab := range (&consoleView{}).Tabs() {
		if tab[0] == "models" {
			continue
		}
		for _, s := range []string{"", sess} {
			b := c.do("GET", "/settings/"+tab[0], nil, s, nil).Body.String()
			if !form.MatchString(b) {
				t.Errorf("/settings/%s (signed in %v) has no search form", tab[0], s != "")
			}
			// signed out, the search box is the only input: the read-only pages stay without editable controls
			if s == "" && (tab[0] == "agents" || tab[0] == "review") {
				if n := strings.Count(b, "<input"); n != 1 || !strings.Contains(b, `method="get" action="/settings/search"`) ||
					!strings.Contains(b, `<input type="search" id="set-q" name="q"`) {
					t.Errorf("/settings/%s signed out has %d inputs, want only the search box", tab[0], n)
				}
			}
		}
	}
}

// A search finds settings by key, name or description on every page and links to the row or section; it never shows a
// value; and every link of the index lands on an id that exists.
func TestSettingsSearch(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	if err := c.sq.SetCfg("obs_machine_labels", "box-a=Zebra-label"); err != nil {
		t.Fatal(err)
	}
	get := func(q string, sess string) string {
		w := c.do("GET", "/settings/search?q="+url.QueryEscape(q), nil, sess, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("search %q: %d", q, w.Code)
		}
		return w.Body.String()
	}
	for q, want := range map[string][]string{
		"stuck":               {`href="/settings/limits#set-obs_stuck_ci_min"`, `href="/settings/limits#set-obs_stuck_merge_min"`},
		"obs_stuck_gate_min":  {`href="/settings/limits#set-obs_stuck_gate_min"`},
		"STUCK ci":            {`href="/settings/limits#set-obs_stuck_ci_min"`},
		"max concurrent":      {`href="/settings/limits#set-max_concurrent"`, `href="/settings/machines#cap-h"`},
		"dead-man":            {`href="/settings/notifications#n-int"`},
		"merge train":         {`href="/settings/review#rv-timing"`},
		"deny rule":           {`href="/settings/guardrails#g-add"`},
		"boss effort":         {`href="/settings/agents#agent-boss"`},
		"red_main_freeze":     {`href="/settings/limits#set-red_main_freeze"`},
		"machine display":     {`href="/settings/limits#set-obs_machine_labels"`},
		"approval":            {`href="/settings/limits#set-boss_quote_ttl_s"`},
		"daily usage cap":     {`href="/settings/guardrails#g-stops"`},
		"third-party skills ": {`href="/settings/skills#sk-h"`},
	} {
		for _, s := range []string{"", sess} {
			b := get(q, s)
			for _, w := range want {
				if !strings.Contains(b, w) {
					t.Errorf("search %q (signed in %v) lacks %s", q, s != "", w)
				}
			}
			if !strings.Contains(b, "settings and sections match") {
				t.Errorf("search %q states no count", q)
			}
		}
	}
	if b := get("machine display", sess); strings.Contains(b, "Zebra-label") {
		t.Error("a search result shows a value")
	}
	if b := get("zzqx-nothing", sess); !strings.Contains(b, "No setting matches") {
		t.Error("an empty search says nothing")
	}
	if b := get("", sess); !strings.Contains(b, "settings and sections are searched") || strings.Contains(b, `class="rows set-hits"`) {
		t.Error("an empty query lists results")
	}
	if b := get(strings.Repeat("a", 101), sess); !strings.Contains(b, "Use at most 100 characters.") || strings.Contains(b, `class="rows set-hits"`) {
		t.Error("an overlong query is searched")
	}
	if b := get(`<script>x</script>`, sess); strings.Contains(b, "<script>x") {
		t.Error("the query is not escaped")
	}

	// every link of the index lands on an id of its page (signed in, where every section shows)
	pages := map[string]string{}
	for _, h := range settingsIndex() {
		path, frag, _ := strings.Cut(h.Href, "#")
		if _, ok := pages[path]; !ok {
			pages[path] = c.do("GET", path, nil, sess, nil).Body.String()
		}
		if frag != "" && !strings.Contains(pages[path], `id="`+frag+`"`) {
			t.Errorf("%s (%s): no id %q on %s", h.Label, h.Key, frag, path)
		}
	}
	ids := map[string]int{}
	for _, m := range regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(pages["/settings/limits"], -1) {
		ids[m[1]]++
	}
	for id, n := range ids {
		if n > 1 {
			t.Errorf("/settings/limits has id %q %d times", id, n)
		}
	}

	// read-only: a POST, even signed in with the form token, is refused and changes nothing
	if w := c.post("/settings/search", url.Values{"csrf": {csrfToken(sess)}, "q": {"x"}}, sess); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /settings/search: %d, want 405", w.Code)
	}
	if n := len(consoleChangeEvents(t, c)); n != 0 {
		t.Errorf("%d audit events from searching", n)
	}
}
