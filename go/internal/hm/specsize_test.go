package hm

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// specAcc is acceptance text with auto cmd: criteria and then manual manual: ones.
func specAcc(auto, manual int) string {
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

func TestSizeProblems(t *testing.T) {
	cfg := func(m map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := m[k]; ok {
				return v
			}
			return Defaults[k]
		}
	}
	defaults := cfg(nil)
	for _, c := range []struct {
		name         string
		acc          string
		get          func(string) string
		want, absent string
	}{
		{"at the limit", specAcc(6, 0), defaults, "", ""},
		{"over the limit", specAcc(9, 0), defaults, "task has 9 criteria, over spec_max_criteria 6: split it into smaller tasks", ""},
		{"limit off", specAcc(9, 0), cfg(map[string]string{"spec_max_criteria": "off"}), "", ""},
		{"limit 0", specAcc(9, 0), cfg(map[string]string{"spec_max_criteria": "0"}), "", ""},
		{"limit raised", specAcc(9, 0), cfg(map[string]string{"spec_max_criteria": "9"}), "", ""},
		{"limit lowered", specAcc(4, 0), cfg(map[string]string{"spec_max_criteria": "3"}), "over spec_max_criteria 3", ""},
		{"limit not a number", specAcc(7, 0), cfg(map[string]string{"spec_max_criteria": "many"}), "over spec_max_criteria 6", ""},
		{"manual equal", specAcc(2, 2), defaults, "", ""},
		{"manual over", specAcc(2, 3), defaults,
			"task has 3 manual: criteria and 2 automatic (cmd:/test:/flow:) ones, over spec_manual_rule", "spec_max_criteria"},
		{"only manual", specAcc(0, 1), defaults, "split it into smaller tasks", ""},
		{"manual rule off", specAcc(0, 3), cfg(map[string]string{"spec_manual_rule": "off"}), "", ""},
		{"test and flow count as automatic", "1. a - test:TestA\n2. b - flow:login\n3. c - manual: look\n4. d - manual: look", defaults, "", ""},
		{"external counts as manual", "1. a - cmd:true => exit 0\n2. b - manual: [external] review\n3. c - manual: look", defaults, "1 automatic", ""},
	} {
		probs := strings.Join(SizeProblems("spec", c.acc, c.get), "\n")
		if c.want == "" && probs != "" {
			t.Errorf("%s: refused: %s", c.name, probs)
		}
		if c.want != "" && !strings.Contains(probs, c.want) {
			t.Errorf("%s: %q, want %q", c.name, probs, c.want)
		}
		if c.absent != "" && strings.Contains(probs, c.absent) {
			t.Errorf("%s: %q holds %q", c.name, probs, c.absent)
		}
	}
	both := SizeProblems("spec", specAcc(2, 5), defaults)
	if len(both) != 2 {
		t.Errorf("7 criteria, 5 manual: %q, want both rules", both)
	}
}

// The size rules are filing rules: a task filed before them, or over them by other means, still dispatches and retries.
func TestSizeRulesKeepFiledTasksRunning(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	acc := specAcc(3, 6) // 9 criteria, 6 manual: fails both size rules
	if len(SizeProblems("spec", acc, s.Cfg)) != 2 {
		t.Fatalf("fixture passes the size rules: %q", SizeProblems("spec", acc, s.Cfg))
	}
	id, err := s.AddTask("G-001", "zz-test big task", "spec", acc, "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if probs := DispatchProblems(acc); len(probs) > 0 {
		t.Fatalf("dispatch gate: %q", probs)
	}
	if !readyIDs(t, r)[id] {
		t.Fatal("an over-limit queued task is not ready")
	}
	failRun(t, r, s, id, "2026-12-09T01:00:00Z", "budget")
	if out, err := r.Retry(id, "zz-test retry"); err != nil || errors.Is(err, ErrRefused) {
		t.Fatalf("retry of an over-limit task: %q %v", out, err)
	}
	if !readyIDs(t, r)[id] {
		t.Fatal("a retried over-limit task is not ready")
	}
}

// upstream add applies the size rules here, before any call to the factory runner.
func TestUpstreamAddRefusesOversizedTask(t *testing.T) {
	r, m := upstreamRunner(t, `echo "T-0042 todo in G-007"`)
	task := UpstreamTask{Title: "zz big", Spec: "spec", Acceptance: specAcc(9, 0), Priority: -1}
	if _, err := r.UpstreamAdd(task); !errors.Is(err, ErrRefused) || len(m.log) != 0 ||
		!strings.Contains(err.Error(), "task has 9 criteria, over spec_max_criteria 6: split it into smaller tasks") {
		t.Fatalf("9 criteria: err %v, ssh calls %d", err, len(m.log))
	}
	task.Acceptance = specAcc(1, 2)
	if _, err := r.UpstreamAdd(task); !errors.Is(err, ErrRefused) || len(m.log) != 0 || !strings.Contains(err.Error(), "split it") {
		t.Fatalf("manual over automatic: err %v, ssh calls %d", err, len(m.log))
	}
	task.Acceptance = specAcc(3, 3)
	if id, err := r.UpstreamAdd(task); err != nil || id != "T-0042" {
		t.Fatalf("at the limit: id %q, err %v", id, err)
	}
}

// spec_max_files counts the comma-separated paths on the spec FILES: line (a directory is one); no FILES: line, no rule.
func TestSpecMaxFiles(t *testing.T) {
	cfg := func(v string) func(string) string {
		return func(k string) string {
			if k == "spec_max_files" && v != "" {
				return v
			}
			return Defaults[k]
		}
	}
	seven := "WHY: x.\nBUILD: y.\nFILES: a.go, b.go, c.go, d.go, e.go, go/cmd/hivemill/, f.md.\nRules: none."
	six := "FILES: a.go, b.go, c.go, d.go, e.go, f.md"
	for _, c := range []struct {
		name, spec, limit, want string
	}{
		{"seven refused at the default", seven, "", "task spec FILES: line lists 7 paths, over spec_max_files 6: split it into smaller tasks"},
		{"seven refused at 6", seven, "6", "over spec_max_files 6"},
		{"six at the limit", six, "6", ""},
		{"off", seven, "off", ""},
		{"0", seven, "0", ""},
		{"lowered", six, "3", "lists 6 paths, over spec_max_files 3"},
		{"not a number", seven, "many", "over spec_max_files 6"},
		{"no FILES line", "WHY: x.\nBUILD: touch a.go, b.go, c.go, d.go, e.go, f.go, g.go, h.go.", "1", ""},
		{"empty spec", "", "1", ""},
		{"spaces and semicolons", "FILES: a.go b.go; c.go; d.go e.go f.go, g.go", "6", "lists 7 paths"},
		{"every FILES line counts", "FILES: a.go, b.go, c.go\nFILES: d.go, e.go, f.go, g.go", "6", "lists 7 paths"},
		{"a path named twice counts once", "FILES: a.go, b.go, c.go, d.go, e.go, f.go\nFILES: a.go, dir/, dir", "6", "lists 7 paths"},
		{"dotted prose is no path", "FILES: a.go, b.go, c.go, d.go, e.go, f.go (e.g. the parser, i.e. v1.2), *.md.", "6", "lists 7 paths"},
		{"one-letter names count", "FILES: a.go, b.go, c.go, d.go, e.go, f.go, *.c, x.h", "6", "lists 8 paths"},
		{"negated clause and prose are no paths", "FILES: x.go. No roles/, .github/, docs/, bin/, tests/ or ci/ change.", "1", ""},
	} {
		probs := strings.Join(SizeProblems(c.spec, specAcc(2, 0), cfg(c.limit)), "\n")
		if c.want == "" && probs != "" {
			t.Errorf("%s: refused: %s", c.name, probs)
		}
		if c.want != "" && !strings.Contains(probs, c.want) {
			t.Errorf("%s: %q, want %q", c.name, probs, c.want)
		}
		if got := strings.Join(FileCountProblems(c.spec, cfg(c.limit)), "\n"); (got == "") != (c.want == "") {
			t.Errorf("%s: FileCountProblems %q, SizeProblems %q", c.name, got, probs)
		}
	}
	seven7 := "FILES: a.go, b.go, c.go, d.go, e.go, f.go, g.go"
	for _, c := range []struct {
		name, newSpec string
		refused       bool
	}{
		{"same paths", "WHY: reworded.\n" + seven7, false},
		{"a path dropped", "FILES: a.go, b.go, c.go, d.go, e.go, f.go, g.go, a.go", false},
		{"a path swapped", "FILES: a.go, b.go, c.go, d.go, e.go, f.go, z.go", true},
		{"a path added", seven7 + ", z.go", true},
		{"swapped under the limit", "FILES: a.go, z.go", false},
	} {
		if got := AddedFileProblems(seven7, c.newSpec, cfg("")); (len(got) > 0) != c.refused {
			t.Errorf("AddedFileProblems %s: %q, refused want %v", c.name, got, c.refused)
		}
	}
	if Defaults["spec_max_files"] != "6" {
		t.Errorf("spec_max_files default %q, want 6", Defaults["spec_max_files"])
	}
}

func TestSpecProofProgramResolves(t *testing.T) {
	env := proofEnv{
		lookPath: func(n string) error {
			if n == "go" || n == "grep" {
				return nil
			}
			return errors.New("not found")
		},
		repoHas: func(p string) bool { return p == "scripts/check.sh" },
	}
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(home); err != nil {
		t.Skip("no home")
	}
	for _, c := range []struct {
		acc string
		bad bool
	}{
		{"1. a - cmd:go test ./... => exit 0", false},
		{"1. a - cmd:for f in a b; do test -n $f; done => exit 0", false},
		{"1. a - cmd:if true; then true; fi => exit 0", false},
		{"1. a - cmd:test -f x => exit 0", false},
		{"1. a - cmd:GOTOOLCHAIN=local FOO=1 go vet => exit 0", false},
		{"1. a - cmd:./scripts/check.sh => exit 0", false},
		{"1. a - cmd:scripts/check.sh => exit 0", false},
		{"1. a - test:GOTOOLCHAIN=local go test ./x -run T", false},
		{"1. a - test:TestOnlyAName", false},
		{"1. a - test:GOFLAGS=-count=1 TestSomething", false},
		{"1. a - cmd:! grep -q x f => exit 0", false},
		{"1. a - cmd:MSG=\"two words\" go vet => exit 0", false},
		{"1. a - cmd:PATH=$PWD/bin mytool => exit 0", false},
		{"1. a - cmd:nosuchprog --x => exit 0", true},
		{"1. a - cmd:FOO=1 nosuchprog => exit 0", true},
		{"1. a - cmd:./scripts/missing.sh => exit 0", true},
		{"1. a - cmd:~/definitely/not/here => exit 0", true},
		{"1. a - test:nosuchprog -run T", true},
		{"1. a - cmd:Run the tests and see them pass => exit 0", true},
		{"1. a - test:Check the output is right", true},
	} {
		probs := specProofProblems(Criteria(c.acc), env)
		if c.bad != (len(probs) > 0) {
			t.Errorf("%q: problems %q, want refused=%v", c.acc, probs, c.bad)
		} else if c.bad && !strings.Contains(probs[0], "criterion 1") {
			t.Errorf("%q: %q does not name the criterion", c.acc, probs)
		}
	}
	// the live gate refuses through SizeProblems
	if p := SizeProblems("spec", "1. a - cmd:nosuchprog-zz => exit 0", func(k string) string { return Defaults[k] }); len(p) == 0 {
		t.Error("SizeProblems accepted an unknown program")
	}
}

// The proof-program rule is a filing rule: an old task with such a proof still dispatches and retries.
func TestSpecProofRuleFilingOnly(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	acc := "1. a - cmd:Run the thing by hand => exit 0\n2. b - cmd:nosuchprog-zz => exit 0"
	if len(SizeProblems("spec", acc, s.Cfg)) != 2 {
		t.Fatalf("fixture passes the rule: %q", SizeProblems("spec", acc, s.Cfg))
	}
	id, err := s.AddTask("G-001", "zz-test old proof", "spec", acc, "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if probs := DispatchProblems(acc); len(probs) > 0 {
		t.Fatalf("dispatch gate: %q", probs)
	}
	if !readyIDs(t, r)[id] {
		t.Fatal("a task with an unresolved proof is not ready")
	}
	failRun(t, r, s, id, "2026-12-10T01:00:00Z", "budget")
	if out, err := r.Retry(id, "zz-test retry"); err != nil || errors.Is(err, ErrRefused) {
		t.Fatalf("retry: %q %v", out, err)
	}
	if !readyIDs(t, r)[id] {
		t.Fatal("a retried task is not ready")
	}
}
