package main

import (
	"strings"
	"testing"

	"factory/go/internal/hm"
)

// reason is a judge reason of n characters ending in its own last word.
func reason(c string, n int) string {
	last := " lastword-" + c
	return strings.Repeat(c, n-len(last)) + last
}

// run status T-N prints every judge reason to its last word, one per line under the short hold line; an old run
// record without the saved reasons prints those of its HOLD verdict, or the short hold alone.
func TestRunStatusFullHoldReasons(t *testing.T) {
	c, s, _ := runFixture(t)
	reasons := []string{reason("a", 900), reason("b", 900), reason("c", 900)}
	hold := "judge HOLD: " + strings.Join(reasons, "; ")[:500]
	putRun(t, s, &hm.Run{Task: "T-0001", State: hm.Held, Round: 1, MergeHold: hold, HoldReasons: reasons})
	out := c.ok("run", "status", "T-0001")
	lines := strings.Split(out, "\n")
	if len(lines) < 5 || !strings.HasPrefix(lines[1], "hold: judge HOLD: aaa") {
		t.Fatalf("no hold line: %q", out)
	}
	for i, want := range reasons {
		if got := lines[2+i]; got != "  reason "+string(rune('1'+i))+": "+want {
			t.Errorf("reason %d line (%d bytes) does not print the reason whole", i+1, len(got))
		}
	}

	// an old run record: no saved reasons, its HOLD verdict has them
	putRun(t, s, &hm.Run{Task: "T-0002", State: hm.Held, Round: 1, MergeHold: hold,
		Verdicts: []hm.Verdict{{Verdict: hm.VerdictHold, Reasons: reasons}}})
	out = c.ok("run", "status", "T-0002")
	for i, want := range reasons {
		if !strings.Contains(out, "  reason "+string(rune('1'+i))+": "+want+"\n") {
			t.Errorf("old record: reason %d not printed whole: %q", i+1, out)
		}
	}

	// an old run record without a verdict: the short hold, as before
	putRun(t, s, &hm.Run{Task: "T-0003", State: hm.Held, Round: 1, MergeHold: "judge HOLD: zz short"})
	out = c.ok("run", "status", "T-0003")
	if !strings.Contains(out, "\nhold: judge HOLD: zz short\nbudget: ") {
		t.Errorf("old record without a verdict: %q", out)
	}
}
