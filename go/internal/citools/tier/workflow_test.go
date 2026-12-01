package tier

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual required-check script, not a second implementation of it.
func TestWorkflowRequiredCheckResults(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), ".github/workflows/tests.yml"))
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(b), "      - name: Docs lane or the go job succeeded\n")
	if !ok {
		t.Fatal("required-check step missing")
	}
	_, block, ok = strings.Cut(block, "        run: |\n")
	if !ok {
		t.Fatal("required-check script missing")
	}
	var lines []string
	for _, line := range strings.Split(block, "\n") {
		if !strings.HasPrefix(line, "          ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(line, "          "))
	}
	if len(lines) == 0 {
		t.Fatal("empty required-check script")
	}
	for _, c := range []struct {
		name, mode, tier, classify, docs, goResult string
		pass                                       bool
	}{
		{"go passes", "full", "normal", "success", "skipped", "success", true},
		{"go fails", "full", "normal", "success", "skipped", "failure", false},
		{"go skipped", "full", "normal", "success", "skipped", "skipped", false},
		{"go cancelled", "full", "normal", "success", "skipped", "cancelled", false},
		{"classifier fails", "full", "normal", "failure", "skipped", "success", false},
		{"docs pass", "docs", "docs", "success", "success", "success", true},
		{"docs fail", "docs", "docs", "success", "failure", "success", false},
		{"docs skipped", "docs", "docs", "success", "skipped", "success", false},
		{"mixed docs fail", "full", "docs", "success", "failure", "success", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-eu", "-c", strings.Join(lines, "\n"))
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "EVENT=pull_request", "MODE=" + c.mode, "TIER=" + c.tier, "CLASSIFY_RESULT=" + c.classify, "DOCS_CHECK_RESULT=" + c.docs, "GO_RESULT=" + c.goResult}
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.pass {
				t.Fatalf("pass=%v want %v: %v %s", err == nil, c.pass, err, out)
			}
		})
	}
}
