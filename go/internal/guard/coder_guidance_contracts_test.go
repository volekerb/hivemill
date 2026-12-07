package guard

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCoderGuidanceContracts(t *testing.T) {
	text := roleAsset(t, "roles/coder.md")
	requirePluginText(t, text, "Tests assert outcomes", "Tests are deterministic", "ships a test it must reject and one it must accept", "with the fix removed and see it fail", "Zero tests for changed behavior or an unexplained native test-count drop fails", "Tests never touch the live home", "A check that cannot decide fails or reports unknown", "`follow-ups:` lines", "dollar-paren sequence", "focused Go tests and format/vet/build; runner owns full gates", "pre-pr-check", "self-review", "Mark it started (not supported in hivemill", "git push origin HEAD:factory/<task-id>", "gh pr create", "Set the task in_review with the PR url (not supported in hivemill", "(done: not supported in hivemill)", "coder-skills:ci-wait", "docs/<feature>.md", "## Standing rules")
	requirePluginText(t, text, "Push exactly `git push origin HEAD:factory/<task-id>` from the worktree cwd, alone in its own Bash call", "no git -C, no -u", "never in parallel with a commit call")
	for _, rel := range []string{"coder.md", "qa.md"} {
		requirePluginText(t, roleAsset(t, "roles/"+rel), "No machine-level changes", "unless the owner named both that repo and that action")
	}
	absentPluginText(t, roleAsset(t, "roles/_common.md"), "No machine-level changes", "unless the owner named both that repo and that action")
	requirePluginText(t, roleAsset(t, "roles/qa.md"), "(Q1)", "(Q2)", "(Q3)", "(Q4)", "(Q5)", "## Gates")
	previous := -1
	for _, step := range []string{"## Steps", "pre-pr-check", "coder-skills:self-review", "Set the task in_review with the PR url (not supported in hivemill"} {
		at := strings.Index(text, step)
		if at < 0 || at <= previous {
			t.Fatalf("missing or misordered %s", step)
		}
		previous = at
	}
}
func TestSelfReviewSkillContracts(t *testing.T) {
	text := roleAsset(t, "roles/plugins/coder/coder-skills/skills/self-review/SKILL.md")
	if !strings.HasPrefix(text, "---\nname: self-review\n") {
		t.Fatal("skill metadata missing")
	}
	front := skillFrontMatter(text)
	if !strings.Contains(front["description"], "Use when") {
		t.Fatal("skill trigger missing")
	}
	if len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) >= 70 {
		t.Fatal("skill exceeds line budget")
	}
	requirePluginText(t, text, "sonnet", "roles/reviewer.md", "Self-review: N findings", "advisor", "Never use opus or fable", "never run a second subagent")
	for _, line := range strings.Split(text, "\n") {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "opus") || strings.Contains(lower, "fable") {
			requirePluginText(t, line, "Never")
		}
	}
	_, bar, ok := strings.Cut(text, "Tell it explicitly")
	if !ok {
		t.Fatal("read-only bar missing")
	}
	bar, _, _ = strings.Cut(bar, "\n")
	requirePluginText(t, bar, "never edit files", "never run git writes (commit, push, merge, checkout, reset, stash)", "gh pr merge", "gh pr review", "gh pr comment", "gh pr edit", "never run any `factory` command")
	_, step, ok := strings.Cut(text, "\n6. ")
	if !ok {
		t.Fatal("gated review step missing")
	}
	step, _, _ = strings.Cut(step, "\n\n")
	requirePluginText(t, step, `Workflow(name="coder-skills:multi-angle-review"`, "sonnet", "3 agents", "no verifiers", "(3-angle)", `"mode": "coder"`, "must already be open", "before `factory task update <T> --status in_review`")
	for _, item := range []string{"roles/hooks/", "roles/settings/", "ci/", ".github/", "scout/nsbox.py", "scout/workerbox.py", "500", "def cmd_judge", "def refresh_branch", "def cmd_refresh", "def head_has_main", "def verdict_carries"} {
		requirePluginText(t, step, item)
		if strings.Count(text, item) != 1 {
			t.Errorf("gate marker %s repeated", item)
		}
	}
	src := roleAsset(t, "roles/workflows/multi-angle-review.js")
	fallback := ""
	rules := ""
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "const results = checked.map") {
			fallback = line
		}
		if strings.HasPrefix(line, "const RULES") {
			rules = line
		}
	}
	requirePluginText(t, fallback, "errored: true", "found: null")
	absentPluginText(t, fallback, "found: 0")
	requirePluginText(t, src, "errored: results.filter", "lands in the final fallback")
	requirePluginText(t, rules, "the current worktree")
	absentPluginText(t, rules, "reviewer's worktree")
	reviewer := roleAsset(t, "roles/plugins/reviewer/reviewer-skills/skills/multi-angle-review/SKILL.md")
	line := ""
	for _, l := range strings.Split(reviewer, "\n") {
		if strings.HasPrefix(l, "5. ") {
			line = l
			break
		}
	}
	requirePluginText(t, line, "any `error`", `"review"`, `"verify"`, "fallback", "hand-review")
}

// Execute shipped JavaScript with in-process fake agents: no model calls,
// factory commands, network, or writes are performed by the workflow.
func TestMockedReviewWorkflowExecution(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: JavaScript workflow execution needs Node")
	}
	body := strings.Replace(roleAsset(t, "roles/workflows/multi-angle-review.js"), "export const meta", "const meta", 1)
	for _, mode := range []string{"coder", "default"} {
		t.Run(mode, func(t *testing.T) {
			setup := `const assert=require('node:assert/strict');
const coder=process.argv[2]==='coder';
const F={file:'a.py',line:1,severity:'blocking',summary:'s',evidence:'e'};
const args=coder ? {mode:'coder',pr:'https://example.invalid/pr/1',task:'T-1',acceptance:'ACC-TEXT-7'} : {pr:'https://example.invalid/pr/1',spec_task:'T-1'};
const review=coder ? {security:{findings:[F]},spec:{findings:[]},tests:null} : {correctness:{findings:[]},'guard-security':{findings:[]},'spec-fit':{findings:[]}};
const calls=[];const phase=()=>{};const parallel=fns=>Promise.all(fns.map(f=>f()));
const agent=async(p,o)=>{calls.push({label:o.label,model:o.model,p});return review[o.label.split(':')[1]];};
(async()=>{
`
			checks := `
})().then(r=>{
assert.deepEqual(calls.map(c=>c.label).sort(),coder ? ['review:security','review:spec','review:tests'] : ['review:correctness','review:guard-security','review:spec-fit']);
assert.ok(calls.every(c=>c.model==='sonnet'));
if(coder){assert.ok(calls.every(c=>c.p.includes('ACC-TEXT-7')));assert.deepEqual(r.confirmed,[]);assert.equal(r.unverified.length,1);assert.equal(r.dropped,0);const angles=Object.fromEntries(r.angles.map(a=>[a.angle,a]));assert.equal(angles.tests.error,'review');assert.ok(!('error' in angles.spec));}
console.log('workflow assertions passed');
}).catch(e=>{console.error(e);process.exitCode=1;});
`
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, node, "-", mode)
			cmd.Stdin = strings.NewReader(setup + body + checks)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "workflow assertions passed") {
				t.Fatalf("workflow: %v: %s", err, out)
			}
		})
	}
}
