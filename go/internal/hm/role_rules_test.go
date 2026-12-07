package hm

import (
	"strings"
	"testing"
)

// Role guidance must not authorize changing criteria underneath an already gated run.
func TestRoleNoAcceptancePastGate(t *testing.T) {
	const rule = "Never add or change acceptance on a run past its gate (gated, judging, judged, merging or held). " +
		"Send it back to the worker instead (retry with a note, or answer the hold with what to fix), " +
		"so the gate reruns every criterion on the new head. Retry is refused for active and held runs. For a failed run, retry with a note; for a judge HOLD, answer its question with what to fix. Owner-only holds stay with the owner. A new criterion goes in a follow-up task."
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
