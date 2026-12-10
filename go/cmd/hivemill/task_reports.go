package main

import "strings"

// taskReadOnly reports whether a task session may run args: the read-only reports the worker guard admits for it
// (go/internal/guard/hivemilltask.go). `report` is open to every session already. digest --send writes a digest file
// and opens an owner alert, and waste --alert sends one: a task session may run neither.
func taskReadOnly(args []string) bool {
	sub := func(i int) string {
		if len(args) > i {
			return args[i]
		}
		return ""
	}
	hasFlag := func(name string) bool {
		for _, w := range args[1:] {
			if n, _, _ := strings.Cut(strings.TrimLeft(w, "-"), "="); strings.HasPrefix(w, "-") && n == name {
				return true
			}
		}
		return false
	}
	switch {
	case sub(0) == "waste":
		return !hasFlag("alert")
	case sub(0) == "digest":
		return !hasFlag("send")
	case sub(0) == "spend":
		return true
	case sub(0) == "run" && sub(1) == "status":
		return true
	case sub(0) == "goal" && (sub(1) == "show" || sub(1) == "tokens"):
		return true
	case sub(0) == "branches" && sub(1) == "audit": // T-2406
		return true
	}
	return false
}
