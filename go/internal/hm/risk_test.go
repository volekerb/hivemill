package hm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testTierRules = `{"docs_globs": ["docs/**", "*.md"], "docs_excluded_prefixes": ["roles/", "ci/", ".github/"],
 "tests_globs": ["tests/test_*.py"], "sensitive_paths": [".github/**", "ci/tier_rules.json", "roles/hooks/**", "roles/*.md",
 "go/internal/guard/**"], "sensitive_defs": {}, "small_lines": 150, "large_lines": 600}`

func riskHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, "ci"), 0o755)
	if err := os.WriteFile(filepath.Join(home, "ci", "tier_rules.json"), []byte(testTierRules), 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

// The routing reads files, never words: a task about auth that names the guard hook in its prose but declares and
// touches only docs gets the default model (Sonnet).
func TestRiskIgnoresTaskTextAndRoutesDocsToSonnet(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Env.Home = riskHome(t)
	task := &Task{Project: "factory", Title: "Explain the auth check of roles/hooks/worker-guard",
		Spec:       "WHY: owners ask how auth works in roles/hooks/worker-guard and go/internal/guard/rules.go.\nFILES: docs/auth.md.",
		Acceptance: "1. documented - cmd:grep -c auth docs/auth.md => 1"}
	risky, why := Risk(r.Env.Home, task, nil)
	if risky {
		t.Fatalf("auth and sensitive paths in the text must not route to Opus: %s", why)
	}
	if risky, why = Risk(r.Env.Home, task, []string{"docs/auth.md"}); risky {
		t.Fatalf("a docs-only diff: %s", why)
	}
	if m, _, _ := r.ModelFor(risky); m != "claude-sonnet-5-5" {
		t.Errorf("model %s, want Sonnet", m)
	}
	// with no declared scope at all, the prose still decides nothing
	bare := &Task{Project: "factory", Spec: "touch roles/hooks/worker-guard auth"}
	if risky, why := Risk(r.Env.Home, bare, []string{"docs/auth.md"}); risky {
		t.Errorf("undeclared scope, docs diff: %s", why)
	}
}

func TestRiskRoutesSensitiveFilesToOpus(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Env.Home = riskHome(t)
	cases := []struct {
		name    string
		task    *Task
		changed []string
	}{
		{"FILES names a sensitive file", &Task{Spec: "FILES: go/internal/guard/rules.go, docs/guard.md."}, nil},
		{"FILES names a directory holding one", &Task{Spec: "FILES: roles/hooks/ and tests."}, nil},
		{"FILES glob can match one", &Task{Spec: "FILES: go/internal/*/rules.go."}, nil},
		{"scope criterion allows one", &Task{Acceptance: "1. scope - cmd:git diff --name-only origin/main...HEAD | " +
			"grep -vE '^(docs/.*|go/internal/.*)$' => empty"}, nil},
		{"scope criterion names one exactly", &Task{Acceptance: "1. scope - cmd:git diff --name-only origin/main...HEAD | " +
			"grep -vx 'ci/tier_rules.json' => empty"}, nil},
		{"the diff changes one", &Task{Spec: "FILES: docs/ci.md."}, []string{"docs/ci.md", ".github/workflows/ci.yml"}},
	}
	for _, c := range cases {
		risky, why := Risk(r.Env.Home, c.task, c.changed)
		if !risky {
			t.Errorf("%s: not risky", c.name)
			continue
		}
		if m, _, _ := r.ModelFor(risky); m != "claude-opus-5-5" {
			t.Errorf("%s (%s): model %s, want Opus", c.name, why, m)
		}
	}
	safe := &Task{Spec: "FILES: go/internal/hm/risk.go, docs/option-b-runner.md.", Acceptance: "1. scope - cmd:git diff --name-only " +
		"origin/main...HEAD | grep -vE '^(go/internal/hm/.*|docs/.*|tests/.*)$' => empty"}
	if risky, why := Risk(r.Env.Home, safe, []string{"go/internal/hm/risk.go"}); risky {
		t.Errorf("a scope that cannot reach a sensitive path: %s", why)
	}
	// a file is matched as a file: roles/*.md covers one segment, so a nested role prompt is not sensitive
	if risky, why := Risk(r.Env.Home, &Task{Spec: "FILES: roles/hivemill/task-judge.md, go/internal/hm/judge.go."}, nil); risky {
		t.Errorf("a nested .md file under roles/: %s", why)
	}
	// "No roles/ change" lists what stays out of scope; it is not a declaration of roles/
	if risky, why := Risk(r.Env.Home, &Task{Spec: "FILES: go/internal/hm/run.go. No roles/ or .github/ change."}, nil); risky {
		t.Errorf("a negated FILES clause: %s", why)
	}
}

// Opus by what the task touches, not its tier (owner, 2026-12-09): a T3 task without a sensitive path codes on model
// and is judged on risk_model; a sensitive path picks risk_model for both at any tier; risk_model_tier all restores
// the old routing of T3 task sessions.
func TestRiskModelByPathNotTier(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Env.Home = riskHome(t)
	model := func(risky bool) string {
		m, _, err := r.ModelFor(risky)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if v := r.Store.Cfg("risk_model_tier"); v != "judge" {
		t.Fatalf("risk_model_tier default %q, want judge", v)
	}
	t3 := &Task{Tier: "T3", Spec: "FILES: web/app.go, docs/x.md."}
	risky, why := r.CoderRisk(t3, nil)
	if risky || why != "tier T3: judge only" || model(risky) != "claude-sonnet-5-5" {
		t.Errorf("T3 without a sensitive path, coder: %v %q %s, want the model", risky, why, model(risky))
	}
	if got := riskNote(risky, why); got != ", tier T3: judge only" {
		t.Errorf("run line note %q", got)
	}
	risky, why = r.JudgeRisk(t3, []string{"web/app.go"}, "")
	if !risky || why != "tier T3" || model(risky) != "claude-opus-5-5" {
		t.Errorf("T3 without a sensitive path, judge: %v %q, want risk_model", risky, why)
	}
	// the gate's tier of the diff counts for the judge too, when the task itself carries no tier
	if risky, why := r.JudgeRisk(&Task{Spec: "FILES: web/app.go."}, []string{"web/app.go"}, "T3"); !risky || why != "tier T3" {
		t.Errorf("diff tier T3, judge: %v %q", risky, why)
	}
	if risky, why := r.JudgeRisk(&Task{Tier: "T1", Spec: "FILES: web/app.go."}, []string{"web/app.go"}, "T2"); risky {
		t.Errorf("T1 without a sensitive path, judge: %q", why)
	}
	for _, tier := range []string{"T1", "T3"} {
		task := &Task{Tier: tier, Spec: "FILES: roles/hooks/worker-guard, docs/x.md."}
		risky, why := r.CoderRisk(task, nil)
		if !risky || why != "sensitive path scope roles/hooks/worker-guard" || model(risky) != "claude-opus-5-5" {
			t.Errorf("%s with a sensitive path, coder: %v %q", tier, risky, why)
		}
		if got := riskNote(risky, why); got != ", risk: sensitive path scope roles/hooks/worker-guard" {
			t.Errorf("%s run line note %q", tier, got)
		}
		if risky, _ := r.JudgeRisk(task, nil, ""); !risky {
			t.Errorf("%s with a sensitive path, judge: not risky", tier)
		}
	}
	// a sensitive file the diff changes counts for the coder as well (eval and dispatch pass no diff today)
	if risky, why := r.CoderRisk(&Task{Tier: "T1", Spec: "FILES: docs/x.md."}, []string{".github/workflows/ci.yml"}); !risky ||
		why != "sensitive path changes .github/workflows/ci.yml" {
		t.Errorf("T1 changing a sensitive file, coder: %v %q", risky, why)
	}
	if risky, why := r.CoderRisk(&Task{Tier: "T1", Spec: "FILES: web/app.go."}, nil); risky || why != "" {
		t.Errorf("T1 without a sensitive path, coder: %v %q", risky, why)
	}
	if got := riskNote(false, ""); got != "" {
		t.Errorf("no reason, note %q", got)
	}
	// the owner's revert: T3 alone picks risk_model for the task session again
	if err := r.Store.SetCfg("risk_model_tier", "all"); err != nil {
		t.Fatal(err)
	}
	if risky, why := r.CoderRisk(t3, nil); !risky || why != "tier T3 (risk_model_tier all)" || model(risky) != "claude-opus-5-5" {
		t.Errorf("risk_model_tier all, T3 coder: %v %q", risky, why)
	}
	if risky, _ := r.JudgeRisk(t3, nil, ""); !risky {
		t.Error("risk_model_tier all, T3 judge: not risky")
	}
	if risky, why := r.CoderRisk(&Task{Tier: "T2", Spec: "FILES: web/app.go."}, nil); risky {
		t.Errorf("risk_model_tier all, T2 coder: %q", why)
	}
	for _, bad := range []string{"", "coder", "ALL", "on"} {
		if err := r.Store.SetCfg("risk_model_tier", bad); err == nil {
			t.Errorf("risk_model_tier %q accepted", bad)
		}
	}
	if err := r.Store.SetCfg("risk_model_tier", "judge"); err != nil {
		t.Errorf("risk_model_tier judge refused: %v", err)
	}
	if !BossConfigReserved("risk_model_tier") || !consoleReserved("risk_model_tier") {
		t.Error("risk_model_tier must be owner-reserved")
	}
}

func TestRiskFailsClosedWithoutRules(t *testing.T) {
	home := riskHome(t)
	path := filepath.Join(home, "ci", "tier_rules.json")
	task := &Task{Project: "factory", Spec: "FILES: docs/x.md."}
	const prefix = `{"docs_globs":[],"docs_excluded_prefixes":[],"tests_globs":[],
		"sensitive_defs":{},"small_lines":10,"large_lines":20,"sensitive_paths":`
	for _, data := range []string{"{", `{"sensitive_paths": ["ci/**"]}`, prefix + "null}", prefix + "[]}", prefix + `[" "]}`} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if risky, why := Risk(home, task, nil); !risky || why != "tier rules unreadable" {
			t.Errorf("unreadable rules %s: %v %q", data, risky, why)
		}
	}
}

func TestModelRoutingTrustsOnlyCoordinatorRules(t *testing.T) {
	home := t.TempDir()
	task := &Task{Project: "factory", Spec: "FILES: docs/x.md."}
	if risky, why := Risk(home, task, nil); risky || !strings.Contains(why, "built-in") {
		t.Fatalf("standalone docs: risky=%v why=%q", risky, why)
	}
	if _, err := os.Stat(filepath.Join(home, "state")); !os.IsNotExist(err) {
		t.Fatalf("routing should not create a cache: %v", err)
	}
	for _, rel := range []string{"ci", "ci/tier_rules.json"} {
		t.Run(rel, func(t *testing.T) {
			home := t.TempDir()
			link := filepath.Join(home, rel)
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(riskHome(t), rel), link); err != nil {
				t.Fatal(err)
			}
			if risky, why := Risk(home, task, nil); !risky || why != "tier rules unreadable" {
				t.Errorf("redirected rules: risky=%v why=%q", risky, why)
			}
		})
	}
}

// Use a standalone home, a real task clone and fake Herdr. The model flag is
// the decision the provider actually receives at each launch.
func TestStandaloneModelRouting(t *testing.T) {
	for _, tc := range []struct {
		name, scope, changed, coder, judge string
	}{
		{"docs only", "docs/run.md", "docs/run.md", "model", "model"},
		{"sensitive scope", "go/internal/guard/**", "docs/run.md", "risk_model", "risk_model"},
		{"sensitive diff", "docs/run.md", "go/internal/guard/rules.go", "model", "risk_model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, _, calls := cloneRunner(t)
			newFakePRs(r)
			if err := s.SetCfg("session_machines", ""); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE projects SET id='factory'; UPDATE goals SET project_id='factory'`); err != nil {
				t.Fatal(err)
			}
			if err := s.SetProfile(ProjectProfile{ID: "factory", SensitivePaths: []string{"docs/**"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE tasks SET tier='T0',spec=?`, "FILES: "+tc.scope); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			r.Out = &out
			if err := r.Start("T-0001"); err != nil {
				t.Fatal(err)
			}
			run := mustRun(t, s)
			if run.Project != "factory" || run.Model != s.Cfg(tc.coder) {
				t.Errorf("coder on %s chose %q, want %s", run.Project, run.Model, s.Cfg(tc.coder))
			}
			file := filepath.Join(run.Worktree, tc.changed)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("example\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			mustGit(t, run.Worktree, "add", tc.changed)
			mustGit(t, run.Worktree, "commit", "-qm", "change")
			run.Head, run.Tier = mustGit(t, run.Worktree, "rev-parse", "HEAD"), "T0"
			if err := r.StartJudge(run); err != nil {
				t.Fatal(err)
			}
			if len(run.Judges) != 1 {
				t.Fatalf("no judge launched: state %s hold %q", run.State, run.MergeHold)
			}
			for agent, key := range map[string]string{run.Agent: tc.coder, run.Judges[0]: tc.judge} {
				script, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", agent+".sh"))
				if err != nil || !runLine(*calls, "run --bg", "--name "+agent+" ") ||
					!strings.Contains(string(script), "--model "+s.Cfg(key)+" ") {
					t.Errorf("%s did not launch with %s: %v", agent, key, err)
				}
			}
			if strings.Count(out.String(), "built-in ci/tier_rules.json") != 2 || strings.Contains(out.String(), "tier rules unreadable") {
				t.Errorf("missing reason on RUN or JUDGE: %q", out.String())
			}
		})
	}
}

func TestRegexPrefixes(t *testing.T) {
	got := regexPrefixes(`^(bin/factory_cli\.py|go/internal/tick/.*|go/internal/cli/.*)$`)
	want := map[string]bool{"bin/factory_cli.py": true, "go/internal/tick/": false, "go/internal/cli/": false}
	if len(got) != len(want) {
		t.Fatalf("prefixes %+v", got)
	}
	for _, p := range got {
		if full, ok := want[p.lit]; !ok || full != p.full {
			t.Errorf("prefix %+v", p)
		}
	}
	if got := regexPrefixes(`docs/`); len(got) != 1 || got[0].lit != "" {
		t.Errorf("unanchored regex overlaps everything: %+v", got)
	}
}
