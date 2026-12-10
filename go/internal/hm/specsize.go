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
	Defaults["spec_max_files"] = "6"    // a task whose spec FILES: line lists more paths is refused; off or 0 = no limit
	Defaults["spec_manual_rule"] = "on" // on: a task filed with more manual: criteria than cmd:/test:/flow: ones is refused; off = no rule
}

// SizeProblems are the size rules of the spec gate for a task being filed or having its spec or criteria changed (task
// add, task update of the spec or criteria or a draft promoted, upstream add) and for task lint and show. They are cost
// rules, like the whole-module proof rule: dispatch and retry never apply them, so a task filed before them still runs.
func SizeProblems(spec, acceptance string, cfg func(string) string) []string {
	crit := Criteria(acceptance)
	var probs []string
	if limit := specLimit(cfg("spec_max_criteria"), "spec_max_criteria"); limit > 0 && len(crit) > limit {
		probs = append(probs, fmt.Sprintf("task has %d criteria, over spec_max_criteria %d: split it into smaller tasks", len(crit), limit))
	}
	probs = append(probs, FileCountProblems(spec, cfg)...)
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

// FileCountProblems is the spec_max_files rule of SizeProblems; task update of a filed task's spec applies it alone.
func FileCountProblems(spec string, cfg func(string) string) []string {
	if limit := specLimit(cfg("spec_max_files"), "spec_max_files"); limit > 0 {
		if n := specFileCount(spec); n > limit {
			return []string{fmt.Sprintf("task spec FILES: line lists %d paths, over spec_max_files %d: split it into smaller tasks", n, limit)}
		}
	}
	return nil
}

// specFileCount counts the comma-separated paths on the spec's FILES: line (a directory is one path); 0 when the spec
// has no FILES: line.
func specFileCount(spec string) int {
	for _, line := range strings.Split(spec, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "FILES:")
		if !ok {
			continue
		}
		n := 0
		for _, p := range strings.Split(rest, ",") {
			if strings.Trim(strings.TrimSpace(p), ".") != "" {
				n++
			}
		}
		return n
	}
	return 0
}

// specLimit is a size limit read from config key: 0 = none (off, 0 or empty); a value that is no number is the default.
func specLimit(v, key string) int {
	v = strings.TrimSpace(v)
	if v == "" || v == "off" || v == "0" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		n, _ = strconv.Atoi(Defaults[key])
	}
	return n
}
