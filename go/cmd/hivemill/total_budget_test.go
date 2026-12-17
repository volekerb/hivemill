package main

import (
	"strings"
	"testing"
)

func TestTaskTotalBudgetCLI(t *testing.T) {
	_, home := standalone(t)
	for _, v := range []string{"4", "off", "1.25"} {
		if rc, out := repairCommand(t, home, "owner", "config", "task_total_budget_usd", v); rc != 0 {
			t.Fatalf("setting %q: exit %d %s", v, rc, out)
		}
	}
	for _, v := range []string{"0", "-1", "NaN", "Inf", "oops", ""} {
		if rc, out := repairCommand(t, home, "owner", "config", "task_total_budget_usd", v); rc == 0 {
			t.Fatalf("invalid value %q: %s", v, out)
		}
	}
	for _, actor := range []string{"boss", "planner", "worker"} {
		if rc, out := repairCommand(t, home, actor, "config", "task_total_budget_usd", "off"); rc != 3 {
			t.Fatalf("actor %s: exit %d %s", actor, rc, out)
		}
	}
	if rc, out := repairCommand(t, home, "owner", "config", "task_total_budget_usd"); rc != 0 || strings.TrimSpace(out) != "1.25" {
		t.Fatalf("unexpected stored value: %d %s", rc, out)
	}
}
