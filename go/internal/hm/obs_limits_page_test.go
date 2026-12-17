package hm

import (
	"regexp"
	"strings"
	"testing"
)

func TestObsLimitsPageListsEveryGroupReadOnly(t *testing.T) {
	h := obsFixtureHandler(t)
	code, body := obsGet(t, h, "/limits")
	if code != 200 {
		t.Fatalf("/limits: %d", code)
	}
	_, view, _ := strings.Cut(body, `<div class="view">`)
	for _, g := range limitDefs {
		for _, want := range []string{`<a href="#lim-` + g.id + `">` + g.name, `<h2 id="lim-` + g.id + `">` + g.name + `<span class="n">`} {
			if !strings.Contains(view, want) {
				t.Errorf("the page lacks %s", want)
			}
		}
		for _, d := range g.defs {
			if _, ok := Defaults[d.key]; ok && !strings.Contains(view, "<code>hivemill config "+d.key+" ") {
				t.Errorf("no row with the command for %s", d.key)
			}
		}
	}
	if n := strings.Count(view, `<th scope="row">`); n < 30 {
		t.Errorf("%d setting rows, want every setting of the build", n)
	}
	for _, want := range []string{"This page is read-only.", `<th scope="col" class="c-cmd">To change it</th>`,
		`<a href="/settings/limits" class="on" aria-current="page">Settings</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	// no control of any kind, in the shell too: the event filters do not apply to settings
	if m := regexp.MustCompile(`(?i)<(form|input|select|button|textarea)\b`).FindString(body); m != "" {
		t.Errorf("the Limits page has a control: %s", m)
	}
	if _, other := obsGet(t, h, "/machines"); !strings.Contains(other, `<a href="/settings/limits">Settings</a>`) {
		t.Error("the rail of another screen must lead directly to editable Settings")
	}
}

func TestObsLimitsPageMarksChangedAndNearAndWithholdsKeys(t *testing.T) {
	r, s := summaryRunner(t) // one working run, three waiting
	_ = s.SetCfg("task_budget_usd", "18")
	_ = s.SetCfg("max_concurrent", "1")
	_ = s.SetCfg("max_waiting", "30")
	for _, k := range []string{"alert_cmd", "backup_target", "otel_endpoint"} {
		_ = s.SetCfg(k, "WITHHELD-"+k)
	}
	body := pageBody(t, r, "/limits")
	for _, want := range []string{
		`<td class="val">$18<span class="chg">changed</span></td><td class="def">$5</td>`,
		`<h2 id="lim-money">Money<span class="n">7 settings, 1 changed</span></h2>`,
		`<a href="#lim-money">Money<span class="n">1 changed</span></a>`,
		`<progress max="100" value="100" class="is-near" aria-label="Sessions at one time: share of the limit used"></progress>1 working now <span class="warn">limit reached</span>`,
		`<code>hivemill config task_budget_usd 18</code>`,
		`<code>hivemill config task_total_budget_usd off</code>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if !regexp.MustCompile(`<progress max="100" value="\d+" aria-label="Runs waiting at one time: share of the limit used"></progress>\d+ waiting now</td>`).MatchString(body) {
		t.Error("a reading far from its limit has a meter and no warning")
	}
	for _, not := range []string{"WITHHELD", "alert_cmd", "backup_target", "otel_endpoint"} {
		if strings.Contains(body, not) {
			t.Errorf("the page shows %s, which is never served", not)
		}
	}
	for pct, want := range map[int]string{0: "", 79: "", 80: "near the limit", 99: "near the limit", 100: "limit reached"} {
		if got := (Setting{Pct: &pct}).Near(); got != want {
			t.Errorf("Near at %d%%: %q, want %q", pct, got, want)
		}
	}
}
