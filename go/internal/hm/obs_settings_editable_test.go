package hm

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// consoleChangeKeys are the keys of the console.change events so far, in order.
func consoleChangeKeys(t *testing.T, c *consoleRig) []string {
	t.Helper()
	evs, _ := c.r.Log.Read()
	var out []string
	for _, e := range evs {
		if e.Event == "console.change" {
			out = append(out, e.Data["what"].(string))
		}
	}
	return out
}

// The usage-hold keys on Guardrails only tighten, each through the confirm step.
func TestSettingsGuardrailsUsageTightenOnly(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	post := func(kv ...string) *httptest.ResponseRecorder {
		f := url.Values{"csrf": {csrf}, "op": {"lower"}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return c.post("/settings/guardrails", f, sess)
	}
	_ = c.sq.SetCfg("usage_require_5h", "off")
	b := c.do("GET", "/settings/guardrails", nil, sess, nil).Body.String()
	for _, want := range []string{`<label for="f-max_day_pct">Daily usage cap</label>`, `<label for="f-usage_max_age_s">`,
		">Set</button>", ">Turn on</button>", "status line", "300 to 3600"} {
		if !strings.Contains(b, want) {
			t.Errorf("guardrails page lacks %q", want)
		}
	}

	// max_day_pct: off -> 10 needs the confirm step, then saves; 8 lowers; 12 and clearing are refused
	if w := post("key", "max_day_pct", "value", "10"); w.Code != 200 || !strings.Contains(w.Body.String(), `name="confirm" value="yes"`) || c.sq.Cfg("max_day_pct") != "" {
		t.Fatalf("set daily cap without confirm: %d, value %q", w.Code, c.sq.Cfg("max_day_pct"))
	}
	if w := post("key", "max_day_pct", "value", "10", "confirm", "yes"); w.Code != http.StatusSeeOther || c.sq.Cfg("max_day_pct") != "10" {
		t.Fatalf("set daily cap: %d, value %q", w.Code, c.sq.Cfg("max_day_pct"))
	}
	if w := post("key", "max_day_pct", "value", "8", "confirm", "yes"); w.Code != http.StatusSeeOther || c.sq.Cfg("max_day_pct") != "8" {
		t.Fatalf("lower daily cap: %d, value %q", w.Code, c.sq.Cfg("max_day_pct"))
	}
	for _, v := range []string{"12", "", "off"} {
		if w := post("key", "max_day_pct", "value", v, "confirm", "yes"); w.Code != http.StatusForbidden || c.sq.Cfg("max_day_pct") != "8" {
			t.Errorf("daily cap to %q: %d, value %q", v, w.Code, c.sq.Cfg("max_day_pct"))
		}
	}
	for _, v := range []string{"0", "x", "101", "2.5"} {
		if w := post("key", "max_day_pct", "value", v, "confirm", "yes"); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-max_day_pct"`) {
			t.Errorf("daily cap %q: %d", v, w.Code)
		}
	}

	// usage_max_age_s: lower only, 300..3600
	if w := post("key", "usage_max_age_s", "value", "300", "confirm", "yes"); w.Code != http.StatusSeeOther || c.sq.Cfg("usage_max_age_s") != "300" {
		t.Fatalf("lower reading age: %d, value %q", w.Code, c.sq.Cfg("usage_max_age_s"))
	}
	if w := post("key", "usage_max_age_s", "value", "600", "confirm", "yes"); w.Code != http.StatusForbidden {
		t.Errorf("raise reading age: %d", w.Code)
	}
	for _, v := range []string{"299", "3601", "x"} {
		if w := post("key", "usage_max_age_s", "value", v, "confirm", "yes"); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("reading age %q: %d", v, w.Code)
		}
	}

	// usage_require_5h: off -> on only
	if w := post("key", "usage_require_5h", "value", "on"); w.Code != 200 || !strings.Contains(w.Body.String(), "Require the 5-hour reading?") {
		t.Fatalf("turn on without confirm: %d", w.Code)
	}
	if w := post("key", "usage_require_5h", "value", "on", "confirm", "yes"); w.Code != http.StatusSeeOther || c.sq.Cfg("usage_require_5h") != "on" {
		t.Fatalf("turn on: %d, value %q", w.Code, c.sq.Cfg("usage_require_5h"))
	}
	if w := post("key", "usage_require_5h", "value", "off", "confirm", "yes"); w.Code != http.StatusForbidden || c.sq.Cfg("usage_require_5h") != "on" {
		t.Errorf("turn off: %d", w.Code)
	}
	if b := c.do("GET", "/settings/guardrails", nil, sess, nil).Body.String(); strings.Contains(b, ">Turn on</button>") {
		t.Error("the turn-on form shows while the check is on")
	}
	got := strings.Join(consoleChangeKeys(t, c), ",")
	if got != "max_day_pct,max_day_pct,usage_max_age_s,usage_require_5h" {
		t.Errorf("audited %s", got)
	}
}

// Notification intervals: at most a day, and only shorter than they are.
func TestSettingsNotificationsOnlyShorten(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	for k, v := range map[string]string{"alert_every_s": "7200", "blocker_alert_s": "86401", "ask_alert_h": "25", "idle_alert_h": "3", "idle_alert_min": "0", "ci_timeout_s": "59"} {
		w := c.post("/settings/notifications", url.Values{"csrf": {csrf}, k: {v}}, sess)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-`+k+`"`) || c.sq.Cfg(k) != Defaults[k] {
			t.Errorf("%s=%s: %d, value %s", k, v, w.Code, c.sq.Cfg(k))
		}
	}
	if w := c.post("/settings/notifications", url.Values{"csrf": {csrf}, "alert_every_s": {"7200"}}, sess); !strings.Contains(w.Body.String(), "only shortens") {
		t.Error("a raise does not say why it is refused")
	}
	// idle_alert_min 0 (use the hours) compares as hours: from 0 with 2 h, 90 minutes shortens it
	_ = c.sq.SetCfg("idle_alert_min", "0")
	if w := c.post("/settings/notifications", url.Values{"csrf": {csrf}, "idle_alert_min": {"90"}, "ci_timeout_s": {"1800"}}, sess); w.Code != http.StatusSeeOther ||
		c.sq.Cfg("idle_alert_min") != "90" || c.sq.Cfg("ci_timeout_s") != "1800" {
		t.Fatalf("shorten: %d", w.Code)
	}
	if b := c.do("GET", "/settings/notifications", nil, sess, nil).Body.String(); !strings.Contains(b, "only lowers here") || !strings.Contains(b, "86400") {
		t.Error("the intervals do not state their bounds")
	}
}

// Sessions and waiting runs only decrease from the UI: a raise adds cost.
func TestConsoleCapacityOnlyDecreases(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	for _, k := range []string{"max_concurrent", "max_waiting"} {
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"50"}}, sess)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "only tightens") || c.sq.Cfg(k) != Defaults[k] {
			t.Errorf("raise %s: %d", k, w.Code)
		}
	}
	if w := c.post("/settings/machines", url.Values{"csrf": {csrfToken(sess)}, "op": {"cap"}, "max_concurrent": {"9"}}, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("raise on Machines: %d", w.Code)
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "max_waiting": {"10"}}, sess); w.Code != http.StatusSeeOther || c.sq.Cfg("max_waiting") != "10" {
		t.Errorf("lower max_waiting: %d", w.Code)
	}
}

// The Display and reports group: a name, banner thresholds, the waste report and the Herdr labels.
func TestConsoleReportsGroup(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	b := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	for _, k := range []string{"obs_label", "obs_banner_polling_pct", "obs_banner_rounds_pct", "obs_banner_stage_pct", "waste_every_min",
		"waste_window_h", "waste_held_h", "waste_alert_usd", "waste_alert_pct", "herdr_spaces"} {
		if !strings.Contains(b, `name="`+k+`"`) {
			t.Errorf("Limits has no control for %s", k)
		}
	}
	if !strings.Contains(b, `id="lim-reports"`) || strings.Contains(b, `name="waste_window_usd"`) || strings.Contains(b, `name="usd_per_pct"`) {
		t.Error("the reports group is missing, or shows a reserved key")
	}
	good := url.Values{"csrf": {csrfToken(sess)}, "group": {"reports"}, "obs_label": {"Workshop"}, "obs_banner_polling_pct": {"35"},
		"waste_every_min": {"0"}, "waste_window_h": {"6"}, "waste_alert_usd": {"3"}, "waste_alert_pct": {"30"}, "herdr_spaces": {"off"}}
	if w := c.post("/settings/limits", good, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("save reports: %d %s", w.Code, w.Body.String())
	}
	for k, v := range map[string]string{"obs_label": "Workshop", "obs_banner_polling_pct": "35", "waste_every_min": "0", "waste_window_h": "6",
		"waste_alert_usd": "3", "waste_alert_pct": "30", "herdr_spaces": "off"} {
		if c.sq.Cfg(k) != v {
			t.Errorf("%s = %q, want %q", k, c.sq.Cfg(k), v)
		}
	}
	for k, v := range map[string]string{"obs_label": strings.Repeat("x", 41), "herdr_spaces": "maybe", "obs_banner_stage_pct": "0",
		"waste_alert_usd": "4", "waste_alert_pct": "31", "waste_held_h": "169"} {
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {v}}, sess)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-`+k+`"`) {
			t.Errorf("%s=%q: %d", k, v, w.Code)
		}
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "obs_label": {"a\nb"}}, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("two-line label: %d", w.Code)
	}
	for _, k := range []string{"waste_window_usd", "usd_per_pct"} {
		if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"1"}}, sess); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", k, w.Code)
		}
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "obs_label": {""}}, sess); w.Code != http.StatusSeeOther || c.sq.Cfg("obs_label") != "" {
		t.Errorf("clear the name: %d", w.Code)
	}
}

// A decrease-only key whose current value is 0 is at its tightest (a hold, no retries, no rounds): any raise from it
// loosens and is refused, on Limits and on Machines. run_max_working_min 0/off means no limit, so any limit tightens.
// A current value that does not parse refuses every change.
func TestConsoleZeroIsTightestForDecreaseOnly(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"max_concurrent", "max_waiting", "retry_max", "resume_max", "judge_rounds_max", "ci_rounds_max", "gate_max_blocks"} {
		c := newConsoleRig(t)
		sess := c.login()
		if err := c.sq.SetCfg(k, "0"); err != nil {
			t.Fatal(err)
		}
		if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"1"}}, sess); w.Code != http.StatusUnprocessableEntity || c.sq.Cfg(k) != "0" {
			t.Errorf("Limits %s 0 -> 1: %d, value %s", k, w.Code, c.sq.Cfg(k))
		}
		if k == "max_concurrent" {
			w := c.post("/settings/machines", url.Values{"csrf": {csrfToken(sess)}, "op": {"cap"}, k: {"1"}}, sess)
			if w.Code != http.StatusUnprocessableEntity || c.sq.Cfg(k) != "0" {
				t.Errorf("Machines %s 0 -> 1: %d, value %s", k, w.Code, c.sq.Cfg(k))
			}
		}
		if n := len(consoleChangeKeys(t, c)); n != 0 {
			t.Errorf("%s: %d audit events after refusals", k, n)
		}
	}
	c := newConsoleRig(t)
	sess := c.login()
	for _, old := range []string{"off", "0"} {
		_ = c.sq.SetCfg("run_max_working_min", old)
		if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "run_max_working_min": {"120"}}, sess); w.Code != http.StatusSeeOther || c.sq.Cfg("run_max_working_min") != "120" {
			t.Errorf("run_max_working_min %s -> 120: %d", old, w.Code)
		}
	}
	for _, k := range []string{"max_waiting", "mem_floor_mb"} {
		_ = c.sq.SetCfg(k, "lots")
		if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"5"}}, sess); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "could not be verified") {
			t.Errorf("%s from a malformed value: %d", k, w.Code)
		}
	}
	_ = c.sq.SetCfg("mem_floor_mb", "lots")
	if w := c.post("/settings/machines", url.Values{"csrf": {csrfToken(sess)}, "op": {"cap"}, "mem_floor_mb": {"5"}}, sess); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("Machines floor from a malformed value: %d", w.Code)
	}
}

// TestObsEditableScreens writes the signed-in Limits, Guardrails and Notifications pages of the demo fixture, light
// and dark at 1440px and at 390px, when OBS_SHOTS and CHROME are set.
func TestObsEditableScreens(t *testing.T) {
	dir, chrome := os.Getenv("OBS_SHOTS"), os.Getenv("CHROME")
	if dir == "" || chrome == "" {
		t.Skip("OBS_SHOTS and CHROME are not set")
	}
	demo := shotDemo(t)
	srv := httptest.NewServer(&shotServer{h: demo.h, sess: demo.login()})
	defer srv.Close()
	for _, p := range []struct{ name, path, tall string }{
		{"settings-limits", "/settings/limits#lim-reports", "6400"},
		{"settings-guardrails-stops", "/settings/guardrails#g-stops", "5200"},
		{"settings-notifications-intervals", "/settings/notifications#n-int", "2600"},
	} {
		for _, v := range []struct{ suffix, theme, size string }{
			{"light-desktop", "light", "1440," + p.tall}, {"dark-desktop", "dark", "1440," + p.tall}, {"light-phone", "light", "390," + p.tall},
			{"dark-phone", "dark", "390," + p.tall}} {
			out := filepath.Join(dir, p.name+"-"+v.suffix+".png")
			path, frag, _ := strings.Cut(p.path, "#")
			u := srv.URL + path + "?theme=" + v.theme + "#" + frag
			if b, err := exec.Command(chrome, "--headless", "--no-sandbox", "--hide-scrollbars", "--window-size="+v.size, "--screenshot="+out, u).CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", out, err, b)
			}
		}
	}
}
