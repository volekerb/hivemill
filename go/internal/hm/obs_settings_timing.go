package hm

import (
	"fmt"
	"strconv"
)

// consoleNumberRule bounds one numeric control. Directional edits compare against
// the current stored value again on POST, so an old form cannot loosen a newer limit.
type consoleNumberRule struct {
	Min, Max  int
	Direction string // up, down, or either
}

func (r consoleNumberRule) check(old, value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < r.Min || n > r.Max {
		return fmt.Errorf("enter a whole number from %d to %d", r.Min, r.Max)
	}
	if r.Direction == "either" {
		return nil
	}
	o, err := strconv.Atoi(old)
	if err != nil || o <= 0 {
		return fmt.Errorf("the current limit could not be verified; correct it in the boss chat")
	}
	if (r.Direction == "up" && n < o) || (r.Direction == "down" && n > o) {
		return fmt.Errorf("a guardrail only tightens here: current value %d; loosen it in the boss chat", o)
	}
	return nil
}

func (r consoleNumberRule) help() string {
	text := fmt.Sprintf(" Whole numbers from %d to %d.", r.Min, r.Max)
	switch r.Direction {
	case "up":
		text += " Only increases here; lower it in the boss chat."
	case "down":
		text += " Only decreases here; raise it in the boss chat."
	}
	return text
}

// reviewTimingRules are the effective settings the Review timing form may change.
// gate_wait_s is legacy: the current runner does not read it.
var reviewTimingRules = map[string]consoleNumberRule{
	"local_ci_timeout_s": {60, 86400, "down"},
	"ci_poll_s":          {30, 3600, "either"},
	"ci_queue_max_min":   {1, 1440, "down"},
	"merge_train":        {1, 20, "down"},
	"merge_refresh_max":  {1, 100, "down"},
	"merge_batch_max":    {1, 10, "down"},
	"stale_pr_min":       {1, 10080, "either"},
}

// consoleEditor sends duplicated read-only values to their existing editor. The
// destination enforces its own sign-in, confirmation and tightening rules.
func consoleEditor(key string) (string, string) {
	switch key {
	case "model", "risk_model", "effort":
		return "/settings/agents#agent-task", "Change on Agents"
	case "planner_model", "planner_effort":
		return "/settings/agents#agent-planner", "Change on Agents"
	case "boss_model", "boss_effort":
		return "/settings/agents#agent-boss", "Change on Agents"
	case "session_machines":
		return "/settings/machines#mach-h", "Change on Machines"
	case "t3_auto_merge":
		return "/settings/review#rv-merge", "Turn off on Review bot"
	case "max_five_hour_pct", "max_seven_day_pct":
		return "/settings/guardrails#g-stops", "Lower on Guardrails"
	}
	return "", ""
}
