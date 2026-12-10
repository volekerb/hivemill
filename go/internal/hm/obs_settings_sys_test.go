package hm

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// consoleEvents are the console.change events of the log.
func consoleEvents(t *testing.T, r *Runner) []Event {
	t.Helper()
	evs, err := r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	var out []Event
	for _, e := range evs {
		if e.Event == "console.change" {
			out = append(out, e)
		}
	}
	return out
}

func TestSettingsSysPagesRenderSignedInAndOut(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for _, p := range []string{"/settings/machines", "/settings/skills", "/settings/mcp"} {
		for _, signed := range []bool{false, true} {
			s := ""
			if signed {
				s = sess
			}
			w := c.do("GET", p, nil, s, nil)
			body := w.Body.String()
			if w.Code != http.StatusOK {
				t.Fatalf("%s signed=%v: %d", p, signed, w.Code)
			}
			if n := strings.Count(body, `aria-current="page"`); n != 1 {
				t.Errorf("%s: aria-current=page %d times, want 1", p, n)
			}
			if !strings.Contains(body, `href="/settings/limits" class="on" aria-current="page"`) {
				t.Errorf("%s: global Settings entry is not current", p)
			}
			if !strings.Contains(body, `<a href="`+p+`" aria-current="true">`) {
				t.Errorf("%s: its settings tab is not current", p)
			}
			for _, bad := range []string{"<script", "style="} {
				if strings.Contains(body, bad) {
					t.Errorf("%s: has %s", p, bad)
				}
			}
			hasForm := strings.Contains(body, `action="/settings/machines"`)
			if p == "/settings/machines" && hasForm != signed {
				t.Errorf("%s signed=%v: a write form shown=%v", p, signed, hasForm)
			}
			if !signed && !strings.Contains(body, "hivemill console login") {
				t.Errorf("%s: signed out without the sign-in hint", p)
			}
		}
	}
	// skills and mcp have no write route
	for _, p := range []string{"/settings/skills", "/settings/mcp"} {
		if w := c.post(p, url.Values{"csrf": {csrfToken(sess)}}, sess); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d, want 405", p, w.Code)
		}
	}
}

func TestSettingsMachineCapAuditedAndValidated(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	tok := csrfToken(sess)
	form := func(kv ...string) url.Values {
		v := url.Values{"csrf": {tok}, "op": {"cap"}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	// without a session, or from another origin, nothing changes
	if w := c.post("/settings/machines", form("max_concurrent", "1"), ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d, want 401", w.Code)
	}
	if w := c.do("POST", "/settings/machines", form("max_concurrent", "1"), sess, map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusForbidden {
		t.Errorf("cross-origin: %d, want 403", w.Code)
	}
	// a key outside the form is refused whole
	if w := c.post("/settings/machines", form("max_concurrent", "4", "model", "claude-x"), sess); w.Code != http.StatusForbidden {
		t.Errorf("foreign key: %d, want 403", w.Code)
	}
	// a bad value: 422, the error next to its field, nothing saved
	w := c.post("/settings/machines", form("max_concurrent", "two", "mem_floor_mb", "9000"), sess)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-max_concurrent"`) ||
		!strings.Contains(w.Body.String(), `value="two"`) {
		t.Fatalf("bad value: %d", w.Code)
	}
	if c.sq.Cfg("max_concurrent") != Defaults["max_concurrent"] || c.sq.Cfg("mem_floor_mb") != Defaults["mem_floor_mb"] {
		t.Error("a form with a bad value saved something")
	}
	// a memory floor only rises
	low := "100"
	if w := c.post("/settings/machines", form("mem_floor_mb", low), sess); w.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(w.Body.String(), "only tightens") {
		t.Errorf("lower floor: %d", w.Code)
	}
	if w := c.post("/settings/machines", form("machine_mem_floor_mb", "10"), sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("lower session-machine floor: %d", w.Code)
	}
	if n := len(consoleEvents(t, c.r)); n != 0 {
		t.Fatalf("%d console.change events after refused forms, want 0", n)
	}
	// a good value: saved through SetCfg, audited, 303 with a flash
	w = c.post("/settings/machines", form("max_concurrent", "1"), sess)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/settings/machines?saved=1") {
		t.Fatalf("save: %d %q", w.Code, w.Header().Get("Location"))
	}
	if got := c.sq.Cfg("max_concurrent"); got != "1" {
		t.Errorf("max_concurrent %q, want 1", got)
	}
	evs := consoleEvents(t, c.r)
	if len(evs) != 1 || evs[0].Data["what"] != "max_concurrent" || evs[0].Data["old"] != Defaults["max_concurrent"] ||
		evs[0].Data["new"] != "1" || evs[0].Data["by"] != consoleBy {
		t.Errorf("audit %+v", evs)
	}
	if body := c.do("GET", "/settings/machines?saved=1", nil, sess, nil).Body.String(); !strings.Contains(body, "Saved 1 change.") ||
		!strings.Contains(body, `<span class="src set" title="Set in the factory config (hivemill config)">config</span>`) {
		t.Error("no flash or config badge after the save")
	}

	// a label: one short line, for a registered machine only
	me := c.r.Machine()
	lf := url.Values{"csrf": {tok}, "op": {"label"}, "name": {me}, "label": {strings.Repeat("x", 41)}}
	if w := c.post("/settings/machines", lf, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("long label: %d", w.Code)
	}
	lf.Set("name", "ghost")
	lf.Set("label", "Desk")
	if w := c.post("/settings/machines", lf, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown machine: %d", w.Code)
	}
	lf.Set("name", me)
	if w := c.post("/settings/machines", lf, sess); w.Code != http.StatusSeeOther {
		t.Errorf("label: %d", w.Code)
	}
	if got := c.sq.Cfg(machineLabelKey + me); got != "Desk" {
		t.Errorf("label %q", got)
	}
	if evs := consoleEvents(t, c.r); len(evs) != 2 || evs[1].Data["what"] != machineLabelKey+me {
		t.Errorf("label audit %+v", evs)
	}
}

func TestSettingsMachinesSingleMachine(t *testing.T) {
	c := newConsoleRig(t)
	body := c.do("GET", "/settings/machines", nil, "", nil).Body.String()
	for _, want := range []string{">This machine <code class=\"mname\">", "Add a second machine", "hivemill machine add NAME --mode clone",
		"hivemill config session_machines local,NAME", "Memory floor, this machine"} {
		if !strings.Contains(body, want) {
			t.Errorf("single machine: no %q", want)
		}
	}
	for _, not := range []string{`class="smach"`, "Memory floor, session machines", "Stop placing sessions"} {
		if strings.Contains(body, not) {
			t.Errorf("single machine: has %q", not)
		}
	}
}

func TestSettingsMachinesPlacementConfirm(t *testing.T) {
	c := newConsoleRig(t)
	_ = c.sq.SetCfg("session_machines", "local,box-b")
	_ = c.sq.SetCfg("machine_box-c_mode", "clone")
	sess := c.login()
	body := c.do("GET", "/settings/machines", nil, sess, nil).Body.String()
	for _, want := range []string{`class="smach"`, `>box-b</a>`, `>box-c</a>`, "not listed", "Place sessions on box-c",
		"Stop placing sessions on box-b", "Memory floor, session machines", "Add a machine"} {
		if !strings.Contains(body, want) {
			t.Errorf("placement on: no %q", want)
		}
	}
	f := url.Values{"csrf": {csrfToken(sess)}, "op": {"unlist"}, "name": {"box-b"}}
	w := c.post("/settings/machines", f, sess)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<code>local,box-b</code>") ||
		!strings.Contains(w.Body.String(), "<code>local</code>") || !strings.Contains(w.Body.String(), `name="confirm" value="yes"`) {
		t.Fatalf("confirm step: %d", w.Code)
	}
	if c.sq.Cfg("session_machines") != "local,box-b" || len(consoleEvents(t, c.r)) != 0 {
		t.Fatal("the confirm step changed something")
	}
	f.Set("confirm", "yes")
	if w := c.post("/settings/machines", f, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", w.Code)
	}
	if got := c.sq.Cfg("session_machines"); got != "local" {
		t.Errorf("session_machines %q", got)
	}
	evs := consoleEvents(t, c.r)
	if len(evs) != 1 || evs[0].Data["what"] != "session_machines" || evs[0].Data["old"] != nil || evs[0].Data["new"] != nil {
		t.Errorf("audit %+v: want the name only", evs)
	}
	// a machine that was never set up cannot be listed
	f = url.Values{"csrf": {csrfToken(sess)}, "op": {"list"}, "name": {"ghost"}, "confirm": {"yes"}}
	if w := c.post("/settings/machines", f, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("list ghost: %d", w.Code)
	}
}

func TestSettingsSkillsInstallStateAgainstThePin(t *testing.T) {
	user := t.TempDir()
	pin := strings.Repeat("a", 40)
	e := skillEntry{Name: "alpha", Commit: pin, Path: "skills/alpha"}
	link := filepath.Join(user, ".claude", "skills", "alpha")
	share := filepath.Join(user, ".local", "share", "hivemill", "skills")
	_ = os.MkdirAll(filepath.Dir(link), 0o755)
	if st, _, _, _ := skillState(user, e); st != "Not installed" {
		t.Errorf("absent: %q", st)
	}
	at := filepath.Join(share, "alpha@"+pin[:12])
	_ = os.MkdirAll(filepath.Join(at, "skills", "alpha"), 0o755)
	_ = os.MkdirAll(filepath.Join(at, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(at, ".git", "HEAD"), []byte(pin+"\n"), 0o644)
	if err := os.Symlink(filepath.Join(at, "skills", "alpha"), link); err != nil {
		t.Fatal(err)
	}
	if st, tone, _, _ := skillState(user, e); st != "Installed at the pin" || tone != "ok" {
		t.Errorf("at the pin: %q %q", st, tone)
	}
	_ = os.WriteFile(filepath.Join(at, ".git", "HEAD"), []byte(strings.Repeat("b", 40)+"\n"), 0o644)
	if st, _, _, _ := skillState(user, e); st != "Checkout moved" {
		t.Errorf("moved checkout: %q", st)
	}
	old := filepath.Join(share, "alpha@cccccccccccc", "skills", "alpha")
	_ = os.MkdirAll(old, 0o755)
	_ = os.Remove(link)
	_ = os.Symlink(old, link)
	if st, _, why, other := skillState(user, e); st != "Another pin" || !other || !strings.Contains(why, "alpha@cccccccccccc") {
		t.Errorf("other pin: %q %q", st, why)
	}
	_ = os.Remove(link)
	_ = os.MkdirAll(link, 0o755)
	if st, _, _, _ := skillState(user, e); st != "Not at the pin" {
		t.Errorf("plain folder: %q", st)
	}

	// the page: licence from THIRD_PARTY.md, the install command for a skill that is missing
	c := newConsoleRig(t)
	home := c.r.Env.Home
	_ = os.MkdirAll(filepath.Join(home, "kit", "skills"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "kit", "skills.json"), []byte(`{"schemaVersion":1,"skills":[
{"name":"alpha","use_when":"task creates a user interface","repo":"https://github.com/someone/alpha","commit":"`+pin+`","path":"skills/alpha","license":"MIT","install":"install-alpha-cmd"}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(home, "kit", "skills", "THIRD_PARTY.md"), []byte("| Skill | Author (repository) | Pinned commit | Licence | Why |\n|---|---|---|---|---|\n| alpha | Someone (<https://github.com/someone/alpha>) | `"+pin+"` | Apache-2.0 | test |\n"), 0o644)
	body := c.do("GET", "/settings/skills", nil, "", nil).Body.String()
	for _, want := range []string{"<code>alpha</code>", ">Someone</a>", "Apache-2.0", ">THIRD_PARTY.md</span>", pin[:12], "Not installed", "<code>install-alpha-cmd</code>"} {
		if !strings.Contains(body, want) {
			t.Errorf("skills page: no %q", want)
		}
	}
	if strings.Contains(body, c.r.Env.UserHome) || strings.Contains(body, home) {
		t.Error("skills page shows an absolute home path")
	}
}

func TestSettingsMCPNeverRendersValues(t *testing.T) {
	c := newConsoleRig(t)
	home := c.r.Env.Home
	_ = os.MkdirAll(filepath.Join(home, "roles", "hivemill"), 0o755)
	// every zzv value is a marker that must never reach the page
	withUser := (&url.URL{Scheme: "https", User: url.UserPassword("u1", "zzv-pass"), Host: "mcp.example.com", Path: "/v1",
		RawQuery: "t=zzv-query", Fragment: "zzv-frag"}).String()
	tmpl := `{"env":{"ENABLE_CLAUDEAI_MCP_SERVERS":"false"},"mcpServers":{
"lookup":{"command":"/opt/tools/bin/lookup-mcp","args":["--flag=zzv-arg","--verbose"],"env":{"LOOKUP_TOKEN":"zzv-env"}},
"remote":{"type":"http","url":"` + withUser + `","headers":{"X-Note":"zzv-header"}}}}`
	_ = os.WriteFile(filepath.Join(home, "roles", "hivemill", "task.json.in"), []byte(tmpl), 0o644)
	repo := t.TempDir()
	_ = os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"projdb":{"command":"db-mcp","env":{"DB_NAME":"zzv-project"}}}}`), 0o644)
	_, _ = c.sq.db.Exec(`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`)
	if err := c.sq.AddProject(Project{ID: "demo", RepoPath: repo}); err != nil {
		t.Fatal(err)
	}
	// the page's claim: every launch is strict with an empty config (session.go)
	if src, err := os.ReadFile("session.go"); err != nil || !strings.Contains(string(src), "\"--strict-mcp-config\", \"--mcp-config\", `{\"mcpServers\":{}}`") {
		t.Error("session.go no longer launches with an empty strict MCP config: fix the MCP page")
	}
	body := c.do("GET", "/settings/mcp", nil, "", nil).Body.String()
	for _, want := range []string{"<code>lookup</code>", "<code>lookup-mcp</code>", "2 arguments", "LOOKUP_TOKEN", "<code>remote</code>",
		"https://mcp.example.com/v1", "X-Note", "<code>projdb</code>", "DB_NAME", "project demo: .mcp.json", "--strict-mcp-config", "Not loaded"} {
		if !strings.Contains(body, want) {
			t.Errorf("mcp page: no %q", want)
		}
	}
	for _, secret := range []string{"zzv", "/opt/tools", "u1:", repo} {
		if strings.Contains(body, secret) {
			t.Errorf("mcp page renders %q", secret)
		}
	}
}

// G-092: the machines, skills and MCP sections that are a bare head and a table are cards; forms keep their rows.
func TestSettingsSysTableSectionsAreCards(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for p, ids := range map[string][]string{
		"/settings/skills": {"sk-h", "rp-h", "kp-h"},
		"/settings/mcp":    {"mr-h"},
	} {
		body := c.do("GET", p, nil, sess, nil).Body.String()
		for _, id := range ids {
			if !strings.Contains(body, `<section class="card" aria-labelledby="`+id+`">`+"\n"+`<h2 id="`+id+`">`) {
				t.Errorf("%s: section %s is not a card with its head", p, id)
			}
		}
	}
	body := c.do("GET", "/settings/machines", nil, sess, nil).Body.String()
	if strings.Contains(body, `<section class="card" aria-labelledby="cap-h">`) || !strings.Contains(body, `action="/settings/machines" class="rows"`) {
		t.Error("/settings/machines: the capacity form keeps its rows and is not wrapped in a card")
	}
}
