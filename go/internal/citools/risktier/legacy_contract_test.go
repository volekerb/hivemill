package risktier

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Contracts retained from the 27-method Python classifier suite. The existing
// fixed-oracle tests cover binary ranges, rules errors, and general tier ordering.
func TestClassifierBoundaryContracts(t *testing.T) {
	rules, err := LoadRules(rulesPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		paths []string
		lines int
		want  string
	}{
		{[]string{"docs/a.md", "README.md", "docs/img/x.png"}, 500, "T0"},
		{[]string{"roles/plugins/x/SKILL.md"}, 10, "T1"},
		{[]string{"roles/plugins/x/SKILL.md"}, 300, "T2"},
		{[]string{"tests/test_a.py", "tests/fixtures/x.json"}, 400, "T1"},
		{[]string{"tests/harness.py"}, 400, "T2"},
		{[]string{"src/app.py"}, 150, "T1"},
		{[]string{"src/app.py"}, 151, "T2"},
		{[]string{"src/app.py"}, 600, "T2"},
		{[]string{"src/app.py"}, 601, "T3"},
		{[]string{"docs/a.md"}, 601, "T3"},
		{[]string{"ci/changelog.py"}, 5, "T1"},
	} {
		got, err := Tier(nil, c.paths, c.lines, rules)
		if err != nil || got != c.want {
			t.Errorf("%v/%d: %s %v, want %s", c.paths, c.lines, got, err, c.want)
		}
	}
	for _, p := range []string{".github/pull_request_template.md", ".github/workflows/tests.yml", "ci/public_text_guard.py", "ci/scrub_scan.py", "ci/guard_diff.py", "ci/test_count_gate.py", "roles/settings/coder.json.in", "roles/hooks/worker-guard.py", "go/internal/install/x.go", "scout/egress.py", "scout/nsbox.py", "scout/sandbox.py", "scout/workerbox.py", "ci/tier_rules.json", "roles/researcher.md", "roles/qa.md", "go/internal/guard/x.go", "go/internal/guard/sub/y_test.go", "go/cmd/worker-guard/main.go", "go/internal/shlex/x.go", "ci/guard_x/y.py", "ci/scrub_x/y.py", "ci/guard_x.py"} {
		got, err := Tier(nil, []string{p}, 5, rules)
		why, whyErr := Reasons(nil, []string{p}, 5, rules)
		if got != "T3" || err != nil || whyErr != nil || !reflect.DeepEqual(why, []string{"sensitive path " + p}) {
			t.Errorf("%s: %s %v %v %v", p, got, err, why, whyErr)
		}
	}
	for _, p := range []string{"roles/plugins/x/SKILL.md", "roles/plugins/x/y.md", "go/internal/other/x.go", "go/cmd/other/main.go", "go/internal/guardian/x.go"} {
		got, err := Tier(nil, []string{p}, 5, rules)
		why, whyErr := Reasons(nil, []string{p}, 5, rules)
		if got != "T1" || err != nil || whyErr != nil || len(why) != 0 {
			t.Errorf("%s: %s %v %v %v", p, got, err, why, whyErr)
		}
	}
	if MaxTier("", "") != "" {
		t.Fatal("two absent tiers must stay absent")
	}
}

func TestClassifierSensitiveDefinitionContracts(t *testing.T) {
	rules := defRules(t)
	for _, name := range []string{"cmd_judge", "judge_x", "mech_try", "red_main_check", "_judge_gate_and_merge", "_judge_slugs", "_red_main_check", "cmd_mech_merge", "tick_mech_merge", "train_merge", "train_ready", "train_lead_target", "record_merged", "cmd_verdict", "verify_merged_externally", "merge_freeze_refusal", "task_merge_lock", "ci_verdict", "clean_verdict"} {
		before := "def " + name + "(a):\n    return 1\n\ndef cmd_other(a):\n    return 1\n"
		diff := map[string][2]string{defPath: {before, strings.Replace(before, "return 1\n\ndef", "return 2\n\ndef", 1)}}
		got, err := Tier(diff, []string{defPath}, 3, rules)
		defs, de := SensitiveDefs(diff, rules)
		if got != "T3" || err != nil || de != nil || !reflect.DeepEqual(defs, []string{"lib/merge_policy.py:" + name}) {
			t.Errorf("%s: %s %v %v %v", name, got, err, defs, de)
		}
	}
	base := "SCHEMA = \"a\"\n\ndef cmd_inbox(a):\n    return 1\n\ndef cmd_judge(a):\n    return 1\n\ndef judge_gate(a):\n    return 1\n"
	for _, after := range []string{
		strings.Replace(base, "return 1\n\ndef judge_gate", "return 2\n\ndef judge_gate", 1),
		strings.Replace(base, "def judge_gate(a):\n    return 1", "def judge_gate(a):\n    return 2", 1),
		strings.Replace(base, `SCHEMA = "a"`, `SCHEMA = "b"`, 1),
		base + "\ndef judge_new(a):\n    return 0\n",
		"def broken(:\n",
		strings.Replace(base, "def judge_gate(a):\n    return 1\n", "", 1),
	} {
		got, err := Tier(map[string][2]string{defPath: {base, after}}, []string{defPath}, 3, rules)
		if got != "T3" || err != nil {
			t.Errorf("sensitive change: %s %v", got, err)
		}
	}
	before := "def cmd_inbox(a):\n    return 1\n"
	diff := map[string][2]string{defPath: {before, strings.Replace(before, "1", "2", 1)}}
	for _, c := range []struct {
		n    int
		want string
	}{{3, "T1"}, {300, "T2"}} {
		got, err := Tier(diff, []string{defPath}, c.n, rules)
		defs, de := SensitiveDefs(diff, rules)
		if got != c.want || err != nil || de != nil || len(defs) != 0 {
			t.Errorf("harmless %s: %s %v %v %v", defPath, got, err, defs, de)
		}
	}
}

func TestClassifierUnicodeAndRefContracts(t *testing.T) {
	f := baseFixture(t)
	base := f.git("rev-parse", "HEAD")
	f.write(".github/workflows/é.yml", "on: push\n")
	head := f.commit("unicode workflow")
	rules, err := LoadRules(rulesPath())
	if err != nil {
		t.Fatal(err)
	}
	got, why, err := ClassifyRange(f.dir, base, head, rules)
	if got != "T3" || err != nil || !strings.Contains(strings.Join(why, " "), "é.yml") {
		t.Fatalf("%s %v %v", got, why, err)
	}
	for _, refs := range [][2]string{{"--output=forbidden", head}, {base, "-x"}} {
		if _, _, err := ClassifyRange(f.dir, refs[0], refs[1], rules); err == nil {
			t.Fatal("option-like ref accepted", refs)
		}
	}
}

// The shipped rules keep their old-chain sensitive definitions until step 6 of
// docs/old-chain-deletion-map.md deletes the files they protect: each entry
// names a file that still exists and carries the full pattern list the
// definition tests use.
func TestShippedSensitiveDefsStayUntilRemoval(t *testing.T) {
	rules, err := LoadRules(rulesPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(rules.SensitiveDefs) != 2 {
		t.Fatalf("shipped sensitive_defs has %d entries, want 2 until step 6 (update this test with the rules)", len(rules.SensitiveDefs))
	}
	root := repoRoot(t)
	_, rerr := os.Stat(filepath.Join(root, "ci", "tier_rules.json"))
	extless := false
	for path, pats := range rules.SensitiveDefs {
		if !reflect.DeepEqual(pats, defPatterns) {
			t.Errorf("%s patterns %v, want %v", path, pats, defPatterns)
		}
		if !strings.HasPrefix(path, "bin/") {
			t.Errorf("%s: shipped sensitive_defs must stay on the old CLI under bin/ until step 6", path)
		}
		before := "def cmd_judge(a):\n    return 1\n"
		diff := map[string][2]string{path: {before, strings.Replace(before, "1", "2", 1)}}
		why, werr := Reasons(diff, []string{path}, 3, rules)
		if got, err := Tier(diff, []string{path}, 3, rules); got != "T3" || err != nil || werr != nil || !reflect.DeepEqual(why, []string{"sensitive def " + path + ":cmd_judge"}) {
			t.Errorf("%s: changed cmd_judge under shipped rules: %s %v %v %v, want T3 from the def only", path, got, err, why, werr)
		}
		harmless := "def cmd_inbox(a):\n    return 1\n"
		hdiff := map[string][2]string{path: {harmless, strings.Replace(harmless, "1", "2", 1)}}
		if got, err := Tier(hdiff, []string{path}, 3, rules); got != "T1" || err != nil {
			t.Errorf("%s: harmless change under shipped rules: %s %v, want T1", path, got, err)
		}
		if !strings.Contains(filepath.Base(path), ".") {
			extless = true
		}
		if rerr != nil {
			continue // go/ extracted alone: the protected files are outside it
		}
		if _, err := os.Stat(filepath.Join(root, path)); err != nil {
			t.Errorf("%s: protected file missing (%v); remove its entry and update this test in the same change", path, err)
		}
	}
	if !extless {
		t.Error("shipped sensitive_defs lost its extensionless entry (the old CLI launcher)")
	}
}
