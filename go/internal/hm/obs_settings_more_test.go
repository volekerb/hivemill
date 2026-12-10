package hm

import (
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var settingsMorePages = []string{"/settings/guardrails", "/settings/keys", "/settings/notifications"}

// fakeKeychain is the security CLI in tests: an in-memory keychain that records every call.
type fakeKeychain struct {
	items map[string]string
	calls [][]string
	stdin []string
	rc    int // forced exit code, 0 = behave
}

func (f *fakeKeychain) Run(stdin string, args ...string) (string, int) {
	f.calls = append(f.calls, args)
	f.stdin = append(f.stdin, stdin)
	if f.rc != 0 {
		return "", f.rc
	}
	if len(args) == 1 && args[0] == "-i" {
		m := regexp.MustCompile(`^add-generic-password -U -s hivemill -a (\S+) -X ([0-9a-f]+)\n$`).FindStringSubmatch(stdin)
		if m == nil {
			return "", 2
		}
		v, _ := hex.DecodeString(m[2])
		f.items[m[1]] = string(v)
		return "", 0
	}
	name := ""
	for i, a := range args {
		if a == "-a" && i+1 < len(args) {
			name = args[i+1]
		}
	}
	v, ok := f.items[name]
	switch args[0] {
	case "find-generic-password":
		if !ok {
			return "", 44
		}
		if args[len(args)-1] == "-w" {
			return v + "\n", 0
		}
		return `    "acct"<blob>="` + name + `"` + "\n" + `    "mdat"<timedate>=0x3230 "20261205101500Z\000"` + "\n", 0
	case "delete-generic-password":
		if !ok {
			return "", 44
		}
		delete(f.items, name)
		return "password has been deleted.\n", 0
	}
	return "", 1
}

func useFileStore(t *testing.T) {
	t.Helper()
	old := NewSecretStore
	NewSecretStore = func(e Env) SecretStore { return fileStore{dir: SecretDir(e.UserHome)} }
	t.Cleanup(func() { NewSecretStore = old })
}

// assertNoLeak fails when the sentinel appears anywhere the console writes: the response, its headers and cookies,
// the event log, the alerts log and the console's state files.
func assertNoLeak(t *testing.T, c *consoleRig, w interface {
	Header() http.Header
}, body, sentinel string) {
	t.Helper()
	if strings.Contains(body, sentinel) {
		t.Errorf("the value is in the HTML")
	}
	for k, v := range w.Header() {
		if strings.Contains(strings.Join(v, " "), sentinel) {
			t.Errorf("the value is in header %s", k)
		}
	}
	_ = filepath.Walk(c.r.Env.Home, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || info.Size() > 8<<20 {
			return nil
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), sentinel) {
			t.Errorf("the value is in %s", strings.TrimPrefix(p, c.r.Env.Home))
		}
		return nil
	})
}

func TestSettingsMorePagesRender(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for _, signed := range []string{"", sess} {
		for _, p := range settingsMorePages {
			w := c.do("GET", p, nil, signed, nil)
			body := w.Body.String()
			if w.Code != 200 {
				t.Fatalf("%s: %d", p, w.Code)
			}
			if strings.Count(body, `aria-current="page"`) != 1 || strings.Count(body, `aria-current="true"`) != 1 {
				t.Errorf("%s: want one current sidebar entry and one current tab", p)
			}
			if strings.Contains(strings.ToLower(body), "<script") || regexp.MustCompile(`\sstyle=`).MatchString(body) {
				t.Errorf("%s: a script or a style attribute", p)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s: not no-store", p)
			}
			if (signed != "") != strings.Contains(body, `name="csrf"`) {
				t.Errorf("%s signed=%v: forms shown to the wrong reader", p, signed != "")
			}
		}
	}
	// PUT and DELETE stay refused on the new pages
	for _, p := range settingsMorePages {
		if w := c.do("PUT", p, url.Values{"x": {"1"}}, sess, map[string]string{"Origin": consoleOrigin}); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("PUT %s: %d", p, w.Code)
		}
		if w := c.post(p, url.Values{"op": {"deny"}}, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("POST %s without a session: %d, want 401", p, w.Code)
		}
	}
}

func TestSettingsGuardrailsShowsEffectiveGuard(t *testing.T) {
	c := newConsoleRig(t)
	// a guard export with paths and repos that must not reach the page
	_ = os.MkdirAll(filepath.Join(c.r.Env.Home, "run"), 0o700)
	exp := `{"version":1,"generated_at":"` + time.Now().UTC().Format("2006-01-02T15:04:05+00:00") + `","config":{"public_text_repos":"acme/secret-repo","frozen_repos":"","scrub_terms_file":"/srv/demo-user/terms.txt","test_sandbox":"1","factory_remote_url":"git@example.invalid:x.git"},"agent_goals":{"a":"G-1"},"lead_goals":{},"task_worktrees":{"T-1":"/srv/demo-user/wt/T-1"}}`
	_ = os.WriteFile(filepath.Join(c.r.Env.Home, "run", "guard-export.json"), []byte(exp), 0o600)
	_, body := obsGet(t, c.h, "/settings/guardrails")
	for _, want := range []string{"Permission mode per role", "<code>auto</code>", "Bash(sudo:*)", "Bash(gh pr merge:*)", "&lt;live home&gt;",
		"Privilege and containers", "Allow rules", "Fresh: written", "Task worktrees", "Usage stops", "95%", "Network rules", ".local/go",
		"Stop at 5-hour usage"} {
		if !strings.Contains(body, want) {
			t.Errorf("guardrails page lacks %q", want)
		}
	}
	for _, leak := range []string{"secret-repo", "/srv/demo-user", "example.invalid", c.r.Env.Home, "@FACTORY_LIVE_HOME@/db"} {
		if strings.Contains(body, leak) {
			t.Errorf("guardrails page shows %q", leak)
		}
	}
	if strings.Contains(body, `name="op" value="lower"`) {
		t.Error("the lower form shows without sign-in")
	}
}

// The only edits are tightening ones; every removal, allow or raise is refused with the owner's message and changes
// nothing.
func TestSettingsGuardrailsRefusesLoosening(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	_ = c.sq.SetCfg("max_seven_day_pct", "90")
	for name, f := range map[string]url.Values{
		"add an allow":           {"op": {"allow"}, "rule": {"Bash(sudo:*)"}},
		"remove a deny":          {"op": {"remove"}, "rule": {"Bash(sudo:*)"}},
		"delete a deny":          {"op": {"delete"}, "rule": {"Bash(gh pr merge:*)"}},
		"an allow field on deny": {"op": {"deny"}, "rule": {"Bash(nc:*)"}, "allow": {"Bash(*)"}, "confirm": {"yes"}},
		"a defaultMode field":    {"op": {"deny"}, "rule": {"Bash(nc:*)"}, "defaultMode": {"bypassPermissions"}, "confirm": {"yes"}},
		"raise a stop":           {"op": {"lower"}, "key": {"max_seven_day_pct"}, "value": {"99"}, "confirm": {"yes"}},
		"lower the halt":         {"op": {"lower"}, "key": {"usage_halt_pct"}, "value": {"50"}, "confirm": {"yes"}},
		"another key":            {"op": {"lower"}, "key": {"retry_max"}, "value": {"0"}, "confirm": {"yes"}},
		"no op":                  {"rule": {"Bash(nc:*)"}},
	} {
		f.Set("csrf", csrf)
		w := c.post("/settings/guardrails", f, sess)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), guardLoosenMsg) {
			t.Errorf("%s: %d %q, want 403 with the owner's message", name, w.Code, w.Body.String())
		}
	}
	if _, err := os.Stat(GuardOverlayPath(c.r.Env.Home)); err == nil {
		t.Error("a refused form wrote the overlay")
	}
	if v := c.sq.Cfg("max_seven_day_pct"); v != "90" {
		t.Errorf("max_seven_day_pct %s after refused forms", v)
	}
	evs, _ := c.r.Log.Read()
	for _, e := range evs {
		if e.Event == "console.change" {
			t.Errorf("a refused form was audited: %v", e.Data)
		}
	}
}

func TestSettingsGuardrailsAddDenyAndLowerStop(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	old := SelfBinary
	SelfBinary = func() (string, error) { return "/opt/hm/bin/hivemill", nil }
	t.Cleanup(func() { SelfBinary = old })
	// the first POST is the confirm step: nothing written yet
	w := c.post("/settings/guardrails", url.Values{"csrf": {csrf}, "op": {"deny"}, "rule": {"Bash(curl:*)"}}, sess)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Add deny rule?") || !strings.Contains(w.Body.String(), `name="confirm" value="yes"`) {
		t.Fatalf("deny without confirm: %d", w.Code)
	}
	if _, err := os.Stat(GuardOverlayPath(c.r.Env.Home)); err == nil {
		t.Fatal("the confirm step wrote the overlay")
	}
	w = c.post("/settings/guardrails", url.Values{"csrf": {csrf}, "op": {"deny"}, "rule": {"Bash(curl:*)"}, "confirm": {"yes"}}, sess)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/guardrails" {
		t.Fatalf("deny confirmed: %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, r := range guardRoles {
		rp, _ := renderPerms(t, c.r.Env, r[0])
		if !strings.Contains(strings.Join(rp.Permissions.Deny, "\n"), "Bash(curl:*)") {
			t.Errorf("%s: the added deny is not in its settings", r[0])
		}
	}
	if st, _ := os.Stat(GuardOverlayPath(c.r.Env.Home)); st.Mode().Perm() != 0o600 {
		t.Errorf("overlay mode %v", st.Mode().Perm())
	}
	// the flash shows once, then the page lists the rule as added here
	var flash *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == settingsFlashCookie {
			flash = ck
		}
	}
	if flash == nil {
		t.Fatal("no flash cookie")
	}
	req := c.do("GET", "/settings/guardrails", nil, sess, map[string]string{"Cookie": settingsFlashCookie + "=" + flash.Value})
	if b := req.Body.String(); !strings.Contains(b, "Deny rule added") || !strings.Contains(b, "added here") {
		t.Error("no flash or no added-here badge after the add")
	}
	// a bad rule shows its error under the field, writes nothing more
	w = c.post("/settings/guardrails", url.Values{"csrf": {csrf}, "op": {"deny"}, "rule": {"rm -rf"}}, sess)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-rule"`) {
		t.Errorf("bad rule: %d", w.Code)
	}
	// lowering a stop: confirm restates old and new, then Store.SetCfg and the audit
	_ = c.sq.SetCfg("max_five_hour_pct", "92")
	w = c.post("/settings/guardrails", url.Values{"csrf": {csrf}, "op": {"lower"}, "key": {"max_five_hour_pct"}, "value": {"80"}}, sess)
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "92%") || !strings.Contains(b, "80%") || c.sq.Cfg("max_five_hour_pct") != "92" {
		t.Fatalf("lower without confirm: %d, value %s", w.Code, c.sq.Cfg("max_five_hour_pct"))
	}
	w = c.post("/settings/guardrails", url.Values{"csrf": {csrf}, "op": {"lower"}, "key": {"max_five_hour_pct"}, "value": {"80"}, "confirm": {"yes"}}, sess)
	if w.Code != http.StatusSeeOther || c.sq.Cfg("max_five_hour_pct") != "80" {
		t.Fatalf("lower confirmed: %d, value %s", w.Code, c.sq.Cfg("max_five_hour_pct"))
	}
	for _, bad := range []string{"0", "x", "-5", "101"} {
		w = c.post("/settings/guardrails", url.Values{"csrf": {csrf}, "op": {"lower"}, "key": {"max_five_hour_pct"}, "value": {bad}, "confirm": {"yes"}}, sess)
		if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusForbidden || c.sq.Cfg("max_five_hour_pct") != "80" {
			t.Errorf("lower to %q: %d, value %s", bad, w.Code, c.sq.Cfg("max_five_hour_pct"))
		}
	}
	audited := map[string]bool{}
	evs, _ := c.r.Log.Read()
	for _, e := range evs {
		if e.Event == "console.change" {
			audited[e.Data["what"].(string)] = true
		}
	}
	if !audited["guard deny"] || !audited["max_five_hour_pct"] {
		t.Errorf("audit %v, want guard deny and max_five_hour_pct", audited)
	}
}

func TestSecretNames(t *testing.T) {
	for _, ok := range []string{"GH_TOKEN", "a", "asc.key-id_2", strings.Repeat("x", 64)} {
		if err := CheckSecretName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", ".hidden", "-rf", "a/b", "../x", "a b", "a\nb", "ключ", strings.Repeat("x", 65), "a;b", "$X"} {
		if err := CheckSecretName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The keychain store never puts the value in argv: it goes hex-encoded on stdin to `security -i`.
func TestKeychainStoreKeepsValueOffArgv(t *testing.T) {
	f := &fakeKeychain{items: map[string]string{}}
	k := keychainStore{cli: f}
	val := "tok-SENTINEL-41b2 with space"
	if err := k.Set("GH_TOKEN", val); err != nil {
		t.Fatal(err)
	}
	for i, a := range f.calls {
		if strings.Contains(strings.Join(a, " "), "SENTINEL") || strings.Contains(f.stdin[i], "SENTINEL") {
			t.Errorf("call %d carries the raw value: %q", i, a)
		}
	}
	if len(f.calls) != 1 || f.calls[0][0] != "-i" {
		t.Errorf("set calls %q, want security -i", f.calls)
	}
	if got, err := k.Get("GH_TOKEN"); err != nil || got != val {
		t.Errorf("get: %q %v", got, err)
	}
	in, err := k.Info("GH_TOKEN")
	if err != nil || !in.Set || in.Changed.Format("2006-01-02 15:04") != "2026-12-05 10:15" {
		t.Errorf("info %+v %v", in, err)
	}
	if err := k.Delete("GH_TOKEN"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Get("GH_TOKEN"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("after delete: %v", err)
	}
	if in, _ := k.Info("GH_TOKEN"); in.Set {
		t.Error("deleted secret still set")
	}
	f.rc = 51
	if err := k.Set("GH_TOKEN", val); err == nil || strings.Contains(err.Error(), "SENTINEL") || strings.Contains(err.Error(), hex.EncodeToString([]byte(val))) {
		t.Errorf("a keychain error: %v", err)
	}
	if err := k.Set("../x", val); err == nil {
		t.Error("a bad name reached the keychain")
	}
}

func TestFileStoreModes(t *testing.T) {
	uh := t.TempDir()
	f := fileStore{dir: SecretDir(uh)}
	if err := f.Set("API_KEY", "v1-SENTINEL"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(SecretDir(uh), "API_KEY"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("secret file %v %v, want 0600", st, err)
	}
	if d, _ := os.Stat(SecretDir(uh)); d.Mode().Perm() != 0o700 {
		t.Errorf("secrets dir %v, want 0700", d.Mode().Perm())
	}
	if err := f.Set("API_KEY", "v2"); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.Get("API_KEY"); v != "v2" {
		t.Errorf("replace: %q", v)
	}
	// a looser file is not read; a symlink is refused
	_ = os.Chmod(filepath.Join(SecretDir(uh), "API_KEY"), 0o644)
	if _, err := f.Get("API_KEY"); err == nil {
		t.Error("a 0644 secret file was read")
	}
	_ = os.Symlink("/etc/hostname", filepath.Join(SecretDir(uh), "LINK"))
	if _, err := f.Get("LINK"); err == nil {
		t.Error("a symlinked secret was read")
	}
	if err := f.Set("LINK", "x"); err == nil {
		t.Error("a symlinked secret was overwritten")
	}
	for _, v := range []string{"", "two\nlines", "nul\x00", strings.Repeat("x", secretMaxLen+1)} {
		if err := f.Set("OK", v); err == nil {
			t.Errorf("value %q accepted", truncate(v, 20))
		}
	}
}

// Setting a secret through the page: write-only, never in the HTML, the audit, the logs or the state files; the
// stored file is 0600; SecretGet reads it back for later consumers.
func TestSettingsKeysValueNeverShown(t *testing.T) {
	useFileStore(t)
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	const sentinel = "ghp_SENTINEL_9f3a77c1d2"
	if w := c.do("GET", "/settings/keys", nil, "", nil); strings.Contains(w.Body.String(), "GitHub token") {
		t.Error("the secret list shows without sign-in")
	}
	w := c.post("/settings/keys", url.Values{"csrf": {csrf}, "op": {"set"}, "name": {"GH_TOKEN"}, "value": {sentinel}}, sess)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/keys" {
		t.Fatalf("set: %d %s", w.Code, w.Body.String())
	}
	assertNoLeak(t, c, w, w.Body.String(), sentinel)
	for _, ck := range w.Result().Cookies() {
		if strings.Contains(ck.Value, "SENTINEL") {
			t.Error("the value is in a cookie")
		}
	}
	p := filepath.Join(SecretDir(c.r.Env.UserHome), "GH_TOKEN")
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("secret file %v %v", st, err)
	}
	if v, err := c.r.Env.SecretGet("GH_TOKEN"); err != nil || v != sentinel {
		t.Errorf("SecretGet: %v", err)
	}
	g := c.do("GET", "/settings/keys", nil, sess, nil)
	body := g.Body.String()
	assertNoLeak(t, c, g, body, sentinel)
	if !strings.Contains(body, "<code>GH_TOKEN</code>") || !strings.Contains(body, `type="password"`) {
		t.Error("the stored name or the password input is missing")
	}
	if regexp.MustCompile(`type="password"[^>]*value=`).MatchString(body) || regexp.MustCompile(`value="[^"]*"[^>]*type="password"`).MatchString(body) {
		t.Error("the password input has a value attribute")
	}
	// an error re-render never echoes the value
	w = c.post("/settings/keys", url.Values{"csrf": {csrf}, "op": {"set"}, "name": {"../bad"}, "value": {sentinel + "2"}}, sess)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad name: %d", w.Code)
	}
	assertNoLeak(t, c, w, w.Body.String(), sentinel)
	if strings.Contains(w.Body.String(), "../bad") {
		t.Error("a refused name is echoed")
	}
	// the audit names the secret only
	evs, _ := c.r.Log.Read()
	n := 0
	for _, e := range evs {
		if e.Event == "console.change" && e.Data["what"] == "secret GH_TOKEN" {
			n++
			if _, has := e.Data["new"]; has {
				t.Errorf("the audit carries a value field: %v", e.Data)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d audit events for the set, want 1", n)
	}
	a := c.do("GET", "/settings/audit", nil, sess, nil)
	if !strings.Contains(a.Body.String(), "secret GH_TOKEN") || !strings.Contains(a.Body.String(), "value not logged") {
		t.Error("the audit page does not list the secret by name only")
	}
}

func TestSettingsKeysDeleteNeedsConfirm(t *testing.T) {
	useFileStore(t)
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	if err := SetSecret(c.r.Env, "OLD_KEY", "x-value-123", time.Now()); err != nil {
		t.Fatal(err)
	}
	w := c.post("/settings/keys", url.Values{"csrf": {csrf}, "op": {"delete"}, "name": {"OLD_KEY"}}, sess)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Delete secret OLD_KEY?") || !strings.Contains(w.Body.String(), "btn danger") {
		t.Fatalf("delete without confirm: %d", w.Code)
	}
	if _, err := c.r.Env.SecretGet("OLD_KEY"); err != nil {
		t.Fatal("the confirm step deleted the secret")
	}
	w = c.post("/settings/keys", url.Values{"csrf": {csrf}, "op": {"delete"}, "name": {"OLD_KEY"}, "confirm": {"yes"}}, sess)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("delete confirmed: %d", w.Code)
	}
	if _, err := c.r.Env.SecretGet("OLD_KEY"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("after delete: %v", err)
	}
	if names := SecretNames(c.r.Env); len(names) != 0 {
		t.Errorf("index still lists %v", names)
	}
	if w := c.post("/settings/keys", url.Values{"csrf": {csrf}, "op": {"delete"}, "name": {".."}, "confirm": {"yes"}}, sess); w.Code != http.StatusBadRequest {
		t.Errorf("delete of ..: %d", w.Code)
	}
	if st, err := os.Stat(secretIndexPath(c.r.Env)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("index file %v %v, want 0600", st, err)
	}
}

func TestSettingsNotifications(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	const topic = "TOPICSENTINEL0123456789"
	_ = os.MkdirAll(filepath.Join(c.r.Env.UserHome, ".config", "factory"), 0o700)
	_ = os.WriteFile(filepath.Join(c.r.Env.UserHome, ".config", "factory", "ntfy-topic"), []byte(topic+"\n"), 0o600)
	_ = c.sq.SetCfg("alert_cmd", "curl -d @- https://CMDSENTINEL.invalid")
	w := c.do("GET", "/settings/notifications", nil, sess, nil)
	b := w.Body.String()
	if strings.Contains(b, "TOPICSENTINEL") || strings.Contains(b, "CMDSENTINEL") {
		t.Error("the ntfy topic or alert_cmd is rendered")
	}
	for _, want := range []string{"hivemill runner is down", "alert_every_s", "Morning digest", "07:30", "Slack", "later", "GitHub"} {
		if !strings.Contains(b, want) {
			t.Errorf("notifications page lacks %q", want)
		}
	}
	w = c.post("/settings/notifications", url.Values{"csrf": {csrf}, "alert_every_s": {"1800"}, "ask_alert_h": {"1"}}, sess)
	if w.Code != http.StatusSeeOther || c.sq.Cfg("alert_every_s") != "1800" {
		t.Fatalf("save: %d %s", w.Code, c.sq.Cfg("alert_every_s"))
	}
	w = c.post("/settings/notifications", url.Values{"csrf": {csrf}, "alert_every_s": {"5"}, "blocker_alert_s": {"900"}}, sess)
	if w.Code != http.StatusUnprocessableEntity || c.sq.Cfg("blocker_alert_s") == "900" || !strings.Contains(w.Body.String(), `id="e-alert_every_s"`) {
		t.Errorf("all or nothing: %d, blocker_alert_s %s", w.Code, c.sq.Cfg("blocker_alert_s"))
	}
	for _, k := range []string{"alert_cmd", "max_seven_day_pct", "nope"} {
		if w := c.post("/settings/notifications", url.Values{"csrf": {csrf}, k: {"1"}}, sess); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", k, w.Code)
		}
	}
	if strings.Contains(c.sq.Cfg("alert_cmd"), "CMDSENTINEL") == false {
		t.Error("alert_cmd changed")
	}
}

// G-092: the guardrails, keys and notifications sections that are a bare head and a table are cards; the form
// sections keep their .rows look and still post.
func TestSettingsMoreTableSectionsAreCards(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for p, ids := range map[string][]string{
		"/settings/guardrails":    {"g-modes", "g-deny", "g-allow"},
		"/settings/keys":          {"k-factory"},
		"/settings/notifications": {"n-ev", "n-int2"},
	} {
		body := c.do("GET", p, nil, sess, nil).Body.String()
		for _, id := range ids {
			if !strings.Contains(body, `<section class="card" aria-labelledby="`+id+`">`+"\n"+`<h2 id="`+id+`">`) {
				t.Errorf("%s: section %s is not a card with its head", p, id)
			}
		}
		if strings.Contains(body, `<section class="card" aria-labelledby="g-add">`) || strings.Contains(body, `<section class="card" aria-labelledby="n-int">`) {
			t.Errorf("%s: a form section is wrapped again", p)
		}
	}
}
