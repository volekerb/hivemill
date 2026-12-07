package hm

import (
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
