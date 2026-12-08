package guard

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Contracts migrated from the retained Python prompt-rule suites. Role content
// remains unchanged, including explicit legacy handoff procedures.
func TestPlanningGuidanceContracts(t *testing.T) {
	for path, phrases := range map[string][]string{
		"roles/plugins/pm/pm-skills/skills/plan-quality/SKILL.md":        {"the spec must list every consumer", "a case that gets blocked and a case that is let through", "Tasks that edit the same file run in sequence", "never only a note, a message or a reviewer nit", "lists every code path that reads that column", "restate the whole rule with at least one input -> expected output example", "never edit the same docs page or page list", "Never compress existing rule wording to fit", "against P1-P8 before you report the plan ready"},
		"roles/plugins/pm/pm-skills/skills/acceptance-template/SKILL.md": {"Every acceptance item is `N. <claim> - <runnable command> -> <expected result>`", "checked with `grep -nF '<exact text>' <file>`", "git diff origin/main -- <file> | grep '^-' | grep -v '^--- a/'", "A role prompt delta states the headroom (plan-quality P8)", "A spec without RISKS is not ready.", "see plan-quality P2; do not restate it", "never call the 'advisor' tool.\""},
		"roles/plugins/lead/factory-lead/skills/worker-brief/SKILL.md":   {"numbered acceptance items in the DB before spawn (P4)", "Spawn the judge only after `gh pr checks <url>` shows no pending check"},
		"roles/plugins/lead/factory-lead/skills/fix-loop/SKILL.md":       {"it produced nothing (L1)", "\"attempt N of 3\"", "Diagnose before the third attempt (L3)", "do not respawn a coder (L4)", "Respawn the same verifier, not a coder (L6)"},
	} {
		requirePluginText(t, roleAsset(t, path), phrases...)
	}
	requirePluginText(t, roleAsset(t, "roles/pm.md"), "pm-skills:acceptance-template")
	requirePluginText(t, roleAsset(t, "roles/lead.md"), "Retries, stalls and the third attempt: follow the fix-loop skill.", "factory spawn coder --task T", "factory spawn reviewer --task T", "factory spawn qa --task T", "factory spawn judge --task T", "factory spawn pm --task", "**Three attempts", "factory report")
	requirePluginText(t, roleAsset(t, "roles/plugins/lead/factory-lead/skills/fix-loop/SKILL.md"), "factory msg staff-engineer", "--kind request", "spec-change skill")
}
func TestAcceptanceDeletionPipeline(t *testing.T) {
	text := roleAsset(t, "roles/plugins/pm/pm-skills/skills/acceptance-template/SKILL.md")
	absentPluginText(t, text, "grep '^-[^-]'")
	var pipeline string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "3. additions only") {
			_, tail, ok := strings.Cut(line, "| ")
			if !ok {
				t.Fatal("pipeline missing")
			}
			pipeline, _, _ = strings.Cut(tail, " -> ")
			break
		}
	}
	if pipeline != "grep '^-' | grep -v '^--- a/'" {
		t.Fatalf("unexpected deletion pipeline %q", pipeline)
	}
	for _, deleted := range []string{"-- bullet", "-", "-plain", ""} {
		input := "--- a/f\n+++ b/f\n@@ -1 +1 @@\n"
		want := ""
		if deleted != "" {
			input += deleted + "\n"
			want = deleted + "\n"
		}
		input += "+new\n"
		cmd := exec.Command("sh", "-c", pipeline)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.Output()
		if string(out) != want {
			t.Fatalf("deleted %q: output %q, want %q", deleted, out, want)
		}
		if deleted != "" && err != nil {
			t.Fatal(err)
		}
		if deleted == "" {
			if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 {
				t.Fatalf("no deletion: want grep exit1, got %v", err)
			}
		}
	}
}
func TestReviewRoleGuidanceContracts(t *testing.T) {
	for path, phrases := range map[string][]string{
		"roles/reviewer.md": {"Nits never cause FAIL", "RESOLVED, OPEN or DECLINED", "never claim \"X is unused\"", "every file the diff deletes", "at least 3 ways around the change", "in a task whose spec does not ask for it", "copied verbatim from a third-party repo", "Stale base (S1)", "factory task show <T>", "gh pr view <url>", "gh pr diff <url>", "gh pr comment <url> --body-file <path>", "factory verdict <T> --pass|--fail", "## Gates", "factory done"},
		"roles/qa.md":       {"no tests for changed behavior or fewer than claimed is a FAIL", "failing with the fix reverted", "RESOLVED or OPEN before the full pass", "An untested acceptance criterion is blocking", "lists EVERY numbered acceptance item", "Stale base (S1)", "a coder who never merged main is still FAIL", "factory task show <T>", "gh pr view <url>", "gh pr diff <url>", "factory verdict <T> --pass --summary -", "## Gates", "--fail", "gh pr comment <url> --body-file <path>", "factory done"},
		"roles/judge.md":    {"\"PASS\" is a gate state", "do not run your own investigation", "insufficient evidence:", "Stale base (J4)", "docs/verdict-carry-over.md", "not code authorship", "one plain Bash call via run_in_background; no ; && | & or redirect; read the exit status from the tool result", "hivemill task show <T>", "gh pr view <url> --comments", "gh pr checks <url>", "why it is safe to merge", "what must change", "(done: not supported in hivemill)"},
	} {
		requirePluginText(t, roleAsset(t, path), phrases...)
	}
	text := roleAsset(t, "roles/qa.md")
	line := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, "(Q6)") {
			line = l
			break
		}
	}
	// Q6 checks pages through the obs handler tests: QA may not start `hivemill obs`, and prompts show no python3 command.
	requirePluginText(t, line, "no live server and no port", "obs handler tests", "on the head under review and in the merged checkout", "httptest", "go test ./internal/hm/", "a changed obs page with no test covering it is a finding", "list it as unverified, never as checked")
	err := filepath.WalkDir(filepath.Join(g2RepoRoot(t), "roles"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".md") {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "18765") {
				t.Errorf("fixed QA port in %s", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestDriftAndStalenessGuidance(t *testing.T) {
	for role, marker := range map[string]string{
		"lead": "Status is mechanical but drift alerts are yours: fix the status or the task the same hour. (G-013)",
		"pm":   "Set status true before `done`. (G-013)",
	} {
		text := roleAsset(t, "roles/"+role+".md")
		requirePluginText(t, text, marker)
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, marker) && len(line) > 160 {
				t.Errorf("%s drift rule exceeds byte limit", role)
			}
		}
		if role == "lead" {
			heading := strings.Index(text, "## Standing rules (lessons)")
			if heading < 0 || strings.Index(text, marker) <= heading {
				t.Fatal("lead drift rule outside standing rules")
			}
		}
	}
	requirePluginText(t, roleAsset(t, "roles/plugins/lead/factory-lead/skills/fix-loop/SKILL.md"), "merge-only", "not an attempt", "factory refresh T", "git pull", "delta re-verdict", "STALE-BASE", "CONFLICT-ONLY")
	requirePluginText(t, roleAsset(t, "docs/staleness.md"), "docs/refresh.md", "docs/verdict-carry-over.md", "E2276", "STALE-ONLY", "cmd_judge", "not weakened")
}
