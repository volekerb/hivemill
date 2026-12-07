package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Contracts retained from the six Python standing-rule tests. Historical command
// references remain preserved; validation instructions follow the native workflow.
func TestRoleStandingRules(t *testing.T) {
	rules := map[string][]string{
		"_common.md":  {"Only the runner (`hivemill daemon`, `run T`) starts Claude", "owner exception", "M347", "is set and is not your name", "A denied command stays denied", "L-022", "L-024"},
		"boss.md":     {"Only the boss creates goals", "Batch owner questions", "M833", "verbatim", "every automated writer", "restart the planner once idle with `hivemill planner stop`, then `planner start`", "owner-reserved", "2 daytime hours", "L-025"},
		"director.md": {"Never create goals", "verbatim", "Approve internal designs yourself", "restriction-check", "relaunch each affected boss/lead (relaunch: not supported in hivemill)", "mergeable", "M833", "2 daytime hours", "owner-decisions", "L-025"},
		"lead.md":     {"factory stop", "spec-change", "worker-brief", "read-only `goal show <own goal>`", "merge origin/main", "mergeable", "pr-triage", "owner exception", "L-020", "L-025", "idle workers next to waiting PRs"},
		"coder.md":    {"git merge origin/main", "native Go test counts", "replacement coverage", "M640"},
		"reviewer.md": {"ci-test-count-gate count <checkout-directory>", "replacement coverage", "M640"},
	}
	for _, rel := range []string{"roles/coder.md", "roles/qa.md", "roles/reviewer.md", "roles/plugins/coder/coder-skills/skills/pr-description/SKILL.md"} {
		text := roleAsset(t, rel)
		absentPluginText(t, text, "python3 ci/affected.py", "count `def test_`", "CI's `unittest` job", "FULL needed: rely on CI")
		requirePluginText(t, text, "docs/testing.md", "replacement coverage", "incomplete evidence", "runner owns")
	}
	const heading = "## Standing rules (lessons)"
	source := regexp.MustCompile(`\((?:[A-Z]-?\d+[^()]*)\)\.?$`)
	for name, phrases := range rules {
		text := roleAsset(t, "roles/"+name)
		if strings.Count(text, heading) != 1 {
			t.Fatalf("%s: expected one standing-rules heading", name)
		}
		_, section, _ := strings.Cut(text, heading)
		requirePluginText(t, section, phrases...)
		count := 0
		for _, line := range strings.Split(section, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			count++
			if !strings.HasPrefix(line, "- ") || !source.MatchString(line) {
				t.Errorf("%s: rule lacks bullet/source or section is not last: %s", name, line)
			}
		}
		if count == 0 {
			t.Errorf("%s: empty standing rules", name)
		}
		title := strings.SplitN(text, "\n", 2)[0]
		prefix := "# Role:"
		if name == "_common.md" {
			prefix = "# Factory operating rules"
		}
		if !strings.HasPrefix(title, prefix) {
			t.Errorf("%s: wrong title", name)
		}
	}
}

func TestRoleDirectorDeliveryContract(t *testing.T) {
	text := roleAsset(t, "roles/director.md")
	absentPluginText(t, text, "keep the question open")
	requirePluginText(t, text,
		"## Delivery ownership (owner M7486)", "- **D1** You own on-time delivery of every active goal; leads are optional helpers, not gatekeepers.", "- **D2** You may spawn pm/coder/qa/reviewer for any goal yourself, inside owner caps (max_live_agents / max_live_leads: not supported in hivemill; nearest `hivemill config max_concurrent`; M5894).", "- **D3** Keep a delivery plan per active goal current: remaining tasks, target date, critical path, risks.", "- **D4** Daily report: each goal's done/total vs plan and every slip with its recovery action; a slip without one counts against R7.", "- **D5** Lead-less dispatch: a ready task whose lead is parked or idle gets its worker from you, P1 first (M7462).", "use the delivery skill.")
}

func TestRoleDirectorSkillContracts(t *testing.T) {
	base := "roles/plugins/director"
	for _, p := range []string{"README.md", "factory-director/.claude-plugin/plugin.json"} {
		st, err := os.Stat(filepath.Join(g2RepoRoot(t), base, p))
		if err != nil || !st.Mode().IsRegular() {
			t.Fatal("missing director asset", p, err)
		}
	}
	dir := base + "/factory-director/skills"
	entries, err := os.ReadDir(filepath.Join(g2RepoRoot(t), dir))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{"close-goal", "cycle-procedures", "delivery", "lanes-and-holds", "owner-decisions", "restriction-check", "utilization"}
	if !slices.Equal(names, want) {
		t.Fatalf("director skills %v", names)
	}
	texts := map[string]string{}
	fmRE := regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`)
	nameRE := regexp.MustCompile(`(?m)^name:\s*(\S+)\s*$`)
	descRE := regexp.MustCompile(`(?m)^description:\s*(.+)$`)
	for _, name := range names {
		text := roleAsset(t, dir+"/"+name+"/SKILL.md")
		texts[name] = text
		fm := fmRE.FindStringSubmatch(text)
		if len(fm) != 2 {
			t.Fatalf("%s: missing front matter", name)
		}
		n, d := nameRE.FindStringSubmatch(fm[1]), descRE.FindStringSubmatch(fm[1])
		if len(n) != 2 || n[1] != name || len(d) != 2 || !strings.Contains(d[1], "Use when") {
			t.Errorf("%s: invalid front matter", name)
		}
		if len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) >= 70 {
			t.Errorf("%s: exceeds line limit", name)
		}
	}
	requirePluginText(t, texts["owner-decisions"], "M833", "M407", "third-party code", "security changes", "new recurring cost", "irreversible", "how the owner works", "2 daytime hours", "NEVER defaulted")
	requirePluginText(t, texts["delivery"], "M7486", "M5894", "M7462", "recovery action", "R7")
	requirePluginText(t, texts["restriction-check"], "tick", "judge", "cleaner", "factory-tick", "M733")
	requirePluginText(t, texts["lanes-and-holds"], "L1 No lane by file name.", "L2 Before blocking a task for a file, run `lane-check plan <branch> --against-open`.", "L3 A task not yet started that will edit a large shared file starts anyway.", "L4 A lane block that remains must name the one PR it waits for", "H1 A judge hold names one unblocking event that someone is working on now, and who.", "H2 Never hold a PASS/PASS green PR for post-merge evidence", "H3 Never set one hold on many PRs.", "H4 A hold on a reviewer+QA PASS PR expires after 2 h (tick unit hold_expiry, docs/judge-hold-expiry.md).", "boss-approved M<id>", "H5 QA could not run a command (sandbox denial): do not hold the PR for a later re-QA.", "reviewer PASS, QA PASS and green CI")
	absentPluginText(t, texts["owner-decisions"], "kept open")
	requirePluginText(t, texts["cycle-procedures"], "MemAvailable is under 1.5 GB", "Weekly usage over 75%")
	requirePluginText(t, texts["close-goal"], "The old status-to-done shortcut is refused for you")
	if len(texts["lanes-and-holds"]) > 4500 {
		t.Error("lanes-and-holds exceeds byte budget")
	}
	if strings.Count(texts["cycle-procedures"], "Lanes and judge holds: use the lanes-and-holds skill before blocking a task for a file or setting a hold.") != 1 {
		t.Error("cycle skill must refer to lanes-and-holds once")
	}
}
