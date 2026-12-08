package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const good = "1. the page has a title - cmd:grep -c '<title>' index.html => exit 0\n" +
	"2. unit test passes - test:test_x.XTests.test_title\n" +
	"3. looks right on a phone - manual: only the owner has the device"

func TestCriteria(t *testing.T) {
	c := Criteria(good)
	if len(c) != 3 || c[0].Kind != "cmd" || c[1].Kind != "test" || c[2].Kind != "manual" {
		t.Fatalf("%+v", c)
	}
	if c[0].Proof != "grep -c '<title>' index.html" || c[0].Expect != "exit 0" {
		t.Errorf("cmd proof %q expect %q", c[0].Proof, c[0].Expect)
	}
	if p := LintProblems(good); len(p) != 0 {
		t.Errorf("lint %v", p)
	}
	inline := Criteria("Run from a clone. 1) a works test:test_a 2) b works cmd:true => exit 0")
	if len(inline) != 2 || inline[0].Proof != "test_a" || inline[1].Proof != "true" || inline[1].Expect != "exit 0" {
		t.Errorf("inline %+v", inline)
	}
	if Criteria("1. ran pytest: fine")[0].Kind != "" {
		t.Error("pytest: is not a test: proof")
	}
	dash := Criteria("- a cmd:true => 0\n- b manual: eyes")
	if len(dash) != 2 || dash[1].Kind != "manual" {
		t.Errorf("dash list %+v", dash)
	}
}

func TestLint(t *testing.T) {
	for in, want := range map[string]string{
		"":                                   "no acceptance criteria",
		"1. CI green\n2. x test:t_a":         "criterion 1 names no proof",
		"1. x cmd:true":                      "needs `=>",
		"1. x cmd:true => 0\n1. y manual: z": "numbered twice",
	} {
		p := LintProblems(in)
		if len(p) == 0 || !strings.Contains(strings.Join(p, ";"), want) {
			t.Errorf("%q: %v, want %q", in, p, want)
		}
	}
}

func TestExpect(t *testing.T) {
	for _, c := range []struct {
		exp  string
		rc   int
		out  string
		want bool
	}{{"exit 0", 0, "", true}, {"0", 1, "", false}, {"3", 0, "3\n", true}, {"2", 0, "1", false}, {"rc=1", 1, "", true}, {"empty", 0, " \n", true}, {"OK", 0, "Ran 3\nOK", true}, {"OK", 0, "FAILED", false}} {
		if ok, _ := ExpectOK(c.exp, c.rc, c.out); ok != c.want {
			t.Errorf("%+v: got %v", c, ok)
		}
	}
}

func TestKickoffCarriesCriterionText(t *testing.T) {
	k := Kickoff(&Run{Agent: "a", Branch: "b", Base: "main"}, &Task{ID: "T-1", Title: "t", Spec: "s",
		Acceptance: "1. start ctx is 33000 for a transcript with cache read 30000 - cmd:go test -run TestStartCtx => ok"})
	if !strings.Contains(k, "start ctx is 33000") || !strings.Contains(k, "cmd:go test -run TestStartCtx => ok") {
		t.Errorf("kickoff lost the criterion text or its proof: %q", k)
	}
}

func TestCriteriaProseNumbers(t *testing.T) {
	// From the pilot-2 backlog: a number in parentheses inside a criterion is prose, not a new criterion.
	in := "5. done path - a test of `factory done` with mode enforce -> done refused (exit 3) naming checklist; " +
		"with mode observe -> accepted cmd:true => exit 0\n6. docs - cmd:grep -c x y => 1\n" +
		"7. start ctx (input 1000, cache read 30000, cache write 2000) gives 33000 cmd:true => exit 0"
	c := Criteria(in)
	if len(c) != 3 || c[0].ID != 5 || c[1].ID != 6 || c[2].ID != 7 {
		t.Fatalf("got %+v", c)
	}
	if p := LintProblems(in); len(p) != 0 {
		t.Errorf("lint %v", p)
	}
	if !strings.Contains(c[0].Text, "(exit 3) naming") {
		t.Errorf("prose lost: %q", c[0].Text)
	}
	// A duplicate number at the start of a line is still reported.
	if p := LintProblems("1. a cmd:true => 0\n2. b cmd:true => 0\n2. c cmd:true => 0"); len(p) == 0 {
		t.Error("line-start duplicate not reported")
	}
}

func TestLintRejectsProseExpectations(t *testing.T) {
	for _, e := range []string{"at least 1", "At most 2", "more than 3", "less than 4", ">= 1", "<=2", "> 0", "<5", "greater than 1", "fewer than 3"} {
		p := LintProblems("1. x - cmd:grep -c a b => " + e)
		if len(p) != 1 || !strings.Contains(p[0], "exit 0") {
			t.Errorf("%q: %v", e, p)
		}
	}
}

func TestLintRejectsProseTestProof(t *testing.T) {
	for _, in := range []string{"test:tests/test_x.py passes", "test:foo_test.go has a case", "test:go/x/y_test.go", "test:tests/x::y"} {
		p := LintProblems("1. x - " + in)
		if len(p) != 1 || !strings.Contains(p[0], "cmd:") {
			t.Errorf("%q: %v", in, p)
		}
	}
	for _, in := range []string{"test:pnpm --filter web test", "test:go test ./internal/x", "test:tests/test_x.py", "test:tests.test_x.T.test_y", "test:./run.sh a", "test:scripts/run_tests.sh --fast", "test:bin/x --all", "test:tests/run all", "test:./run_tests.sh", "test:test-all.sh", "test:tests/run.py --fast"} {
		if p := LintProblems("1. x - " + in); len(p) != 0 {
			t.Errorf("%q: %v", in, p)
		}
	}
	lintRejectsRunnableProse(t)
}

func TestLintAcceptsT1876Acceptance(t *testing.T) {
	in := "1. a - cmd:true => OK\n2. b - cmd:true => True\n3. c - cmd:true => 6\n4. d - cmd:true => exit 0\n5. e - cmd:true => empty"
	if p := LintProblems(in); len(p) != 0 {
		t.Errorf("%v", p)
	}
}

func TestLintKeepsLiteralAngleExpectations(t *testing.T) {
	for _, e := range []string{"<nil>", "<html>", "greaterThan", "fewerItems"} {
		if p := LintProblems("1. x - cmd:true => " + e); len(p) != 0 {
			t.Errorf("%q: %v", e, p)
		}
	}
}

func TestLintPinnedText(t *testing.T) {
	const repo = "testdata/pinned"
	const pin = "go/internal/guard/contracts_test.go:8"
	const gone = `1. old calls gone - cmd:git grep -lE 'bin/factory|\bfactory (task|spawn)\b' -- roles/lead.md | wc -l | grep -x 0 => exit 0`
	for _, c := range []struct {
		name, spec, acceptance, want string
	}{
		{"T-2292 shape", "Rewrite the calls.\nDo NOT edit go/internal/guard, ci/guard_corpus.json or roles/settings.", gone, pin},
		{"fixed string", "do not change internal/guard.", "1. x - cmd:grep -cF 'factory spawn coder' roles/lead.md => 0", pin},
		{"basic regexp", "Never touch the guard package.", `1. x - cmd:grep -c 'zz\|spawn coder' roles/lead.md => 0`, pin},
		{"FILES exclusion", "FILES: roles/lead.md (not go/internal/guard).", gone, pin},
		{"passive", "go/internal/guard/ must not be edited.", gone, pin},
		{"no exclusion", "Rewrite the calls.\nFILES: roles/lead.md", gone, ""},
		{"not pinned", "Do not edit go/internal/guard.", "1. x - cmd:grep -c 'old wording' roles/lead.md => 0", ""},
		{"piped grep", "Do not edit go/internal/guard.", "1. x - cmd:git diff | grep -c 'factory spawn' => 0", ""},
		{"other path excluded", "Do not edit roles/settings.", gone, ""},
		{"only non-test files", "Do NOT edit any non-test file in go/internal/guard.", gone, ""},
		{"outside", "Do not change anything outside go/internal/guard.", gone, ""},
		{"test listed in FILES", "Do not edit go/internal/guard.\nFILES: roles/lead.md, go/internal/guard/*_test.go.", gone, ""},
		{"FILES test listed after a negated clause", "Do not edit go/internal/guard.\nFILES: no docs; internal/guard.", gone, ""},
		{"except its tests", "Do not edit go/internal/guard except its tests.", gone, ""},
		{"passive names another subject", "Move text out of go/internal/guard and generated files must not be edited.", gone, ""},
		{"quoted substitution", "Do not edit go/internal/guard.", `1. x - cmd:test "$(grep -c 'factory spawn coder' roles/lead.md)" = 0 => exit 0`, pin},
		{"rg valued flag", "Do not edit go/internal/guard.", "1. x - cmd:rg -g '*.md' 'factory spawn' roles => exit 1", pin},
		{"word anchors", "Do not edit go/internal/guard.", `1. x - cmd:grep -c '\<spawn\>' roles/lead.md => 0`, pin},
	} {
		p := PinnedTextProblems(c.spec, c.acceptance, repo)
		switch {
		case c.want == "" && len(p) != 0:
			t.Errorf("%s: want clean, got %v", c.name, p)
		case c.want != "" && (len(p) != 1 || !strings.Contains(p[0], c.want) || !strings.Contains(p[0], "editing go/internal/guard")):
			t.Errorf("%s: got %v, want %s", c.name, p, c.want)
		}
	}
}

// goRepo and pyRepo are project checkouts without and with a Python tests/ dir.
func goRepo(t *testing.T) string { return t.TempDir() }

func pyRepo(t *testing.T) string {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLintRejectsGoNameTestProof(t *testing.T) {
	for _, proof := range []string{"TestHeavyWrapperAllowsBuilds", "TestBossMerge/refused"} {
		p := RunnableTestProblems("1. x - test:"+proof, goRepo(t))
		if len(p) != 1 || !strings.HasPrefix(p[0], "criterion 1: ") || !strings.Contains(p[0], "Go test name") {
			t.Errorf("%s: %v", proof, p)
		}
	}
	// The gate rerun of the same proof gives the same message.
	if got, want := TestProofProblem("TestHeavyWrapperAllowsBuilds", false),
		RunnableTestProblems("1. x - test:TestHeavyWrapperAllowsBuilds", goRepo(t))[0]; "criterion 1: "+got != want {
		t.Errorf("gate %q, lint %q", got, want)
	}
	// With a tests/ dir the gate runs it as python3 -m unittest, as before; an unknown repo is not checked.
	for _, repo := range []string{pyRepo(t), ""} {
		if p := RunnableTestProblems("1. x - test:TestHeavyWrapperAllowsBuilds", repo); len(p) != 0 {
			t.Errorf("repo %q: %v", repo, p)
		}
	}
}

// lintRejectsRunnableProse is the filing half of TestLintRejectsProseTestProof: parenthesised text, prose and shell
// syntax errors that the gate would run as bash -c.
func lintRejectsRunnableProse(t *testing.T) {
	for _, proof := range []string{
		"TestBossMerge (subtests): boss merge without a review refused; merge with one passes",
		"go test ./internal/hm/ (the merge tests)",
		"TestBossMerge refuses a merge without a review",
		"TestBossMerge -count=1",
		"Boss merge refuses a merge without a review",
		"merge refused, review needed",
		"pnpm test 'unclosed",
	} {
		if _, err := exec.LookPath("bash"); err != nil && !strings.HasPrefix(proof, "TestBoss") && !strings.Contains(proof, ",") &&
			!strings.HasPrefix(proof, "Boss") {
			continue // a syntax error is found by bash -n
		}
		for _, repo := range []string{goRepo(t), pyRepo(t), ""} {
			if p := RunnableTestProblems("1. x - cmd:true => 0\n2. y - test:"+proof, repo); len(p) != 1 ||
				!strings.HasPrefix(p[0], "criterion 2: ") {
				t.Errorf("%q in %q: %v", proof, repo, p)
			}
		}
	}
	if _, err := exec.LookPath("bash"); err == nil {
		p := RunnableTestProblems("1. x - test:go test $(go list ./internal/...", "")
		if len(p) != 1 || !strings.Contains(p[0], "is a shell syntax error") || strings.Contains(p[0], "parenthesised") {
			t.Errorf("unclosed $(: %v", p)
		}
	}
}

func TestLintKeepsRunnerTestProof(t *testing.T) {
	for _, proof := range []string{"pnpm test", "pnpm --filter web test", "npm run test -- --run", "tests/test_x.py",
		"./scripts/test.sh --all", "CI=1 pnpm test", "go test ./internal/hm/ -run 'Test(Lint|Gate)'", "(cd web && pnpm test)",
		"go test $(go list ./internal/...)", "Rscript tests/run.R", "[ -x build/app ] && build/app --selftest",
		"$PYTHON -m pytest tests/", "make test SUITES=unit,", "R CMD check pkg", "Rscript runtests", "Tests/run_all.sh --verbose",
		"Runtests 'merge, review' suite"} {
		if p := RunnableTestProblems("1. x - test:"+proof, goRepo(t)); len(p) != 0 {
			t.Errorf("%q: %v", proof, p)
		}
	}
	for _, proof := range []string{"test_x.XTests.test_title", "tests.test_x.XTests.test_title", "pnpm test"} {
		if p := RunnableTestProblems("1. x - test:"+proof, pyRepo(t)); len(p) != 0 {
			t.Errorf("%q: %v", proof, p)
		}
	}
	// The rule is a filing rule: dispatch (LintProblems) still takes a filed Go-name proof.
	if p := LintProblems("1. x - test:TestHeavyWrapperAllowsBuilds"); len(p) != 0 {
		t.Errorf("dispatch: %v", p)
	}
}

func TestLintSuggestsCmdForm(t *testing.T) {
	want := `cmd: set -o pipefail; cd go && go test ./PKG/ -run TestHeavyWrapperAllowsBuilds -count=1 -v 2>&1 | ` +
		`grep -F -- "--- PASS: TestHeavyWrapperAllowsBuilds (" => exit 0`
	p := RunnableTestProblems("1. a - cmd:true => 0\n2. b - cmd:true => 0\n3. c - test:TestHeavyWrapperAllowsBuilds", goRepo(t))
	if len(p) != 1 || !strings.HasPrefix(p[0], "criterion 3: ") || !strings.HasSuffix(p[0], "use "+want) {
		t.Fatalf("%v", p)
	}
	// The suggestion is itself a criterion that passes the spec gate.
	if probs := LintProblems("1. x - " + want); len(probs) != 0 {
		t.Errorf("suggestion fails the gate: %v", probs)
	}
	// Parenthesised text after a Go name gets the same form; other prose the generic cmd: form.
	p = RunnableTestProblems("1. x - test:TestBossMerge (subtests): boss merge refused", goRepo(t))
	if len(p) != 1 || !strings.Contains(p[0], "-run TestBossMerge -count=1") {
		t.Errorf("%v", p)
	}
	p = RunnableTestProblems("1. x - test:Merge refused, review needed", goRepo(t))
	if len(p) != 1 || !strings.HasSuffix(p[0], "use cmd:<the exact test command> => exit 0") {
		t.Errorf("%v", p)
	}
}

// A PASS line does not establish that the test process succeeded: TestMain can fail afterwards.
func TestSuggestedGoProofRequiresSuccessfulTestProcess(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "go", "PKG")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go", "go.mod"), []byte("module proof-fixture\n\ngo 1.23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proof := Criteria("1. x - " + GoTestCmdForm("TestProof"))[0].Proof
	for _, tc := range []struct {
		name, source string
		pass         bool
	}{
		{"passes", "package proof\nimport \"testing\"\nfunc TestProof(t *testing.T) {}\n", true},
		{"fails after pass line", "package proof\nimport (\"testing\"; \"os\")\nfunc TestProof(t *testing.T) {}\nfunc TestMain(m *testing.M) {m.Run(); os.Exit(1)}\n", false},
		{"no matching test", "package proof\nimport \"testing\"\nfunc TestOther(t *testing.T) {}\n", false},
		{"prefix-named test only", "package proof\nimport \"testing\"\nfunc TestProofOther(t *testing.T) {}\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(pkg, "proof_test.go"), []byte(tc.source), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "-c", proof)
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Fatalf("pass=%v want %v: %v\n%s", err == nil, tc.pass, err, out)
			}
		})
	}
}

// T-2341: a literal dollar sign in a cmd: proof (the anchored -run '^Name$' of T-2328) is refused at filing, naming the
// criterion and the grep -F form; expansions pass, and the suggested form is itself a proof that files.
func TestCmdProofDollarAnchor(t *testing.T) {
	form := `go test ./PKG/ -run TestX -count=1 -v 2>&1 | grep -F -- "--- PASS: TestX ("`
	for _, proof := range []string{
		`cmd: cd go && go test ./internal/hm/ -run '^TestX$' -count=1 -v => exit 0`,
		`cmd: cd go && go test ./internal/hm/ -run "^TestX$" -count=1 -v => exit 0`,
		`cmd: cd go && go test ./internal/hm/ -run ^TestX$ -count=1 -v => exit 0`,
		`cmd: cd go && go test ./internal/hm/ -run=TestX\$ -count=1 -v => exit 0`,
		`test:go test ./internal/hm/ -run 'TestX$' -count=1`,
		`cmd: echo "$(cd go && go test ./internal/hm/ -run '^TestX$')" => ok`,
	} {
		p := LiteralDollarProblems("1. a - cmd:true => exit 0\n2. b - " + proof)
		if len(p) != 1 || !strings.HasPrefix(p[0], "criterion 2: ") || !strings.Contains(p[0], form) ||
			!strings.Contains(p[0], "literal dollar sign") {
			t.Errorf("%s: %v", proof, p)
		}
	}
	// A go test whose -run pattern is no plain name gets the form with Name to fill in; a proof that runs no go test
	// gets the grep -F hint, not a Go form.
	for _, proof := range []string{`cmd: go test ./x/ -run 'Test(A|B)$' => exit 0`, `cmd: go test ./x/ -run '^TestA$|^TestB$' => exit 0`,
		`cmd: go test ./x/ -run= -run "^TestA$|^TestB$" => exit 0`,
		`cmd: go test ./x -run '^TestA$' && go test ./y -run '^TestB$' => exit 0`} {
		if p := LiteralDollarProblems("1. a - " + proof); len(p) != 1 || !strings.Contains(p[0], "-run Name -count=1") {
			t.Errorf("regex -run %s: %v", proof, p)
		}
	}
	// go flags before test and a pipe right after the pattern still name the test.
	for _, proof := range []string{`cmd: go -C go test ./x/ -run '^TestX$' => exit 0`, `cmd: go test ./x/ -run '^TestX$'|grep ok => ok`,
		`cmd: (cd go && go test ./x/ -run '^TestX$') => exit 0`} {
		if p := LiteralDollarProblems("1. a - " + proof); len(p) != 1 || !strings.Contains(p[0], form) {
			t.Errorf("%s: %v", proof, p)
		}
	}
	for _, proof := range []string{`cmd: grep -c 'x$' f => 1`, `cmd: go test ./x/ -run TestA -v | grep -c 'ok$' => 1`, `cmd: echo $'a' => a`, `cmd: printf '%s' "cost $ 3" => cost`,
		`cmd: awk '{print $1}' f => x`} {
		if p := LiteralDollarProblems("1. a - " + proof); len(p) != 1 || strings.Contains(p[0], "use cmd:") ||
			!strings.Contains(p[0], "match fixed text with grep -F") || strings.Contains(p[0], "anchor") {
			t.Errorf("%s: %v", proof, p)
		}
	}
	for _, proof := range []string{
		`cmd: test -d "$HOME" => exit 0`,
		`cmd: sh -c 'exit 3'; echo "$?" => 3`,
		`cmd: test "$(git rev-parse HEAD)" = "${REF:-x}" => exit 0`,
		`cmd: echo $((1+1)) $1 $@ => 2`,
		`cmd: kill -0 $$ => exit 0`,
		`cmd: test -d "$HOME" # don't touch $HOME => exit 0`,
		"cmd: cd go\n# check $5 pricing text\ngo test ./x/ -run TestX => exit 0",
		`cmd: echo "$(printf "it's")" "$HOME" "$( (cd /; pwd) )" "$((1+2))" '(' => it`,
		`cmd: echo "$$" "$?" $[1+1] => 2`,
		`cmd: cd go && go test ./internal/hm/ -run '^TestX' -count=1 => exit 0`,
		`test:tests.test_x.T.test_dollar`,
		"manual: the owner reads '$5' on the page",
		GoTestCmdForm("TestX"),
	} {
		if p := LiteralDollarProblems("1. a - " + proof); len(p) != 0 {
			t.Errorf("%s: %v", proof, p)
		}
	}
	// The suggestion files: it passes the dispatch gate and the filing rules (it runs: TestSuggestedGoProofRequires...).
	want := "1. a - " + GoTestCmdForm("TestX")
	if p := append(FilingProblems(want), LiteralDollarProblems(want)...); len(p) != 0 || !strings.Contains(want, form) {
		t.Errorf("the suggestion: %v", p)
	}
	// Structural lint alone permits this syntax; DispatchProblems adds the transport check.
	if p := LintProblems(`1. a - cmd: go test ./x/ -run '^TestX$' => exit 0`); len(p) != 0 {
		t.Errorf("dispatch: %v", p)
	}
}

const docIndexWant = "FILES adds a doc under docs/ but not docs/README.md: TestDocumentationIndexContracts needs its index entry; add docs/README.md to FILES"

func TestDocsOnlySpecNeedsIndex(t *testing.T) {
	const spec = "Write the canary release notes.\nFILES: docs/releases/v0.6.0-canary.md. Change no other file."
	for _, repo := range []string{"", "testdata/pinned"} {
		if p := PinnedTextProblems(spec, "1. x - cmd:true => exit 0", repo); len(p) != 1 || p[0] != docIndexWant {
			t.Errorf("repo %q: got %v", repo, p)
		}
	}
}

func TestDocsSpecWithIndexPasses(t *testing.T) {
	for _, spec := range []string{
		"FILES: docs/releases/v0.6.0-canary.md, docs/README.md",
		"FILES: docs/releases/v0.6.0-canary.md (no code), docs/README.md",
	} {
		if p := PinnedTextProblems(spec, "1. x - cmd:true => exit 0", ""); len(p) != 0 {
			t.Errorf("%s: got %v", spec, p)
		}
	}
}

func TestNonDocsSpecUnaffected(t *testing.T) {
	if p := PinnedTextProblems("FILES: go/internal/hm/spec.go", "1. x - cmd:true => exit 0", ""); len(p) != 0 {
		t.Errorf("got %v", p)
	}
}
