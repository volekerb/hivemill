package hm

import (
	"fmt"
	"strconv"
	"strings"
)

// routineRule preserves each runner's disabled-value semantics. A disabled
// watchdog/retention is unbounded; a disabled throttle has no minimum delay.
type routineRule struct {
	consoleNumberRule
	zero, off, disabledHigh bool
}

var routineRules = map[string]routineRule{
	"local_ci_job_cpus":      {consoleNumberRule{1, 256, "up"}, false, false, false},
	"local_ci_job_mem_gb":    {consoleNumberRule{1, 1024, "up"}, false, false, false},
	"local_ci_jobs_max":      {consoleNumberRule{1, 64, "down"}, false, false, false},
	"planner_queue_min":      {consoleNumberRule{1, 100, "either"}, true, false, false},
	"planner_min_gap_s":      {consoleNumberRule{60, 86400, "up"}, true, false, false},
	"planner_ack_s":          {consoleNumberRule{60, 86400, "either"}, false, false, false},
	"planner_level_quiet_s":  {consoleNumberRule{60, 604800, "up"}, true, false, false},
	"planner_busy_max_s":     {consoleNumberRule{60, 86400, "down"}, true, false, true},
	"clean_attic_after_d":    {consoleNumberRule{1, 3650, "up"}, false, true, true},
	"spec_defect_grace":      {consoleNumberRule{1, 720, "either"}, true, true, false},
	"clean_tmp_pressure_pct": {consoleNumberRule{1, 100, "up"}, true, true, true},
	"pass_interval_s":        {consoleNumberRule{10, 600, "either"}, false, false, false},
	"standby_check_days":     {consoleNumberRule{1, 30, "down"}, true, false, true},
	"health_max_age_s":       {consoleNumberRule{30, 86400, "down"}, false, false, false},
	"goal_token_tally_s":     {consoleNumberRule{60, 86400, "either"}, true, false, false},
	"worktree_keep_h":        {consoleNumberRule{1, 87600, "up"}, false, false, false},
	"transcript_keep_d":      {consoleNumberRule{1, 3650, "up"}, false, false, false},
	"backup_keep":            {consoleNumberRule{1, 1000, "up"}, false, false, false},
	"disk_trim_pct":          {consoleNumberRule{1, 100, "up"}, false, false, false},
	"go_cache_max_gb":        {consoleNumberRule{1, 1024, "up"}, true, true, true},
	"clean_every_min":        {consoleNumberRule{1, 1440, "either"}, true, true, false},
	// when the board and the lists call a stage stuck: display only, no runner acts on it
	"obs_stuck_dispatched_min": {consoleNumberRule{1, 10080, "either"}, false, false, false},
	"obs_stuck_gate_min":       {consoleNumberRule{1, 10080, "either"}, false, false, false},
	"obs_stuck_ci_min":         {consoleNumberRule{1, 10080, "either"}, false, false, false},
	"obs_stuck_judge_min":      {consoleNumberRule{1, 10080, "either"}, false, false, false},
	"obs_stuck_merge_min":      {consoleNumberRule{1, 10080, "either"}, false, false, false},
	// display and reports (the reports group): banner thresholds and the waste report
	"obs_banner_polling_pct": {consoleNumberRule{1, 100, "either"}, false, false, false},
	"obs_banner_rounds_pct":  {consoleNumberRule{1, 100, "either"}, false, false, false},
	"obs_banner_stage_pct":   {consoleNumberRule{1, 100, "either"}, false, false, false},
	"waste_every_min":        {consoleNumberRule{1, 1440, "either"}, true, false, false},
	"waste_window_h":         {consoleNumberRule{1, 168, "either"}, false, false, false},
	"waste_held_h":           {consoleNumberRule{1, 168, "either"}, false, false, false},
	"waste_alert_usd":        {consoleNumberRule{1, 1000, "down"}, false, false, false},
	"waste_alert_pct":        {consoleNumberRule{1, 100, "down"}, false, false, false},
}

func (r routineRule) number(v string) (int, bool, error) {
	disabled := (r.zero && v == "0") || (r.off && v == "off")
	if disabled {
		return 0, true, nil
	}
	n, err := strconv.Atoi(v)
	return n, false, err
}

func (r routineRule) check(old, value string) error {
	n, disabled, err := r.number(value)
	if err != nil || (!disabled && (n < r.Min || n > r.Max)) {
		return fmt.Errorf("enter a whole number from %d to %d%s", r.Min, r.Max, r.disabledHelp())
	}
	if r.Direction == "either" {
		return nil
	}
	o, oldDisabled, err := r.number(old)
	if err != nil || (!oldDisabled && o <= 0) {
		return fmt.Errorf("the current limit could not be verified; correct it in the boss chat")
	}
	// Compare disabled values as infinity only for an upper bound or retention.
	if r.disabledHigh {
		if disabled {
			n = int(^uint(0) >> 1)
		}
		if oldDisabled {
			o = int(^uint(0) >> 1)
		}
	}
	if (r.Direction == "up" && n < o) || (r.Direction == "down" && n > o) {
		return fmt.Errorf("this limit only tightens here; change it in the boss chat to loosen it")
	}
	return nil
}

func (r routineRule) disabledHelp() string {
	// A disabled value may be inherited without being offered as a looser edit.
	if r.Direction != "either" && !(r.Direction == "up" && r.disabledHigh) {
		return ""
	}
	switch {
	case r.zero && r.off:
		return ", or 0/off to disable"
	case r.zero:
		return ", or 0 to disable"
	case r.off:
		return ", or off to disable"
	}
	return ""
}

// limitValue includes the planner's legacy alias until the new key is stored.
// Both rendering and POST validation use the same effective current value.
func (s *obsServer) limitValue(k string) string {
	if k == "planner_min_gap_s" {
		if sq, ok := s.r.Store.(*SQLite); ok {
			if _, set := sq.CfgStored(k); !set {
				if v, old := sq.CfgStored("planner_wake_gap_s"); old {
					if _, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
						return strings.TrimSpace(v)
					}
				}
			}
		}
	}
	return strings.TrimSpace(or(s.r.Store.Cfg(k), Defaults[k]))
}
