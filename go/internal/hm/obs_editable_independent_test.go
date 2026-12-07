package hm

import (
	"net/url"
	"strconv"
	"testing"
)

func TestIndependentEditableLooseningAndStaleForms(t *testing.T) {
	t.Parallel()
	for _, x := range []struct{ path, key, old, next, op string }{
		{"/settings/guardrails", "max_day_pct", "10", "12", "lower"},
		{"/settings/guardrails", "usage_max_age_s", "600", "900", "lower"},
		{"/settings/guardrails", "usage_require_5h", "on", "off", "lower"},
		{"/settings/limits", "max_concurrent", "2", "3", ""},
		{"/settings/limits", "max_waiting", "10", "11", ""},
		{"/settings/limits", "waste_alert_usd", "3", "4", ""},
		{"/settings/limits", "waste_alert_pct", "30", "31", ""},
	} {
		t.Run(x.key, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			if err := c.sq.SetCfg(x.key, x.old); err != nil {
				t.Fatal(err)
			}
			f := url.Values{"csrf": {csrfToken(sess)}, x.key: {x.next}}
			if x.op != "" {
				f = url.Values{"csrf": {csrfToken(sess)}, "op": {x.op}, "key": {x.key}, "value": {x.next}, "confirm": {"yes"}}
			}
			w := c.post(x.path, f, sess)
			if w.Code < 400 || c.sq.Cfg(x.key) != x.old || len(consoleChangeKeys(t, c)) != 0 {
				t.Fatalf("loosening persisted: status=%d value=%s", w.Code, c.sq.Cfg(x.key))
			}
		})
	}
	for _, d := range notifyKeys {
		t.Run(d.key, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			old := c.sq.Cfg(d.key)
			n, _ := strconv.Atoi(old)
			if d.key == "idle_alert_min" && n == 0 {
				n = cfgInt(c.sq, "idle_alert_h") * 60
			}
			w := c.post("/settings/notifications", url.Values{"csrf": {csrfToken(sess)}, d.key: {strconv.Itoa(n + 1)}}, sess)
			if w.Code != 422 || c.sq.Cfg(d.key) != old {
				t.Fatalf("notification loosened: %d %s", w.Code, c.sq.Cfg(d.key))
			}
		})
	}
	c := newConsoleRig(t)
	sess := c.login()
	_ = c.sq.SetCfg("max_day_pct", "10")
	f := url.Values{"csrf": {csrfToken(sess)}, "op": {"lower"}, "key": {"max_day_pct"}, "value": {"8"}}
	if w := c.post("/settings/guardrails", f, sess); w.Code != 200 {
		t.Fatal(w.Code)
	}
	_ = c.sq.SetCfg("max_day_pct", "6")
	f.Set("confirm", "yes")
	if w := c.post("/settings/guardrails", f, sess); w.Code != 403 || c.sq.Cfg("max_day_pct") != "6" {
		t.Fatal("stale confirmation loosened a newer cap")
	}
}
func TestIndependentEditableDollarException(t *testing.T) {
	c := newConsoleRig(t)
	sess := c.login()
	for _, key := range []string{"waste_window_usd", "usd_per_pct", "waste_alert_usd_extra"} {
		old := c.sq.Cfg(key)
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, key: {"1"}}, sess)
		if w.Code != 403 || c.sq.Cfg(key) != old {
			t.Fatalf("reserved key %s admitted: %d", key, w.Code)
		}
	}
	_ = c.sq.SetCfg("waste_alert_usd", "3")
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "waste_alert_usd": {"2"}}, sess); w.Code != 303 || c.sq.Cfg("waste_alert_usd") != "2" {
		t.Fatal("exact allowed key failed")
	}
}
func TestIndependentEditableZeroCapacityCannotIncrease(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"max_concurrent", "max_waiting"} {
		t.Run(key, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			if err := c.sq.SetCfg(key, "0"); err != nil {
				t.Fatal(err)
			}
			w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, key: {"1"}}, sess)
			if w.Code != 422 || c.sq.Cfg(key) != "0" {
				t.Fatalf("zero cap loosened: status=%d %s=%s", w.Code, key, c.sq.Cfg(key))
			}
		})
	}
}
