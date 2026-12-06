package risktier

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const defSrc = "def cmd_other():\n    return 1\n\n\ndef cmd_judge():\n    return 1\n\n\ndef judge_pick():\n    return 1\n\n\ndef helper():\n    return 1\n\n\nSCHEMA = 1\n"

func baseFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.write(defPath, defSrc)
	f.write("tests/test_a.py", "x = 1\n")
	f.write("tests/fixtures/f.txt", "f\n")
	f.write("src/app.py", "x = 1\n")
	f.write("docs/a.md", "# a\n")
	f.write("README.md", "hi\n")
	f.write("roles/hooks/h.sh", "echo\n")
	f.write("roles/role.md", "# r\n")
	f.write("roles/plugins/x/y.md", "# y\n")
	f.write("ci/tier_rules.json", defRulesJSON(t))
	f.commit("base")
	return f
}

// rulesPath is the testdata copy of ci/tier_rules.json: tests must not read outside go/ (the merge gate extracts only
// go/). TestRulesCopyMatchesRepo keeps the copy honest whenever the real file is present.
func rulesPath() string {
	p, err := filepath.Abs(filepath.Join("testdata", "tier_rules.json"))
	if err != nil {
		panic(err)
	}
	return p
}

func readRules(t *testing.T) string {
	b, err := os.ReadFile(rulesPath())
	if err != nil {
		t.Fatalf("testdata rules missing: %v", err)
	}
	return string(b)
}

func TestRulesCopyMatchesRepo(t *testing.T) {
	real, err := os.ReadFile(filepath.Join(repoRoot(t), "ci", "tier_rules.json"))
	if err != nil {
		t.Skipf("ci/tier_rules.json not present (go/ extracted alone): %v", err)
	}
	if string(real) != readRules(t) {
		t.Errorf("testdata/tier_rules.json differs from ci/tier_rules.json: copy it again (cp ci/tier_rules.json go/internal/citools/risktier/testdata/)")
	}
}

// defPath is a fixture Python file with sensitive top-level defs. The shipped rules name no such file, so the
// sensitive-def tests add one to a copy of them.
const defPath = "lib/merge_policy.py"

var defPatterns = []string{
	"cmd_judge", "cmd_verdict", "judge_*", "_judge_*", "train_*", "record_merged", "verify_merged_externally", "merge_freeze_refusal", "task_merge_lock", "ci_verdict", "clean_verdict", "mech_*", "cmd_mech_merge", "tick_mech_merge", "red_main_*", "_red_main_*", "verdict_carries", "head_has_main", "verified_main", "refresh_branch", "gate*",
	"git_config_guard", "noreply_email", "_push_policy", "require_role", "OWNER_CAP_KEYS", "DEFAULT_CONFIG", "SCHEMA",
	"<stmt>",
}

// defRules is the shipped rules with sensitive_defs set to {defPath: defPatterns}.
func defRules(t *testing.T) Rules {
	t.Helper()
	rules, err := LoadRules(rulesPath())
	if err != nil {
		t.Fatal(err)
	}
	rules.SensitiveDefs = map[string][]string{defPath: defPatterns}
	return rules
}

// defRulesJSON is defRules as a rules file, for the git fixtures.
func defRulesJSON(t *testing.T) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readRules(t)), &m); err != nil {
		t.Fatal(err)
	}
	m["sensitive_defs"] = map[string][]string{defPath: defPatterns}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func lines(n int) string { return strings.Repeat("y = 1\n", n) }

type scenario struct {
	name   string
	mutate func(f *fixture)
	want   string // independent expected tier
}

var scenarios = []scenario{
	{"docs only", func(f *fixture) { f.write("docs/a.md", "# a2\n"); f.write("README.md", "yo\n") }, "T0"},
	{"roles markdown is not docs", func(f *fixture) { f.write("roles/plugins/x/y.md", "# y2\n") }, "T1"},
	{"tests only, large", func(f *fixture) { f.write("tests/test_a.py", lines(300)) }, "T1"},
	{"tests fixtures only", func(f *fixture) { f.write("tests/fixtures/f.txt", lines(300)) }, "T1"},
	{"small change", func(f *fixture) { f.write("src/app.py", "x = 2\n") }, "T1"},
	{"medium change", func(f *fixture) { f.write("src/app.py", lines(200)) }, "T2"},
	{"large change", func(f *fixture) { f.write("src/app.py", lines(650)) }, "T3"},
	{"sensitive path", func(f *fixture) { f.write("roles/hooks/h.sh", "echo 2\n") }, "T3"},
	{"sensitive roles markdown", func(f *fixture) { f.write("roles/role.md", "# r2\n") }, "T3"},
	{"sensitive def", func(f *fixture) {
		f.write(defPath, strings.Replace(defSrc, "def cmd_judge():\n    return 1", "def cmd_judge():\n    return 2", 1))
	}, "T3"},
	{"sensitive def by glob", func(f *fixture) {
		f.write(defPath, strings.Replace(defSrc, "def judge_pick():\n    return 1", "def judge_pick():\n    return 2", 1))
	}, "T3"},
	{"top-level statement in def file", func(f *fixture) { f.write(defPath, defSrc+"import os\n") }, "T3"},
	{"harmless def", func(f *fixture) {
		f.write(defPath, strings.Replace(defSrc, "def helper():\n    return 1", "def helper():\n    return 2", 1))
	}, "T1"},
	{"unreadable sensitive file", func(f *fixture) { f.write(defPath, "x = (1,\n") }, "T3"},
	{"binary file counts as large", func(f *fixture) { f.write("src/blob.bin", "\x00\x01\x00bin\x00") }, "T3"},
	{"deleted sensitive file", func(f *fixture) { f.remove(defPath) }, "T3"},
	{"empty diff", func(f *fixture) {}, "T1"},
}

type result struct {
	Tier    string   `json:"tier"`
	Reasons []string `json:"reasons"`
}

// Captured from the Python implementation at 790742bc after both parity suites
// passed; T-2249 edited it by hand (see testdata/README.md): renamed old-CLI fixture paths and one pure case not captured from Python. The fixed oracle preserves tiers and explanations without a runtime dependency.
func riskExpectations(t *testing.T) (map[string]result, map[string]string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "classifications.json"))
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Ranges map[string]result `json:"ranges"`
		Pure   map[string]string `json:"pure"`
	}
	if err := json.Unmarshal(b, &oracle); err != nil {
		t.Fatal(err)
	}
	if len(oracle.Ranges) != 17 || len(oracle.Pure) != 15 {
		t.Fatal("incomplete classification oracle")
	}
	return oracle.Ranges, oracle.Pure
}

func TestRiskRangeExpectations(t *testing.T) {
	expected, _ := riskExpectations(t)
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			f := baseFixture(t)
			base := f.git("rev-parse", "HEAD")
			sc.mutate(f)
			head := f.commit("head")
			rulesPath := filepath.Join(f.dir, "ci", "tier_rules.json")
			want, ok := expected[sc.name]
			if !ok {
				t.Fatalf("missing expectation: %s", sc.name)
			}
			rules, err := LoadRules(rulesPath)
			if err != nil {
				t.Fatal(err)
			}
			tier, reasons, err := ClassifyRange(f.dir, base, head, rules)
			if err != nil {
				t.Fatal(err)
			}
			if reasons == nil {
				reasons = []string{}
			}
			if want.Reasons == nil {
				want.Reasons = []string{}
			}
			if tier != want.Tier || !reflect.DeepEqual(reasons, want.Reasons) {
				t.Errorf("go %s %q, expected %s %q", tier, reasons, want.Tier, want.Reasons)
			}
			if tier != sc.want {
				t.Errorf("tier = %s, want %s", tier, sc.want)
			}
			// the command prints the same tier and reasons
			out, _, ccode := runGo(Main, "--root", f.dir, "--base", base, "--head", head)
			wantOut := tier + "\n"
			for _, r := range reasons {
				wantOut += "reason: " + r + "\n"
			}
			if ccode != 0 || out != wantOut {
				t.Errorf("command: exit %d %q, want %q", ccode, out, wantOut)
			}
		})
	}
}

// Pure classifier expectations include rule shapes the git fixtures do not reach.
func TestRiskTierExpectations(t *testing.T) {
	_, expected := riskExpectations(t)
	rules, err := LoadRules(rulesPath())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		paths []string
		lines int
	}{
		{[]string{"docs/x.md", "README.md"}, 10},
		{[]string{"docs/x.md", "ci/x.py"}, 10},
		{[]string{"ci/x.py"}, 151},
		{[]string{"tests/test_x.py", "tests/fixtures/a/b.json"}, 500},
		{[]string{"tests/helper.py"}, 500},
		{[]string{"roles/plugins/p/readme.md"}, 5},
		{[]string{"roles/role.md"}, 5},
		{[]string{"roles/a/b/c.md"}, 5},
		{[]string{"go/internal/guard/x.go"}, 1},
		{[]string{"go/internal/other/x.go"}, 1},
		{[]string{"ci/tier_rules.json"}, 1},
		{[]string{"ci/guard_corpus.json"}, 1},
		{[]string{}, 0},
		{[]string{"a.txt"}, 600},
		{[]string{"a.txt"}, 601},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%v/%d", c.paths, c.lines)
		t.Run(name, func(t *testing.T) {
			want, ok := expected[name]
			if !ok {
				t.Fatalf("missing expectation: %s", name)
			}
			got, err := Tier(map[string][2]string{}, c.paths, c.lines, rules)
			if err != nil {
				t.Fatal(err)
			}
			why, _ := Reasons(map[string][2]string{}, c.paths, c.lines, rules)
			if g := got + "|" + strings.Join(why, ";"); g != want {
				t.Errorf("go %q, expected %q", g, want)
			}
		})
	}
}

func TestMaxTier(t *testing.T) {
	cases := [][3]string{{"T1", "T3", "T3"}, {"T3", "T1", "T3"}, {"", "T2", "T2"}, {"T2", "", "T2"}, {"T0", "T0", "T0"}}
	for _, c := range cases {
		if got := MaxTier(c[0], c[1]); got != c[2] {
			t.Errorf("MaxTier(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestLoadRulesFailsClosed(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	missingKey := filepath.Join(dir, "r.json")
	os.WriteFile(missingKey, []byte(`{"docs_globs": []}`), 0o644)
	for _, p := range []string{filepath.Join(dir, "absent.json"), missingKey} {
		if _, err := LoadRules(p); err == nil || !strings.Contains(err.Error(), "restore ci/tier_rules.json") {
			t.Errorf("LoadRules(%s) = %v, want an error naming the fix", p, err)
		}
	}
	_, se, code := runGo(Main, "--base", "HEAD", "--rules", filepath.Join(dir, "absent.json"))
	if code != 2 || !strings.Contains(se, "cannot load tier rules") {
		t.Errorf("command with bad rules: exit %d %q, want 2", code, se)
	}
	f := baseFixture(t)
	if _, _, code := runGo(Main, "--root", f.dir, "--base", "--evil"); code == 0 {
		t.Errorf("a ref starting with '-' must be refused")
	}
	if _, _, err := ClassifyRange(f.dir, "-x", "HEAD", Rules{}); err == nil {
		t.Errorf("ClassifyRange accepted a ref starting with '-'")
	}
}

func TestNativeSensitivePaths(t *testing.T) {
	rules, err := LoadRules(rulesPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"go/internal/guard/check.go", "go/internal/hm/gate.go", "go/internal/hm/cigate.go",
		"go/internal/hm/merge.go", "go/internal/hm/merguard.go", "go/internal/hm/judge.go",
		"go/internal/hm/config.go", "go/internal/hm/store.go", "go/internal/hm/tierrules.go",
		"go/internal/hm/assets/tier_rules.json", "go/internal/citools/tier/tier.go",
		"go/internal/install/install.go", "go/cmd/hivemill-install/main.go",
	} {
		got, err := Tier(nil, []string{p}, 1, rules)
		if err != nil || got != "T3" {
			t.Errorf("%s: %s %v", p, got, err)
		}
	}
	for _, p := range []string{"go/internal/hm/assets/prompt.md", "plugins/example/SKILL.md"} {
		got, err := Tier(nil, []string{p}, 1, rules)
		if err != nil || got == "T0" {
			t.Errorf("runtime prompt treated as docs: %s %s %v", p, got, err)
		}
	}
}

func TestEmbeddedRulesMatchFixture(t *testing.T) {
	// This path remains available when the merge gate extracts only go/.
	p := filepath.Join("..", "..", "hm", "assets", "tier_rules.json")
	embedded, err := os.ReadFile(p)
	if err != nil || string(embedded) != readRules(t) {
		t.Fatalf("embedded rules differ: %v", err)
	}
}
