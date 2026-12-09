package hm

import (
	"fmt"
	"strconv"
	"strings"
)

func init() {
	// the size rules of the spec gate (owner 2026-12-09): tasks with many criteria, most of them manual:, cost 3 to 9
	// times more and failed on budget, so filing refuses them and the planner splits them
	Defaults["spec_max_criteria"] = "6" // a task filed with more criteria is refused; off or 0 = no limit
	Defaults["spec_manual_rule"] = "on" // on: a task filed with more manual: criteria than cmd:/test:/flow: ones is refused; off = no rule
}

// SizeProblems are the size rules of the spec gate for a task being filed or having its criteria changed (task add,
// task update of the criteria or a draft promoted, upstream add) and for task lint and show. They are cost rules, like
// the whole-module proof rule: dispatch and retry never apply them, so a task filed before them still runs.
func SizeProblems(acceptance string, cfg func(string) string) []string {
	crit := Criteria(acceptance)
	var probs []string
	if limit := specMaxCriteria(cfg("spec_max_criteria")); limit > 0 && len(crit) > limit {
		probs = append(probs, fmt.Sprintf("task has %d criteria, over spec_max_criteria %d: split it into smaller tasks", len(crit), limit))
	}
	if strings.TrimSpace(cfg("spec_manual_rule")) != "off" {
		manual, auto := 0, 0
		for _, c := range crit {
			switch c.Kind {
			case "manual":
				manual++
			case "cmd", "test", "flow":
				auto++
			}
		}
		if manual > auto {
			probs = append(probs, fmt.Sprintf("task has %d manual: criteria and %d automatic (cmd:/test:/flow:) ones, "+
				"over spec_manual_rule (manual: criteria must not outnumber automatic ones): split it into smaller tasks, "+
				"or turn manual checks into cmd:/test:/flow: proofs", manual, auto))
		}
	}
	return probs
}

// specMaxCriteria is the spec_max_criteria limit: 0 = none (off, 0 or empty); a value that is no number is the default.
func specMaxCriteria(v string) int {
	v = strings.TrimSpace(v)
	if v == "" || v == "off" || v == "0" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		n, _ = strconv.Atoi(Defaults["spec_max_criteria"])
	}
	return n
}
