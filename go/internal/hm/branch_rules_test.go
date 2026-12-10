package hm

import (
	"strings"
	"testing"
)

func TestEffectiveBranchRules(t *testing.T) {
	for _, tc := range []struct {
		name, classic, rules string
		rc                   int
		want                 bool
	}{
		{"non-strict classic and no rules", "false", "[[]]", 0, true},
		{"strict rules override classic", "false", `[[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true}}]]`, 0, false},
		{"later page strict", "false", `[[{"type":"deletion"}],[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true}}]]`, 0, false},
		{"rules unavailable", "false", "", 1, false},
		{"malformed rules", "false", "{", 0, false},
		{"null page", "false", "[null]", 0, false},
		{"missing strict parameter", "false", `[[{"type":"required_status_checks","parameters":{}}]]`, 0, false},
		{"merge queue", "false", `[[{"type":"merge_queue"}]]`, 0, false},
		{"strict classic", "true", "[[]]", 0, false},
		{"strict flag without required checks", "no-required-checks", "[[]]", 0, true},
		{"unreadable classic output", "", "[[]]", 0, false},
		{"null strict", "null", "[[]]", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := testRunner(t, "")
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				joined := strings.Join(args, " ")
				if strings.Contains(joined, "/protection") {
					return 0, tc.classic, ""
				}
				if !strings.Contains(joined, "/rules/branches/main") || !strings.Contains(joined, "--paginate") || !strings.Contains(joined, "--slurp") {
					t.Fatalf("unexpected query %v", args)
				}
				return tc.rc, tc.rules, ""
			}
			if got := r.protectionNotStrict("zz-test/www", "main"); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestEffectiveRulesPolledBaseAndCache(t *testing.T) {
	r, s := testRunner(t, "")
	r.poll = &prPoll{bases: map[string]*basePoll{baseKey("zz-test/www", "main"): {ProtectionKnown: true, NotStrict: true}}}
	calls := 0
	r.Tools.GH = func(_ string, args ...string) (int, string, string) { calls++; return 0, "[[]]", "" }
	// The old classic-only cache must not authorize skipping the rules request.
	if err := s.SetMeta("stale_strict:zz-test/www:main", "false 2099-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if !r.protectionNotStrict("zz-test/www", "main") || !r.protectionNotStrict("zz-test/www", "main") || calls != 1 {
		t.Fatalf("rules cache: calls=%d", calls)
	}
	r.poll.bases[baseKey("zz-test/www", "main")].NotStrict = false
	if r.protectionNotStrict("zz-test/www", "main") {
		t.Fatal("cached rules overrode fresh strict classic protection")
	}
	delete(r.poll.bases, baseKey("zz-test/www", "main"))
	if r.protectionNotStrict("zz-test/www", "main") {
		t.Fatal("missing poll authorized a merge")
	}
}
func TestEffectiveRulesClassicAbsenceIsNotAccessFailure(t *testing.T) {
	for _, msg := range []string{"gh: Branch not protected (HTTP 404)", "gh: Not Found (HTTP 404)", "gh: Forbidden (HTTP 403)"} {
		t.Run(msg, func(t *testing.T) {
			r, _ := testRunner(t, "")
			rules := 0
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				if strings.Contains(strings.Join(args, " "), "/protection") {
					return 1, "", msg
				}
				rules++
				return 0, "[[]]", ""
			}
			want := strings.Contains(msg, "Branch not protected")
			if got := r.protectionNotStrict("zz-test/www", "main"); got != want || rules != btoi(want) {
				t.Fatalf("got=%v rules=%d", got, rules)
			}
		})
	}
}

func TestEffectiveRulesBatchedProtectionEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, ref string
		rc        int
		want      bool
	}{
		{"confirmed absence", `{"branchProtectionRule":null}`, 0, true},
		{"non-strict", `{"branchProtectionRule":{"requiresStrictStatusChecks":false}}`, 0, true},
		{"strict", `{"branchProtectionRule":{"requiresStrictStatusChecks":true}}`, 0, false},
		{"strict with required checks", `{"branchProtectionRule":{"requiresStatusChecks":true,"requiresStrictStatusChecks":true}}`, 0, false},
		{"strict flag without required checks", `{"branchProtectionRule":{"requiresStatusChecks":false,"requiresStrictStatusChecks":true}}`, 0, true},
		{"no required checks, strict unknown", `{"branchProtectionRule":{"requiresStatusChecks":false}}`, 0, false},
		{"missing field", `{}`, 0, false},
		{"missing strict", `{"branchProtectionRule":{}}`, 0, false},
		{"partial error", `{"branchProtectionRule":null}`, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := testRunner(t, "")
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				if len(args) > 1 && args[1] == "graphql" {
					return tc.rc, `{"data":{"r0":{"b0":` + tc.ref + `}}}`, ""
				}
				return 0, "[[]]", ""
			}
			r.poll = r.pollPRs([]Run{{PRURL: "https://github.com/zz-test/www/pull/1", Base: "main", State: Working}})
			if got := r.protectionNotStrict("zz-test/www", "main"); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

// A failed observation is not permission, and must not hide a successful retry.
func TestEffectiveRulesReadFailureDoesNotCache(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		rc        int
	}{
		{"unavailable", "[[]]", 1},
		{"malformed", "{", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s := testRunner(t, "")
			calls := 0
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				if strings.Contains(strings.Join(args, " "), "/protection") {
					return 1, "", "gh: Branch not protected (HTTP 404)"
				}
				calls++
				if calls == 1 {
					return tc.rc, tc.out, ""
				}
				return 0, "[[]]", ""
			}
			if r.protectionNotStrict("zz-test/www", "main") || s.Meta("stale_rules:v1:zz-test/www:main") != "" {
				t.Fatal("failed rules read authorized or cached a decision")
			}
			if !r.protectionNotStrict("zz-test/www", "main") || !r.protectionNotStrict("zz-test/www", "main") || calls != 2 {
				t.Fatalf("successful retry was not cached: calls=%d", calls)
			}
		})
	}
}
