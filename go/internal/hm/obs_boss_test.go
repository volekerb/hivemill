package hm

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The boss is on when unset, so stopping it is a change from on, not from off.
func TestBossStopAuditsOldOn(t *testing.T) {
	t.Parallel()
	r, sq, _ := plannerRunner(t, "")
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	c := &consoleRig{t: t, r: r, sq: sq, h: h}
	sess := c.login()
	stop := url.Values{"csrf": {csrfToken(sess)}, "who": {BossName}, "op": {"stop"}}
	if w := c.post("/settings/agents/session", stop, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("stop: %d %s", w.Code, w.Body.String())
	}
	if ch := c.changes(); len(ch) != 1 || ch[0]["old"] != "on" || ch[0]["new"] != "off" {
		t.Fatalf("audit %v", ch)
	}
}

func TestBossStateAgrees(t *testing.T) {
	t.Parallel()
	live := []Terminal{{Name: BossName, State: "live"}}
	for _, tc := range []struct {
		name         string
		meta, cfg    map[string]string
		terms        []Terminal
		noHC         bool
		text, reason string
	}{
		// meta boss unset counts as on
		{name: "running", terms: live, text: "Running", reason: "live in the Herdr tab"},
		{name: "running while off", meta: map[string]string{"boss": "off"}, terms: live, text: "Running", reason: "turned off"},
		{name: "off", meta: map[string]string{"boss": "off"}, text: "Off", reason: "Nothing starts it"},
		{name: "not running", text: "Not running", reason: "next pass"},
		{name: "lost", meta: map[string]string{"boss_lost": "zz-test-time"}, text: "Not running", reason: "Lost since zz-test-time"},
		{name: "trust prompt", meta: map[string]string{"boss_trust": "1"}, text: "Not running", reason: "trust prompt"},
		{name: "skipped", meta: map[string]string{"boss_skip": "zz-test skip"}, text: "Not running", reason: "zz-test skip"},
		{name: "not configured", cfg: map[string]string{"boss_effort": "turbo"}, text: "Not configured", reason: "boss_effort"},
		{name: "unknown", noHC: true, text: "Unknown", reason: "cannot list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, sq, f := plannerRunner(t, "")
			f.terms = tc.terms
			if tc.noHC {
				r.Tools.HC = func(...string) (int, string, string) { return 1, "", "zz-test" }
			}
			for k, v := range tc.meta {
				if err := sq.SetMeta(k, v); err != nil {
					t.Fatal(err)
				}
			}
			for k, v := range tc.cfg {
				if err := sq.SetCfg(k, v); err != nil {
					t.Fatal(err)
				}
			}
			h, err := r.ObsHandler()
			if err != nil {
				t.Fatal(err)
			}
			c := &consoleRig{t: t, r: r, sq: sq, h: h}
			// between is the text of body after the first from and before the next to.
			between := func(body, from, to string) string {
				_, rest, ok := strings.Cut(body, from)
				got, _, ok2 := strings.Cut(rest, to)
				if !ok || !ok2 {
					t.Fatalf("no %q ... %q in the page", from, to)
				}
				return html.UnescapeString(got)
			}
			chip := func(s string) string { return s[strings.LastIndex(s, ">")+1:] }
			home := c.do("GET", "/", nil, "", nil).Body.String()
			set := c.do("GET", "/settings/agents", nil, "", nil).Body.String()
			_, boss, _ := strings.Cut(set, `id="agent-boss"`)

			onHome := chip(between(home, "<dt>Boss</dt><dd><span ", "</span>"))
			onSettings := chip(between(boss, "<span ", "</span>"))
			value := between(boss, `<span class="val">`, "</span>")
			if onHome != tc.text || onSettings != tc.text || value != tc.text {
				t.Errorf("Home %q, Settings %q and %q, want %q", onHome, onSettings, value, tc.text)
			}
			why := between(home, `<p class="note">Boss: `, "</p>")
			help := between(boss, `<span class="lbl">Session</span><span class="help">`, "</span>")
			if why != help || !strings.Contains(why, tc.reason) {
				t.Errorf("reason: Home %q, Settings %q, want both with %q", why, help, tc.reason)
			}
		})
	}
}
