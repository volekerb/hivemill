package hm

import (
	"strings"
	"testing"
)

// Retain the output/prose distinction from T-0954/T-0970/T-0979 without
// executing the legacy CLI or asking a model to interpret the evidence.
func TestBodyEvidenceOutputMarkers(t *testing.T) {
	for _, tc := range []struct {
		text   string
		output bool
	}{
		{"2 failed, 3 skipped", true},
		{"2 failed in 0.5s", true},
		{"2 failed in 2m", true},
		{"2 failed\nNext line of text", true},
		{"2 failed, 3 passed in 1s", true},
		{"2 failed", true},
		{"2 failed attempts before the fix", false},
		{"2 failed in a row", false},
		{"2 failed in 3 attempts", false},
		{"2 failed in 3 meetings", false},
		{"2 failed\tattempts before the fix", false},
		{"The earlier attempt failed to start.", false},
		{"2 failed attempts; later: 1 failed in 0.2s", true},
		{"Ran 7 tests, OK", true},
		{"rc=0", true},
		{"exit 1", true},
	} {
		t.Run(tc.text, func(t *testing.T) {
			body := strings.Replace(goodBody, "`python3 -m unittest test_x` -> Ran 3 tests, OK", "`pytest tests/test_x.py` "+tc.text, 1)
			problems := BodyProblems(body, false)
			if tc.output && len(problems) != 0 {
				t.Fatalf("valid output: %v", problems)
			}
			if !tc.output && !strings.Contains(strings.Join(problems, ";"), "no output line") {
				t.Fatalf("prose accepted as output: %v", problems)
			}
		})
	}
}
