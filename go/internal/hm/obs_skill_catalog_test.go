package hm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func catalogFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSkillDescriptionFrontMatterAndReadCap(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"plain", "---\nname: alpha\ndescription: Search local evidence # comment\n---\nbody secret", "Search local evidence"},
		{"double", "---\ndescription: \"A \\\"quoted\\\" purpose\"\n---", `A "quoted" purpose`},
		{"single", "---\ndescription: 'It''s a helper'\n---", "It's a helper"},
		{"folded", "---\ndescription: >-\n  Search the catalog\n  by purpose.\nname: alpha\n---", "Search the catalog by purpose."},
		{"literal", "---\r\ndescription: |\r\n  First line\r\n  Second line\r\n---\r\n", "First line Second line"},
		{"multiline quoted", "---\ndescription: \"Search\n  by purpose\"\n---", "Search by purpose"},
		{"no front matter", "description: body text", ""},
		{"unclosed", "---\ndescription: incomplete", ""},
		{"wrong field", "---\nmetadata:\n  description: nested\n---", ""},
		{"duplicate", "---\ndescription: first\ndescription: second\n---", ""},
		{"object", "---\ndescription: {x: 2}\n---", ""},
		{"over cap", "---\n#" + strings.Repeat("x", skillHeaderLimit) + "\ndescription: hidden\n---", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := skillDescription(strings.NewReader(tc.text)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	// A very large body is not read. Count actual reads, rather than only testing the returned description.
	r := &catalogCountingReader{Reader: io.MultiReader(strings.NewReader("---\ndescription: bounded\n---\n"), strings.NewReader(strings.Repeat("secret body", 100000)))}
	if got := skillDescription(r); got != "bounded" || r.n > skillHeaderLimit {
		t.Fatalf("description=%q bytes=%d", got, r.n)
	}
}

type catalogCountingReader struct {
	io.Reader
	n int
}

func (r *catalogCountingReader) Read(b []byte) (int, error) {
	n, e := r.Reader.Read(b)
	r.n += n
	return n, e
}

func TestSkillDescriptionConfinesResolvedLinksAndNames(t *testing.T) {
	user := t.TempDir()
	root := filepath.Join(user, ".claude", "skills")
	share := filepath.Join(user, ".local", "share", "hivemill", "skills")
	catalogFile(t, filepath.Join(root, "local", "SKILL.md"), "---\ndescription: Local purpose\n---")
	catalogFile(t, filepath.Join(share, "pinned@123", "skills", "alpha", "SKILL.md"), "---\ndescription: Pinned purpose\n---")
	if err := os.Symlink(filepath.Join(share, "pinned@123", "skills", "alpha"), filepath.Join(root, "alpha")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	catalogFile(t, filepath.Join(outside, "SKILL.md"), "---\ndescription: outside-secret\n---")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "file-escape"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "SKILL.md"), filepath.Join(root, "file-escape", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "unreadable", "SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"local": "Local purpose", "alpha": "Pinned purpose", "escape": "", "file-escape": "", "unreadable": "", "missing": "", "": "", ".": "", "..": "", "../escape": "", "a/b": "", "a\\b": ""} {
		if got := installedSkillDescription(user, name); got != want {
			t.Errorf("%q: got %q want %q", name, got, want)
		}
	}
}

func catalogFixture(t *testing.T) *consoleRig {
	t.Helper()
	c := newConsoleRig(t)
	entries := map[string]any{"skills": []map[string]string{
		{"name": "alpha", "description": "registry text is not the installed description", "commit": strings.Repeat("a", 40), "path": "skills/alpha", "install": "install-alpha-cmd"},
		{"name": "beta", "commit": strings.Repeat("b", 40), "path": "skills/beta", "install": "install-beta-cmd"},
	}}
	b, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	catalogFile(t, filepath.Join(c.r.Env.Home, "kit", "skills.json"), string(b))
	catalogFile(t, filepath.Join(c.r.Env.UserHome, ".claude", "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: 'Find EVIDENCE safely <script>bad()</script>. "+strings.Repeat("long purpose ", 35)+"search-tail-marker'\n---\nBODY-MUST-NOT-APPEAR")
	catalogFile(t, filepath.Join(c.r.Env.UserHome, ".claude", "skills", "outside-kit", "SKILL.md"), "---\ndescription: unregistered-secret\n---")
	catalogFile(t, filepath.Join(c.r.Env.Home, "plugins", "demo", ".claude-plugin", "plugin.json"), `{"name":"demo-plugin","version":"1.0","description":"Unfiltered plugin summary"}`)
	return c
}

func TestSettingsSkillsSearchDescriptionAndReadOnlyRoute(t *testing.T) {
	t.Parallel()
	c := catalogFixture(t)
	sess := c.login()
	for _, session := range []string{"", sess} {
		w := c.do("GET", "/settings/skills?q=evidence", nil, session, nil)
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Content-Security-Policy") != obsCSP {
			t.Fatal("status/CSP", w.Code)
		}
		for _, want := range []string{`method="get" action="/settings/skills"`, `for="skill-query"`, `name="q" value="evidence"`, "1 of 2 skills match", "Find EVIDENCE safely &lt;script&gt;", "Clear search", "Role access", "Boss, Planner, Worker, Judge", strings.Repeat("a", 12), "demo-plugin", "Unfiltered plugin summary"} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %q", want)
			}
		}
		for _, bad := range []string{"<script>", "<code>beta</code>", "install-beta-cmd", "BODY-MUST-NOT-APPEAR", "unregistered-secret", "registry text is not", `action="/settings/skills" method="post"`} {
			if strings.Contains(body, bad) {
				t.Errorf("leaked %q", bad)
			}
		}
		// A match beyond the short preview is readable in a native disclosure.
		if b := c.do("GET", "/settings/skills?q=search-tail-marker", nil, session, nil).Body.String(); !strings.Contains(b, "1 of 2 skills match") || !strings.Contains(b, `<details class="skill-more"><summary>Read full description</summary>`) || !strings.Contains(b, "purpose search-tail-marker") {
			t.Fatal("full description not searchable or readable through disclosure")
		}
		if b := c.do("GET", "/settings/skills?q=BETA", nil, session, nil).Body.String(); !strings.Contains(b, "1 of 2 skills match") || !strings.Contains(b, "no description") {
			t.Fatal("name search / missing description failed")
		}
	}
	if w := c.do("HEAD", "/settings/skills?q=alpha", nil, "", nil); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal("HEAD", w.Code)
	}
	w := c.post("/settings/skills", url.Values{"csrf": {csrfToken(sess)}, "q": {"alpha"}, "op": {"install"}}, sess)
	if w.Code != http.StatusMethodNotAllowed || len(c.changes()) != 0 {
		t.Fatal("catalog accepted a mutation", w.Code)
	}
}

func TestSettingsSkillsNoMatchesAndEmptyRegistry(t *testing.T) {
	t.Parallel()
	c := catalogFixture(t)
	q := `<img src=x onerror=alert(1)>`
	body := c.do("GET", "/settings/skills?q="+url.QueryEscape(q), nil, "", nil).Body.String()
	for _, want := range []string{"0 of 2 skills match", "No skills match", "Try a shorter name", "Show all skills", "demo-plugin"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "<img") || strings.Contains(body, "No skill is registered") {
		t.Fatal("query unsafe or no matches reported as no registry")
	}
	catalogFile(t, filepath.Join(c.r.Env.Home, "kit", "skills.json"), `{"skills":[]}`)
	body = c.do("GET", "/settings/skills", nil, "", nil).Body.String()
	if !strings.Contains(body, "0 of 0 skills match") || !strings.Contains(body, "No skill is registered") || !strings.Contains(body, "pull request") {
		t.Fatal("empty registry lacks recovery")
	}
}

func TestSettingsSkillsRoleAccessUsesTemplatesAndOverlay(t *testing.T) {
	c := catalogFixture(t)
	s := c.h.(*obsServer)
	putRole := func(role, text string) {
		catalogFile(t, filepath.Join(c.r.Env.Home, "roles", "hivemill", role+".json.in"), text)
	}
	putRole("boss", `{"permissions":{"deny":["Skill"]}}`)
	putRole("task", `{"permissions":{"deny":["Skill(al*)"]}}`)
	putRole("planner", `{"permissions":{"deny":["Skill(beta)"]}}`)
	if got := skillRoles("alpha", s.skillRoleRules()); got != "Planner, Judge" {
		t.Fatal(got)
	}
	if got := skillRoles("beta", s.skillRoleRules()); got != "Worker, Judge" {
		t.Fatal(got)
	}
	catalogFile(t, GuardOverlayPath(c.r.Env.Home), `{"version":1,"deny":["Skill(alpha)"]}`)
	if got := skillRoles("alpha", s.skillRoleRules()); got != "None" {
		t.Fatal("overlay ignored", got)
	}
	putRole("task-judge", `broken`)
	if got := skillRoles("beta", s.skillRoleRules()); got != "Worker; unknown: Judge" {
		t.Fatal("invalid template claimed available", got)
	}
	catalogFile(t, GuardOverlayPath(c.r.Env.Home), `broken`)
	if got := skillRoles("beta", s.skillRoleRules()); !strings.Contains(got, "unknown: Boss, Planner, Worker, Judge") {
		t.Fatal("invalid overlay claimed available", got)
	}
}
