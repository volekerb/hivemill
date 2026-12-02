package tier

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// These are the surviving workflow contracts from the retired Python-shard
// layout. Required-check execution is exercised separately above.
func TestWorkflowNativeRequiredCheckWiring(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), ".github/workflows/tests.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	job := regexp.MustCompile(`(?ms)^  unittest:
(.*?)(?:^  [A-Za-z][A-Za-z0-9_-]*:|\z)`).FindStringSubmatch(text)
	if len(job) != 2 {
		t.Fatal("required unittest job missing")
	}
	for _, line := range []string{"    name: unittest", "    needs: [ci-tier, docs-check, go]", "    if: always()", "    timeout-minutes: 5"} {
		if !strings.Contains(job[1], line+"\n") {
			t.Fatalf("required-check contract missing: %s", line)
		}
	}
	for _, binding := range []string{"CLASSIFY_RESULT: ${{ needs.ci-tier.result }}", "DOCS_CHECK_RESULT: ${{ needs.docs-check.result }}", "GO_RESULT: ${{ needs.go.result }}"} {
		if !strings.Contains(job[1], binding) {
			t.Fatalf("missing script input: %s", binding)
		}
	}
	if !strings.Contains(text, "    types: [opened, synchronize, reopened]\n") || regexp.MustCompile(`(?m)^\s+types:.*\bedited\b`).MatchString(text) {
		t.Fatal("PR triggers must exclude edited events that could replace pending checks")
	}
	if regexp.MustCompile(`(?m)^  (?:unittest-shard|SHARDS):`).MatchString(text) {
		t.Fatal("retired Python shard matrix returned")
	}
	if !strings.Contains(text, "GOTOOLCHAIN=local") && !strings.Contains(text, "GOTOOLCHAIN: local") {
		t.Fatal("local Go toolchain constraint missing")
	}
}

// Preserve T-1592: coalesce pending main runs without cancelling a running main
// check; superseded PR heads share their PR's group and may be cancelled.
func TestWorkflowConcurrencyPolicy(t *testing.T) {
	for _, name := range []string{"tests", "install"} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join(repoRoot(t), ".github/workflows", name+".yml"))
			if err != nil {
				t.Fatal(err)
			}
			text := string(b)
			block := regexp.MustCompile(`(?m)^concurrency:
((?:[ ]+.*
|
)+)`).FindStringSubmatch(text)
			if len(block) != 2 {
				t.Fatal("workflow concurrency block missing")
			}
			value := func(key string) string {
				t.Helper()
				matches := regexp.MustCompile(`(?m)^  `+key+`:[ \t]*(.*)$`).FindAllStringSubmatch(block[1], -1)
				if len(matches) != 1 {
					t.Fatalf("expected one concurrency %s", key)
				}
				return strings.Trim(strings.TrimSpace(matches[0][1]), "\"")
			}
			want := name + "-${{ github.event_name == 'push' && 'main' || github.event.pull_request.number || github.ref }}"
			if got := value("group"); got != want {
				t.Fatalf("group=%q, want stable main and per-PR groups %q", got, want)
			}
			if got := value("cancel-in-progress"); got != "${{ github.event_name != 'push' }}" {
				t.Fatalf("running main checks must not be cancelled: %s", got)
			}
			if !regexp.MustCompile(`(?m)^  push:
    branches: \[main\]
`).MatchString(text) {
				t.Fatal("shared main group requires push trigger limited to main")
			}
		})
	}
}
