package hm

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// consoleChanges returns the console.change events so far.
func consoleChangeEvents(t *testing.T, c *consoleRig) []map[string]any {
	t.Helper()
	evs, _ := c.r.Log.Read()
	var out []map[string]any
	for _, e := range evs {
		if e.Event == "console.change" {
			out = append(out, e.Data)
		}
	}
	return out
}

// The keys the runner reads that no console page changes are listed read-only in Owner only, each with why. An
// address or a host name shows only whether it is set, and every POST of one is refused.
// The configured hub address is used only by the existing All factories navigation link.
func TestConsoleOwnerOnlyRestKeys(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	for k, v := range map[string]string{"obs_peers": "http://peer-a.example:7461", "obs_hub_url": "http://hub-a.example:7461",
		"otel_endpoint": "http://trace-a.example:4318", "machine_name": "box-a", "upstream_goal": "G-123"} {
		if err := c.sq.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.sq.SetFactoryCfg("red_main_freeze", "1"); err != nil {
		t.Fatal(err)
	}
	b := html.UnescapeString(c.do("GET", "/settings/limits", nil, sess, nil).Body.String())
	owner := b[strings.Index(b, `id="lim-owner"`):]
	for _, k := range []string{"judge_ci_gate", "red_main_freeze", "stale_policy", "upstream_goal", "machine_name", "boss_quote_ttl_s",
		"obs_port", "obs_hub_url", "obs_peers", "otel_endpoint"} {
		if !regexp.MustCompile(`(?s)<span class="lbl">` + k + `</span></div>\s*<div class="ctl">.*?</div>\s*<p class="help why">[^<]{20,}</p>`).MatchString(owner) {
			t.Errorf("Owner only has no explained row for %s", k)
		}
		if strings.Contains(b, `name="`+k+`"`) {
			t.Errorf("%s has a control", k)
		}
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"1"}}, sess)
		if w.Code != http.StatusForbidden {
			t.Errorf("POST %s: %d, want 403", k, w.Code)
		}
	}
	for _, v := range []string{"peer-a.example", "trace-a.example", "G-123"} {
		if strings.Contains(b, v) {
			t.Errorf("the page shows the hidden value %s", v)
		}
	}
	const hub = "http://hub-a.example:7461"
	const hubLink = `<a href="` + hub + `/all?theme=auto">All factories</a>`
	for _, page := range []string{b, html.UnescapeString(c.do("GET", "/settings/search?q=obs_hub_url", nil, sess, nil).Body.String())} {
		if strings.Count(page, hubLink) != 1 || strings.Count(page, "hub-a.example") != 1 || strings.Contains(strings.Replace(page, hubLink, "", 1), "hub-a.example") {
			t.Error("the hub address must appear exactly once, only in the All factories navigation link")
		}
	}
	if strings.Contains(owner, "hub-a.example") {
		t.Error("Owner only exposes the hub address")
	}
	api := c.do("GET", "/api/obs/v1/limits", nil, sess, nil)
	if api.Code != http.StatusOK || strings.Contains(api.Body.String(), "hub-a.example") {
		t.Error("limits JSON exposes the hub address or did not load")
	}
	// Search has no JSON endpoint; its actual result model contains keys,
	// labels and descriptions, never setting values.
	results, err := json.Marshal(searchSettings("obs_hub_url"))
	if err != nil || strings.Contains(string(results), "hub-a.example") {
		t.Error("settings search results expose the hub address")
	}
	for _, want := range []string{">pr</span>", ">behind_ok</span>", ">1</span>", ">1800</span>", ">7461</span>", ">box-a</span>"} {
		if !strings.Contains(owner, want) {
			t.Errorf("Owner only lacks the value %s", want)
		}
	}
	if c.sq.FactoryCfg("red_main_freeze") != "1" || c.sq.FactoryCfg("judge_ci_gate") != "" || c.sq.Cfg("obs_port") != Defaults["obs_port"] {
		t.Error("a refused POST changed a value")
	}
	if n := len(consoleChangeEvents(t, c)); n != 0 {
		t.Errorf("%d audit events after refusals", n)
	}
}

// The stuck thresholds only change what the board calls stuck: either way, within a week.
func TestConsoleStuckThresholds(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	b := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	for _, k := range []string{"obs_stuck_dispatched_min", "obs_stuck_gate_min", "obs_stuck_ci_min", "obs_stuck_judge_min", "obs_stuck_merge_min"} {
		if !strings.Contains(b, `name="`+k+`"`) {
			t.Errorf("no control for %s", k)
		}
	}
	if !strings.Contains(b, "Whole numbers from 1 to 10080.") {
		t.Error("the stuck thresholds do not state their bounds")
	}
	for _, v := range []string{"30", "600"} { // lower and raise
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "group": {"patience"}, "obs_stuck_ci_min": {v}}, sess)
		if w.Code != http.StatusSeeOther || c.sq.Cfg("obs_stuck_ci_min") != v {
			t.Fatalf("obs_stuck_ci_min=%s: %d, value %s", v, w.Code, c.sq.Cfg("obs_stuck_ci_min"))
		}
	}
	for _, v := range []string{"0", "10081", "x", "-5"} {
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "obs_stuck_ci_min": {v}}, sess)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-obs_stuck_ci_min"`) {
			t.Errorf("obs_stuck_ci_min=%s: %d", v, w.Code)
		}
	}
	if w := c.post("/settings/limits", url.Values{"obs_stuck_ci_min": {"40"}}, sess); w.Code != http.StatusForbidden {
		t.Errorf("no form token: %d, want 403", w.Code)
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "obs_stuck_ci_min": {"40"}}, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d, want 401", w.Code)
	}
	if c.sq.Cfg("obs_stuck_ci_min") != "600" {
		t.Errorf("a refused POST changed the value to %s", c.sq.Cfg("obs_stuck_ci_min"))
	}
	evs := consoleChangeEvents(t, c)
	if len(evs) != 2 || evs[0]["by"] != consoleBy || evs[0]["what"] != "obs_stuck_ci_min" || evs[0]["old"] != "45" || evs[0]["new"] != "30" ||
		evs[1]["old"] != "30" || evs[1]["new"] != "600" {
		t.Errorf("audit %v", evs)
	}
}

// Machine display names are display only: editable both ways, with each entry checked, and empty clears them.
func TestConsoleObsMachineLabels(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	b := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	if !strings.Contains(b, `name="obs_machine_labels"`) {
		t.Fatal("no control for obs_machine_labels")
	}
	post := func(v string) int {
		return c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "group": {"reports"}, "obs_machine_labels": {v}}, sess).Code
	}
	if code := post("box-a=Studio, box-b=Build box"); code != http.StatusSeeOther || c.sq.Cfg("obs_machine_labels") != "box-a=Studio, box-b=Build box" {
		t.Fatalf("set: %d, value %q", code, c.sq.Cfg("obs_machine_labels"))
	}
	if got := MachineLabels(c.sq.Cfg("obs_machine_labels")); got["box-a"] != "Studio" || got["box-b"] != "Build box" {
		t.Errorf("read back %v", got)
	}
	for _, v := range []string{"box-a", "box-a=", "=Studio", "bad name=X", "box-a=X,box-a=Y", "box-a=" + strings.Repeat("x", 41),
		"box-a=X,", "box-a=a\tb", strings.Repeat("m=x,", 65) + "m=x"} {
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "obs_machine_labels": {v}}, sess)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `id="e-obs_machine_labels"`) {
			t.Errorf("%q: %d", v, w.Code)
		}
	}
	if w := c.post("/settings/limits", url.Values{"obs_machine_labels": {"box-a=Other"}}, sess); w.Code != http.StatusForbidden {
		t.Errorf("no form token: %d, want 403", w.Code)
	}
	if code := post(""); code != http.StatusSeeOther || c.sq.Cfg("obs_machine_labels") != "" {
		t.Errorf("clear: %d, value %q", code, c.sq.Cfg("obs_machine_labels"))
	}
	evs := consoleChangeEvents(t, c)
	if len(evs) != 2 || evs[0]["what"] != "obs_machine_labels" || evs[0]["by"] != consoleBy || evs[0]["new"] != "box-a=Studio, box-b=Build box" ||
		evs[1]["old"] != "box-a=Studio, box-b=Build box" || evs[1]["new"] != "" {
		t.Errorf("audit %v", evs)
	}
}
