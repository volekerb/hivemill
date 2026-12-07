package hm

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestSettingsRoutineControlsSaveAndAudit(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	changes := map[string]map[string]string{
		"local-ci":     {"local_ci_job_cpus": "3", "local_ci_job_mem_gb": "8", "local_ci_jobs_max": "4"},
		"planner":      {"planner_queue_min": "5", "planner_min_gap_s": "1800", "planner_ack_s": "1200", "planner_level_quiet_s": "7200", "planner_busy_max_s": "900"},
		"housekeeping": {"clean_attic_after_d": "7", "clean_tmp_pressure_pct": "90"},
		"runtime":      {"pass_interval_s": "120", "health_max_age_s": "240", "goal_token_tally_s": "300", "standby_check_days": "7"},
	}
	out := c.do("GET", "/settings/limits", nil, "", nil).Body.String()
	in := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	total := 0
	for group, values := range changes {
		f := url.Values{"csrf": {csrfToken(sess)}, "group": {group}}
		for k, v := range values {
			total++
			f.Set(k, v)
			if strings.Contains(out, `name="`+k+`"`) || !strings.Contains(in, `name="`+k+`"`) {
				t.Errorf("%s control has wrong sign-in visibility", k)
			}
		}
		w := c.post("/settings/limits", f, sess)
		if w.Code != 303 || !strings.HasSuffix(w.Header().Get("Location"), "#lim-"+group) {
			t.Fatalf("%s save: %d %s", group, w.Code, w.Body.String())
		}
		for k, v := range values {
			if c.r.Store.Cfg(k) != v {
				t.Errorf("%s not saved", k)
			}
		}
	}
	if len(c.changes()) != total {
		t.Fatalf("audit count %d want%d", len(c.changes()), total)
	}
	for _, e := range c.changes() {
		if e["by"] != "owner-ui" || e["new"] == nil || e["old"] == nil {
			t.Errorf("audit missing values: %v", e)
		}
	}
	// The exact timer exception must not remove the session, origin or CSRF gate.
	for _, x := range []struct {
		sess, origin, csrf string
		code               int
	}{{"", consoleOrigin, csrfToken(sess), 401}, {sess, "https://example.invalid", csrfToken(sess), 403}, {sess, consoleOrigin, "wrong", 403}} {
		w := c.do("POST", "/settings/limits", url.Values{"csrf": {x.csrf}, "goal_token_tally_s": {"600"}}, x.sess, map[string]string{"Origin": x.origin})
		if w.Code != x.code || c.r.Store.Cfg("goal_token_tally_s") != "300" || len(c.changes()) != total {
			t.Errorf("write gate %d", w.Code)
		}
	}
}

func TestSettingsRoutineBoundsRejectWholeForm(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		k        string
		min, max int
	}{
		{"local_ci_job_cpus", 1, 256}, {"local_ci_job_mem_gb", 1, 1024}, {"local_ci_jobs_max", 1, 64},
		{"planner_queue_min", 1, 100}, {"planner_min_gap_s", 60, 86400}, {"planner_ack_s", 60, 86400}, {"planner_level_quiet_s", 60, 604800}, {"planner_busy_max_s", 60, 86400},
		{"clean_attic_after_d", 1, 3650}, {"clean_tmp_pressure_pct", 1, 100}, {"pass_interval_s", 10, 600}, {"health_max_age_s", 30, 86400}, {"goal_token_tally_s", 60, 86400}, {"standby_check_days", 1, 30},
		{"worktree_keep_h", 1, 87600}, {"transcript_keep_d", 1, 3650}, {"backup_keep", 1, 1000}, {"disk_trim_pct", 1, 100}, {"go_cache_max_gb", 1, 1024}, {"clean_every_min", 1, 1440},
	} {
		for _, v := range []string{"-1", "1.5", "garbage", strconv.Itoa(tc.max + 1)} {
			t.Run(tc.k+"="+v, func(t *testing.T) {
				c := newConsoleRig(t)
				sess := c.login()
				old := c.r.Store.Cfg(tc.k)
				f := url.Values{"csrf": {csrfToken(sess)}, "max_waiting": {"21"}, tc.k: {v}}
				w := c.post("/settings/limits", f, sess)
				if w.Code != 422 || !strings.Contains(w.Body.String(), `aria-invalid="true"`) || c.r.Store.Cfg(tc.k) != old || c.r.Store.Cfg("max_waiting") != "20" || len(c.changes()) != 0 {
					t.Fatalf("invalid form partially saved: %d", w.Code)
				}
			})
		}
		if tc.min > 1 {
			t.Run(tc.k+" under minimum", func(t *testing.T) {
				c := newConsoleRig(t)
				sess := c.login()
				if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, tc.k: {strconv.Itoa(tc.min - 1)}}, sess); w.Code != 422 {
					t.Fatalf("below minimum: %d", w.Code)
				}
			})
		}
	}
}

func TestSettingsRoutineTighteningAndDisabledSemantics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		k, old, next string
		code         int
	}{
		{"local_ci_job_cpus", "2", "1", 422}, {"local_ci_job_mem_gb", "4", "3", 422}, {"local_ci_jobs_max", "6", "7", 422},
		{"planner_min_gap_s", "900", "600", 422}, {"planner_level_quiet_s", "3600", "0", 422}, {"planner_level_quiet_s", "0", "60", 303},
		{"planner_busy_max_s", "1800", "0", 422}, {"planner_busy_max_s", "0", "900", 303},
		{"health_max_age_s", "300", "301", 422}, {"standby_check_days", "30", "0", 422}, {"standby_check_days", "0", "7", 303},
		{"clean_attic_after_d", "3", "2", 422}, {"clean_attic_after_d", "3", "off", 303}, {"clean_attic_after_d", "off", "30", 422},
		{"clean_tmp_pressure_pct", "80", "79", 422}, {"clean_tmp_pressure_pct", "80", "off", 303}, {"clean_tmp_pressure_pct", "off", "90", 422},
		{"disk_trim_pct", "80", "79", 422}, {"worktree_keep_h", "24", "23", 422}, {"transcript_keep_d", "30", "29", 422}, {"backup_keep", "7", "6", 422},
		{"go_cache_max_gb", "12", "11", 422}, {"go_cache_max_gb", "12", "0", 303}, {"go_cache_max_gb", "0", "20", 422},
		{"goal_token_tally_s", "0", "300", 303}, {"goal_token_tally_s", "300", "0", 303}, {"planner_queue_min", "3", "0", 303},
		{"clean_every_min", "60", "off", 303}, {"clean_every_min", "off", "60", 303},
		{"health_max_age_s", "unreadable", "100", 422}, {"local_ci_job_cpus", "unreadable", "3", 422},
	} {
		t.Run(tc.k+" "+tc.old+" to "+tc.next, func(t *testing.T) {
			c := newConsoleRig(t)
			sess := c.login()
			if err := c.sq.SetCfg(tc.k, tc.old); err != nil {
				t.Fatal(err)
			}
			w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, tc.k: {tc.next}}, sess)
			if w.Code != tc.code {
				t.Fatalf("status %d want %d: %s", w.Code, tc.code, w.Body.String())
			}
			want := tc.old
			n := 0
			if tc.code == 303 {
				want = tc.next
				n = 1
			}
			if c.r.Store.Cfg(tc.k) != want || len(c.changes()) != n {
				t.Fatal("wrong stored value or audit")
			}
		})
	}
}

func TestSettingsRoutineUsesEffectiveLegacyPlannerGap(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	if _, err := c.sq.db.Exec(`INSERT INTO hm_config(key,value) VALUES(?,?)`, "planner_wake_gap_s", "3600"); err != nil {
		t.Fatal(err)
	}
	b := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	if !strings.Contains(b, `name="planner_min_gap_s" value="3600"`) {
		t.Fatal("legacy effective gap not displayed")
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "planner_min_gap_s": {"1800"}}, sess); w.Code != 422 {
		t.Fatal("legacy throttle loosened")
	}
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "planner_min_gap_s": {"7200"}}, sess); w.Code != 303 {
		t.Fatal("legacy throttle could not tighten")
	}
	if c.r.plannerMinGap() != 7200 || len(c.changes()) != 1 || c.changes()[0]["old"] != "3600" {
		t.Fatal("effective value or audit wrong")
	}
	// An already-open form must compare against a subsequently tightened value.
	c.sq.SetCfg("planner_min_gap_s", "10000")
	if w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, "planner_min_gap_s": {"9000"}}, sess); w.Code != 422 || c.r.plannerMinGap() != 10000 {
		t.Fatal("stale form loosened throttle")
	}
}

func TestSettingsRoutineKeepsOwnerAndSecretKeysReadOnly(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	b := c.do("GET", "/settings/limits", nil, sess, nil).Body.String()
	for _, k := range []string{"task_workflows", "task_workflow_agents", "task_goal", "task_goal_turns", "goal_token_secret", "api_token", "weekly_budget_usd", "usage_max_age_s", "alert_cmd"} {
		if strings.Contains(b, `name="`+k+`"`) {
			t.Errorf("reserved control %s", k)
		}
		w := c.post("/settings/limits", url.Values{"csrf": {csrfToken(sess)}, k: {"2"}, "goal_token_tally_s": {"600"}}, sess)
		if w.Code != 403 || c.r.Store.Cfg("goal_token_tally_s") != "0" || len(c.changes()) != 0 {
			t.Errorf("reserved key accepted: %s %d", k, w.Code)
		}
	}
	if !strings.Contains(b, "Read-only: changes the task execution limit") {
		t.Error("workflow reason missing")
	}
	n := c.do("GET", "/settings/notifications", nil, sess, nil).Body.String()
	if !strings.Contains(n, "scheduled by the installed system timer") {
		t.Error("digest reason missing")
	}
}
