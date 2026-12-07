package hm

import (
	"strings"
	"testing"
)

// Acceptance added after a gate passed is never rerun, so the roles that can add it must forbid it.
func TestRoleNoAcceptancePastGate(t *testing.T) {
	const rule = "Never add or change acceptance on a run past its gate (gated, judging, judged, merging or held). " +
		"Send it back to the worker instead (retry with a note, or answer the hold with what to fix), " +
		"so the gate reruns every criterion on the new head. Retry is refused while the run is gated, judging, judged or merging: wait until it is held or has failed. A new criterion goes in a follow-up task."
	for _, name := range []string{"planner.md", "boss.md"} {
		b, err := Asset(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), rule) {
			t.Errorf("assets/%s lacks the rule on acceptance past the gate", name)
		}
	}
}
