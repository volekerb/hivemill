package main

import (
	"fmt"
	"strings"
	"testing"
)

// sizeAcc is acceptance text with auto cmd: criteria and then manual manual: ones.
func sizeAcc(auto, manual int) string {
	var b strings.Builder
	n := 0
	for i := 0; i < auto; i++ {
		n++
		fmt.Fprintf(&b, "%d. check %d - cmd:true => exit 0\n", n, n)
	}
	for i := 0; i < manual; i++ {
		n++
		fmt.Fprintf(&b, "%d. look %d - manual: the owner looks\n", n, n)
	}
	return b.String()
}

// The spec gate refuses an oversized task when it is filed or its criteria change, and says to split it; a task
// already filed over the limits keeps its status changes, and task lint reports it.
func TestTaskSizeGate(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	add := func(acc string, extra ...string) (int, string, string) {
		return c.run("", append([]string{"task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", acc}, extra...)...)
	}

	code, _, errs := add(sizeAcc(9, 0))
	if code != 3 || !strings.Contains(errs, "task has 9 criteria, over spec_max_criteria 6: split it into smaller tasks") {
		t.Errorf("9 criteria: exit %d %q", code, errs)
	}
	code, _, errs = add(sizeAcc(2, 3))
	if code != 3 || !strings.Contains(errs, "task has 3 manual: criteria and 2 automatic") || !strings.Contains(errs, "split it") {
		t.Errorf("manual over automatic: exit %d %q", code, errs)
	}
	if out := c.ok("task", "list"); out != "" {
		t.Errorf("a refused task was stored: %q", out)
	}
	if out := c.ok("task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", sizeAcc(3, 3)); !strings.Contains(out, "T-0001 todo") ||
		!strings.Contains(out, "spec gate PASS (6 criteria)") {
		t.Errorf("6 criteria, 3 manual: %q", out)
	}

	// changing the criteria re-checks the size; at the limit passes
	if code, _, errs := c.run("", "task", "update", "T-0001", "--acceptance", sizeAcc(7, 0)); code != 3 || !strings.Contains(errs, "over spec_max_criteria 6") {
		t.Errorf("update to 7 criteria: exit %d %q", code, errs)
	}
	if code, _, errs := c.run("", "task", "update", "T-0001", "--acceptance", sizeAcc(1, 2)); code != 3 || !strings.Contains(errs, "2 manual: criteria and 1 automatic") {
		t.Errorf("update to manual over automatic: exit %d %q", code, errs)
	}
	c.ok("task", "update", "T-0001", "--acceptance", sizeAcc(6, 0))

	// a spec FILES: line over spec_max_files is refused on add and on a spec change of a filed task
	files7 := "WHY: w.\nFILES: a.go, b.go, c.go, d.go, e.go, f.go, dir/."
	if code, _, errs := add(sizeAcc(2, 0), "--spec", files7); code != 3 || !strings.Contains(errs, "lists 7 paths, over spec_max_files 6") {
		t.Errorf("add with 7 files: exit %d %q", code, errs)
	}
	if code, _, errs := c.run("", "task", "update", "T-0001", "--spec", files7); code != 3 || !strings.Contains(errs, "over spec_max_files 6") {
		t.Errorf("update spec to 7 files: exit %d %q", code, errs)
	}
	c.ok("task", "update", "T-0001", "--spec", "WHY: w.\nFILES: a.go, b.go, c.go, d.go, e.go, dir/.")

	// a task filed over spec_max_files keeps its criteria changes while its spec is untouched
	c.ok("config", "spec_max_files", "off")
	c.ok("task", "update", "T-0001", "--spec", files7)
	c.ok("config", "spec_max_files", "6")
	c.ok("task", "update", "T-0001", "--acceptance", sizeAcc(5, 0))
	if code, out, _ := c.run("", "task", "lint", "T-0001"); code != 1 || !strings.Contains(out, "over spec_max_files 6") {
		t.Errorf("lint of a filed task over spec_max_files: exit %d %q", code, out)
	}
	c.ok("task", "update", "T-0001", "--spec", files7+"\nkeep-draft: no") // an edit that adds no FILES: path
	if code, _, errs := c.run("", "task", "update", "T-0001", "--spec", files7+", z.go"); code != 3 || !strings.Contains(errs, "lists 8 paths") {
		t.Errorf("filed task spec edit adding a path: exit %d %q", code, errs)
	}
	c.ok("task", "update", "T-0001", "--spec", files7+"\nkeep-draft: yes", "--acceptance", sizeAcc(4, 0)) // both at once, no path added
	if code, _, errs := c.run("", "task", "update", "T-0001", "--spec", strings.Replace(files7, "a.go", "z.go", 1), "--acceptance", sizeAcc(3, 0)); code != 3 ||
		!strings.Contains(errs, "over spec_max_files 6") {
		t.Errorf("filed task spec and criteria edit swapping a path: exit %d %q", code, errs)
	}
	c.ok("task", "update", "T-0001", "--spec", "s")

	// a draft may be oversized; promoting it is filing
	if out := c.ok("task", "add", "--goal", "G-001", "--title", "d", "--acceptance", sizeAcc(8, 0), "--draft"); !strings.Contains(out, "T-0002 draft") {
		t.Errorf("oversized draft: %q", out)
	}
	if code, _, errs := c.run("", "task", "update", "T-0002", "--status", "todo", "--spec", "s"); code != 3 || !strings.Contains(errs, "over spec_max_criteria 6") {
		t.Errorf("promote an oversized draft: exit %d %q", code, errs)
	}

	// off disables each rule
	c.ok("config", "spec_max_criteria", "off")
	c.ok("config", "spec_manual_rule", "off")
	if out := c.ok("task", "add", "--goal", "G-001", "--title", "big", "--spec", "s", "--acceptance", sizeAcc(2, 7)); !strings.Contains(out, "T-0003 todo") {
		t.Errorf("rules off: %q", out)
	}
	c.ok("config", "spec_max_criteria", "6")
	c.ok("config", "spec_manual_rule", "on")

	// T-0003 is now filed over both limits: lint reports it, a status change still goes through
	code, out, _ := c.run("", "task", "lint", "T-0003")
	if code != 1 || !strings.Contains(out, "over spec_max_criteria 6") || !strings.Contains(out, "7 manual: criteria and 2 automatic") {
		t.Errorf("lint of a filed oversized task: exit %d %q", code, out)
	}
	if code, out, _ := c.run("", "task", "lint", "--all"); code != 1 || !strings.Contains(out, "T-0003 todo: task has 9 criteria") || strings.Contains(out, "T-0001") {
		t.Errorf("lint --all: exit %d %q", code, out)
	}
	c.ok("task", "update", "T-0003", "--status", "blocked")
	c.ok("task", "update", "T-0003", "--status", "todo")
	c.ok("task", "update", "T-0003", "--spec", "s2")
}
