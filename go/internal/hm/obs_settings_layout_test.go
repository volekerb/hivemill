package hm

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestSettingsContextKeepsAccountAndCategoriesCompact(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for _, tab := range (&consoleView{}).Tabs() {
		for _, cookie := range []string{"", sess} {
			w := c.do(http.MethodGet, "/settings/"+tab[0], nil, cookie, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("settings %s: %d", tab[0], w.Code)
			}
			b := w.Body.String()
			for _, class := range []string{"set-categories", "set-account"} {
				match := regexp.MustCompile(`<details class="` + class + `"([^>]*)>`).FindStringSubmatch(b)
				if len(match) == 0 || strings.Contains(match[1], "open") {
					t.Errorf("settings %s (signed in %v): %s must be available but initially collapsed", tab[0], cookie != "", class)
				}
			}
			if !strings.Contains(b, `aria-label="Settings categories"`) || !strings.Contains(b, `action="/settings/search" role="search"`) {
				t.Errorf("settings %s: category navigation and search must remain available", tab[0])
			}
			if cookie == "" {
				if !strings.Contains(b, "Read only · Sign in") || !strings.Contains(b, "hivemill console login") {
					t.Errorf("settings %s: the signed-out state must explain the working sign-in path", tab[0])
				}
			} else if !strings.Contains(b, "Signed in · Account") || !strings.Contains(b, `action="/settings/logout"`) {
				t.Errorf("settings %s: account and sign-out must remain available", tab[0])
			}
		}
	}
}

func TestSettingsEntryOpensCanonicalEditor(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	for _, path := range []string{"/", "/machines", "/limits", "/settings/limits", "/settings/agents", "/settings/search?q=stuck"} {
		w := c.do(http.MethodGet, path, nil, "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
		b := w.Body.String()
		nav := regexp.MustCompile(`(?s)<nav class="screens".*?</nav>`).FindString(b)
		if strings.Count(nav, `href="/settings/limits"`) != 1 || !strings.Contains(nav, `>Settings</a>`) {
			t.Errorf("%s: global Settings entry must lead directly to its canonical editor", path)
		}
		for _, duplicate := range []string{`href="/limits"`, `href="/settings/projects"`, `href="/settings/agents"`, `href="/settings/audit"`} {
			if strings.Contains(nav, duplicate) {
				t.Errorf("%s: category duplicated in global navigation: %s", path, duplicate)
			}
		}
		if strings.HasPrefix(path, "/settings/") && strings.Count(b, `aria-label="Settings categories"`) != 1 {
			t.Errorf("%s: one contextual category chooser must remain", path)
		}
	}
	b := c.do(http.MethodGet, "/settings/limits", nil, "", nil).Body.String()
	if strings.Index(b, `id="lim-capacity"`) > strings.Index(b, `id="lim-money"`) {
		t.Error("Settings must lead with configurable capacity, ahead of owner-restricted reference groups")
	}

	if !strings.Contains(b, `href="/limits"`) || !strings.Contains(b, "Usage and defaults") {
		t.Error("canonical Limits editor must retain a path to current readings and defaults")
	}
}
