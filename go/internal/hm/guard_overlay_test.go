package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type renderedPerms struct {
	Permissions struct {
		Allow       []string `json:"allow"`
		Deny        []string `json:"deny"`
		Ask         []string `json:"ask"`
		DefaultMode string   `json:"defaultMode"`
	} `json:"permissions"`
	Hooks map[string]any `json:"hooks"`
}

func renderPerms(t *testing.T, e Env, role string) (renderedPerms, string) {
	t.Helper()
	p, err := RenderSettings(e, role)
	if err != nil {
		t.Fatalf("%s: %v", role, err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var rp renderedPerms
	if err := json.Unmarshal(b, &rp); err != nil {
		t.Fatalf("%s: %v", role, err)
	}
	return rp, string(b)
}

func overlayEnv(t *testing.T) Env {
	t.Helper()
	old := SelfBinary
	SelfBinary = func() (string, error) { return "/opt/hm/bin/hivemill", nil }
	t.Cleanup(func() { SelfBinary = old })
	return Env{Home: t.TempDir(), UserHome: t.TempDir()}
}

// An added deny rule is in the rendered settings of every role, after the template's own, with tokens substituted;
// allow, ask, defaultMode and the hooks are exactly as without the overlay.
func TestGuardOverlayDenyInEveryRole(t *testing.T) {
	e := overlayEnv(t)
	before := map[string]renderedPerms{}
	for _, r := range guardRoles {
		before[r[0]], _ = renderPerms(t, e, r[0])
	}
	for _, rule := range []string{"Bash(curl:*)", "Edit(/@FACTORY_LIVE_HOME@/private/**)", "WebFetch"} {
		added, err := AddGuardDeny(e.Home, rule)
		if err != nil || !added {
			t.Fatalf("add %s: %v %v", rule, added, err)
		}
	}
	if added, err := AddGuardDeny(e.Home, "Bash(curl:*)"); err != nil || added {
		t.Errorf("a second add of the same rule: %v %v, want no change", added, err)
	}
	want := []string{"Bash(curl:*)", "Edit(/" + e.Home + "/private/**)", "WebFetch"}
	for _, r := range guardRoles {
		got, text := renderPerms(t, e, r[0])
		b := before[r[0]]
		if !slices.Equal(got.Permissions.Allow, b.Permissions.Allow) || !slices.Equal(got.Permissions.Ask, b.Permissions.Ask) ||
			got.Permissions.DefaultMode != b.Permissions.DefaultMode {
			t.Errorf("%s: allow, ask or defaultMode changed", r[0])
		}
		if !slices.Equal(got.Permissions.Deny[:len(b.Permissions.Deny)], b.Permissions.Deny) {
			t.Errorf("%s: the template's deny entries changed", r[0])
		}
		if extra := got.Permissions.Deny[len(b.Permissions.Deny):]; !slices.Equal(extra, want) {
			t.Errorf("%s: added deny %q, want %q", r[0], extra, want)
		}
		hb, _ := json.Marshal(b.Hooks)
		hg, _ := json.Marshal(got.Hooks)
		if string(hb) != string(hg) {
			t.Errorf("%s: hooks changed", r[0])
		}
		if strings.Contains(text, "@FACTORY_") || strings.Contains(text, `<`) {
			t.Errorf("%s: a token or an HTML escape in the rendered settings", r[0])
		}
	}
	// the guard hook is still rewritten for a standalone home
	_, text := renderPerms(t, e, "task")
	if !strings.Contains(text, jsonInner(StandaloneGuardCommand("/opt/hm/bin/hivemill", e.Home))) {
		t.Error("the standalone guard hook is gone with the overlay")
	}
	// a clone machine's render (remoteSettings) still finds the shim it rewrites
	base := "/srv/remote/factory"
	rt, err := renderRole(e.Home, Env{Home: base, UserHome: "/srv/remote"}, "task")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rt, jsonInner("sh "+GuardShim(base)+" ")) || !strings.Contains(rt, `"Edit(/`+base+`/private/**)"`) {
		t.Error("the clone-machine render lost the guard shim or the overlay rule")
	}
	// the stable channel's render carries the rule too
	st, err := renderSettings(e, "task", "/opt/hm/stable/hivemill")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(st); !strings.Contains(string(b), `"Bash(curl:*)"`) {
		t.Error("the stable settings lack the overlay rule")
	}
}

// The overlay file is 0600 in a 0700 directory, and the merge reads only its deny list: an allow, ask, defaultMode or
// hooks key written into it by hand changes nothing.
func TestGuardOverlayOnlyAddsDeny(t *testing.T) {
	e := overlayEnv(t)
	before, plain := renderPerms(t, e, "task")
	if _, err := AddGuardDeny(e.Home, "Bash(nc:*)"); err != nil {
		t.Fatal(err)
	}
	p := GuardOverlayPath(e.Home)
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("overlay mode %v %v, want 0600", st, err)
	}
	if d, _ := os.Stat(filepath.Dir(p)); d.Mode().Perm() != 0o700 {
		t.Errorf("overlay dir mode %v, want 0700", d.Mode().Perm())
	}
	hostile := `{"version":1,"deny":["Bash(nc:*)"],"allow":["Bash(sudo:*)","Bash(*)"],"ask":["Bash(rm:*)"],
"defaultMode":"bypassPermissions","permissions":{"allow":["Bash(*)"],"deny":[]},"hooks":{},"disableAllHooks":true}`
	if err := os.WriteFile(p, []byte(hostile), 0o600); err != nil {
		t.Fatal(err)
	}
	got, text := renderPerms(t, e, "task")
	if !slices.Equal(got.Permissions.Allow, before.Permissions.Allow) || got.Permissions.DefaultMode != "" ||
		len(got.Permissions.Ask) != len(before.Permissions.Ask) {
		t.Errorf("the overlay loosened the settings: allow %d entries (want %d), defaultMode %q",
			len(got.Permissions.Allow), len(before.Permissions.Allow), got.Permissions.DefaultMode)
	}
	for _, d := range before.Permissions.Deny {
		if !slices.Contains(got.Permissions.Deny, d) {
			t.Errorf("template deny %s is gone", d)
		}
	}
	if strings.Contains(text, "disableAllHooks") || strings.Contains(text, "bypassPermissions") || len(got.Hooks) == 0 {
		t.Error("a key of the overlay file other than deny reached the settings")
	}
	// an empty overlay renders byte for byte as no overlay
	if err := os.WriteFile(p, []byte(`{"version":1,"deny":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, text := renderPerms(t, e, "task"); text != plain {
		t.Error("an empty overlay changed the rendered settings")
	}
}

// A damaged, unknown-version, bad-entry or symlinked overlay refuses the render: dropping the owner's rules silently
// would loosen the guard. AddGuardDeny never rewrites a damaged overlay.
func TestGuardOverlayFailsClosed(t *testing.T) {
	e := overlayEnv(t)
	p := GuardOverlayPath(e.Home)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	for name, body := range map[string]string{
		"damaged": `{"version":1,"deny":[`, "version": `{"version":2,"deny":["Bash(x:*)"]}`,
		"bad entry": `{"version":1,"deny":["Bash(x:*)\nAllow"]}`, "unknown token": `{"version":1,"deny":["Edit(@FACTORY_NOPE@)"]}`,
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := RenderSettings(e, "task"); err == nil {
			t.Errorf("%s overlay: the render went on", name)
		}
		if _, err := AddGuardDeny(e.Home, "Bash(y:*)"); err == nil {
			t.Errorf("%s overlay: AddGuardDeny rewrote it", name)
		}
		if b, _ := os.ReadFile(p); string(b) != body {
			t.Errorf("%s overlay changed", name)
		}
	}
	_ = os.Remove(p)
	target := filepath.Join(t.TempDir(), "x.json")
	_ = os.WriteFile(target, []byte(`{"version":1,"deny":["Bash(z:*)"]}`), 0o600)
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderSettings(e, "task"); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("symlinked overlay: %v, want a refusal", err)
	}
}

func TestCheckDenyRule(t *testing.T) {
	for _, ok := range []string{"Bash(curl:*)", "WebFetch", "Edit(/@FACTORY_LIVE_HOME@/x/**)", "mcp__github", "Read(~/.ssh/**)", "Bash(git push origin HEAD:main)"} {
		if err := CheckDenyRule(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", " Bash(x)", "bash(x)", "Bash(x)\n", "Bash(\x01)", "Bash()", "Bash(x", "B", "Edit(@FACTORY_HOME@)",
		strings.Repeat("A", 60), "Bash(" + strings.Repeat("x", 500) + ")"} {
		if err := CheckDenyRule(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
