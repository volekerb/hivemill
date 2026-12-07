package hm

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestSettingsTimingControlsAndWriteGuard(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	out := c.do("GET", "/settings/review", nil, "", nil).Body.String()
	in := c.do("GET", "/settings/review", nil, sess, nil).Body.String()
	for _, k := range []string{"local_ci_timeout_s", "ci_poll_s", "ci_queue_max_min", "merge_train", "merge_refresh_max", "stale_pr_min"} {
		if strings.Contains(out, `name="`+k+`"`) || !strings.Contains(in, `name="`+k+`"`) {
			t.Errorf("%s must be editable only when signed in", k)
		}
	}
	for _, k := range []string{"gate_wait_s", "ci_timeout_s"} {
		if strings.Contains(in, `name="`+k+`"`) {
			t.Errorf("reference %s has a control", k)
		}
	}
	if !strings.Contains(in, "Legacy setting: the current runner does not read it.") || !strings.Contains(in, `href="/settings/notifications#f-ci_timeout_s"`) {
		t.Error("legacy and existing-editor explanations missing")
	}
	base := url.Values{"group": {"timing"}, "ci_poll_s": {"30"}, "csrf": {csrfToken(sess)}}
	for _, x := range []struct {
		name, sess, origin, csrf string
		code                     int
	}{
		{"signed out", "", consoleOrigin, csrfToken(sess), 401},
		{"wrong origin", sess, "https://example.invalid", csrfToken(sess), 403},
		{"wrong token", sess, consoleOrigin, "wrong", 403},
	} {
		f := url.Values{}
		for k, v := range base {
			f[k] = append([]string(nil), v...)
		}
		f.Set("csrf", x.csrf)
		w := c.do("POST", "/settings/review", f, x.sess, map[string]string{"Origin": x.origin})
		if w.Code != x.code {
			t.Errorf("%s: %d", x.name, w.Code)
		}
	}
	if c.r.Store.Cfg("ci_poll_s") != "60" || len(c.changes()) != 0 {
		t.Error("refused write changed config or audit")
	}
}

func TestSettingsTimingSavesAndAuditsEffectiveKeys(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	f := url.Values{"group": {"timing"}, "csrf": {csrfToken(sess)}, "local_ci_timeout_s": {"1800"}, "ci_poll_s": {"30"}, "ci_queue_max_min": {"20"}, "merge_train": {"2"}, "merge_refresh_max": {"2"}, "stale_pr_min": {"120"}}
	w := c.post("/settings/review", f, sess)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/review#rv-timing" {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	for k, v := range f {
		if k != "csrf" && k != "group" && c.r.Store.Cfg(k) != v[0] {
			t.Errorf("%s not persisted", k)
		}
	}
	ch := c.changes()
	if len(ch) != 6 {
		t.Fatalf("audit: %d", len(ch))
	}
	for _, e := range ch {
		if e["by"] != "owner-ui" || e["new"] != f.Get(e["what"].(string)) {
			t.Errorf("wrong audit: %v", e)
		}
	}
}

func TestSettingsTimingRejectsInvalidAndLooserFormsAtomically(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		key      string
		min, max int
		looser   string
	}{
		{"local_ci_timeout_s", 60, 86400, "3601"}, {"ci_poll_s", 30, 3600, ""}, {"ci_queue_max_min", 1, 1440, "41"},
		{"merge_train", 1, 20, "4"}, {"merge_refresh_max", 1, 100, "5"}, {"stale_pr_min", 1, 10080, ""},
	} {
		values := []string{"off", "1.5", "garbage", strconv.Itoa(tc.min - 1), strconv.Itoa(tc.max + 1)}
		if tc.looser != "" {
			values = append(values, tc.looser)
		}
		for _, v := range values {
			t.Run(tc.key+"="+v, func(t *testing.T) {
				c := newConsoleRig(t)
				sess := c.login()
				f := url.Values{"group": {"timing"}, "csrf": {csrfToken(sess)}, "stale_pr_min": {"100"}}
				f.Set(tc.key, v)
				w := c.post("/settings/review", f, sess)
				if w.Code != 422 || !strings.Contains(w.Body.String(), `aria-invalid="true"`) {
					t.Fatalf("invalid: %d", w.Code)
				}
				if c.r.Store.Cfg(tc.key) != Defaults[tc.key] || c.r.Store.Cfg("stale_pr_min") != Defaults["stale_pr_min"] || len(c.changes()) != 0 {
					t.Error("invalid form partially saved")
				}
			})
		}
	}
	c := newConsoleRig(t)
	sess := c.login()
	for _, key := range []string{"gate_wait_s", "ci_timeout_s", "auto_revert", "weekly_budget_usd"} {
		w := c.post("/settings/review", url.Values{"group": {"timing"}, "csrf": {csrfToken(sess)}, key: {"1"}, "ci_poll_s": {"30"}}, sess)
		if w.Code != 403 || c.r.Store.Cfg("ci_poll_s") != "60" {
			t.Errorf("smuggled %s accepted", key)
		}
	}
}

func TestSettingsTimingRechecksCurrentLimit(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	c.sq.SetCfg("merge_train", "1")
	f := url.Values{"group": {"timing"}, "csrf": {csrfToken(sess)}, "merge_train": {"2"}}
	if w := c.post("/settings/review", f, sess); w.Code != 422 || c.r.Store.Cfg("merge_train") != "1" {
		t.Fatal("stale form loosened new limit")
	}
	c.sq.SetCfg("merge_train", "unreadable")
	if w := c.post("/settings/review", f, sess); w.Code != 422 || len(c.changes()) != 0 {
		t.Fatal("unknown current limit did not fail closed")
	}
}

func TestSettingsDuplicateValuesLinkToEditors(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for _, cookie := range []string{"", sess} {
		b := c.do("GET", "/settings/limits", nil, cookie, nil).Body.String()
		for _, want := range []string{`href="/settings/agents#agent-task"`, `href="/settings/agents#agent-planner"`, `href="/settings/machines#mach-h"`, `href="/settings/review#rv-merge"`, `href="/settings/guardrails#g-stops"`} {
			if !strings.Contains(b, want) {
				t.Errorf("Limits missing %s", want)
			}
		}
	}
	if len(c.changes()) != 0 {
		t.Error("viewing editor links wrote settings")
	}
}
