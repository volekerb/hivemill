package hm

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"factory/go/internal/guard"
)

// pythonProofExample matches a Python proof or test command shown as an example:
// the factory runs Go, so prompts teach the native cmd: form instead.
var pythonProofExample = regexp.MustCompile(`\bpython3?(\.\d+)?\s+-m\s+(unittest|pytest)\b|\bpy\.test\b|(^|[\s\x60"])pytest\s+(tests?/|-)|test:tests[./]|test:\S+\.py\b|"command":\s*"python`)

// No role, planner, boss or skill prompt shows a Python test-proof example.
// Operational commands are migrated separately, without changing QA policy here.
func TestRolePromptsNoPython3ProofExample(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	scanned := map[string]int{}
	for _, dir := range []string{"roles", filepath.Join("go", "internal", "hm", "assets")} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if ext := filepath.Ext(path); ext != ".md" && ext != ".in" && ext != ".json" && ext != ".js" {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned[dir]++
			for i, line := range strings.Split(string(b), "\n") {
				if m := pythonProofExample.FindString(line); m != "" {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s:%d shows a Python proof example (%q); use the native cmd: form", rel, i+1, m)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned["roles"] < 50 || scanned[filepath.Join("go", "internal", "hm", "assets")] == 0 {
		t.Fatalf("scanned only %v prompt files; the walk missed them", scanned)
	}
	// The native examples that replace them hold no dollar sign the gate would refuse (an expansion such as $? is allowed), so a copied example passes.
	b, err := os.ReadFile(filepath.Join(root, "roles", "hivemill", "task.md"))
	if err != nil {
		t.Fatal(err)
	}
	var acceptance []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, `{"criteria"`) {
			var ev struct{ Criteria []struct{ Proof string } }
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatal(err)
			}
			for i, c := range ev.Criteria {
				acceptance = append(acceptance, fmt.Sprintf("%d. %s", i+1, c.Proof))
			}
		}
	}
	if len(acceptance) < 2 || !strings.Contains(strings.Join(acceptance, "\n"), "-run TestX -count=1 -v 2>&1 | grep -F -- \"--- PASS: TestX (\"") {
		t.Fatalf("task.md evidence example lost its Go test cmd: proof: %q", acceptance)
	}
	if probs := LiteralDollarProblems(strings.Join(acceptance, "\n")); len(probs) > 0 {
		t.Errorf("task.md evidence examples would be refused: %v", probs)
	}
}

func TestPythonProofExampleScope(t *testing.T) {
	for _, text := range []string{
		"python3 -m unittest tests.test_x",
		"python -m pytest tests/",
		"python3.12 -m unittest discover",
		"test:tests.test_x.TestY.test_z",
		"test:tests/test_x.py",
		`{"command": "python3 check.py"}`,
	} {
		if !pythonProofExample.MatchString(text) {
			t.Errorf("missed proof %q", text)
		}
	}
	for _, text := range []string{
		"python3 bin/factory serve --bind 127.0.0.1 --port 0",
		"go test ./internal/hm/ -run TestX -count=1 -v",
		"git grep -q 'old text' -- docs",
	} {
		if pythonProofExample.MatchString(text) {
			t.Errorf("unrelated command rejected %q", text)
		}
	}
}

// T-2361: the task instructions name the build-slot wrapper only in the spelling the guard allows.
func TestTaskRoleHeavySpellingPassesGuard(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "roles", "hivemill", "task.md"))
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`\S*/heavy\b`).FindString(string(b)); m != "" {
		t.Errorf("task.md names the wrapper by a path (%q), which the guard refuses", m)
	}
	examples := regexp.MustCompile("`(heavy [^`]+)`").FindAllStringSubmatch(string(b), -1)
	if len(examples) == 0 {
		t.Fatal("task.md shows no `heavy <command>` example")
	}
	for _, m := range examples {
		// task sessions run the guard as coder (task.json.in)
		if err := guard.Check(m[1], t.TempDir(), "coder", false); err != nil {
			t.Errorf("%q: %s", m[1], guard.Explain(err))
		}
	}
}
