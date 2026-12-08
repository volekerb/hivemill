package hm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-2362: a test: proof that names a TypeScript test file is refused at the spec gate with the cmd: form.
func TestSpecGateRejectsTSTestFileProof(t *testing.T) {
	const want = "cmd:pnpm --dir apps/web test src/lib/x.test.ts => exit 0"
	for _, proof := range []string{"apps/web/src/lib/x.test.ts", "apps/web/src/lib/x.test.ts proves the sum"} {
		acc := "1. x - test:" + proof
		for name, probs := range map[string][]string{"lint": LintProblems(acc), "dispatch": DispatchProblems(acc)} {
			if len(probs) != 1 || !strings.Contains(probs[0], want) {
				t.Errorf("%s %q: %v", name, proof, probs)
			}
		}
		if p := RunnableTestProblems(acc, t.TempDir()); len(p) != 0 {
			t.Errorf("%q is reported twice: %v", proof, p)
		}
		if p := TestProofProblem(proof, false); !strings.Contains(p, want) {
			t.Errorf("gate note of %q: %q", proof, p)
		}
	}
	for proof, form := range map[string]string{
		"web.spec.tsx":                             "cmd:pnpm --dir PKG test FILE => exit 0",
		"apps/web/tests/a.test.mjs --run":          "cmd:pnpm --dir PKG test FILE => exit 0",
		"apps/web/src/lib/x.test.ts::sum works":    "cmd:pnpm --dir apps/web test src/lib/x.test.ts => exit 0",
		"apps/web/src/lib/x.test.ts:12":            "cmd:pnpm --dir apps/web test src/lib/x.test.ts => exit 0",
		"apps/web/src/app/(auth)/page.test.tsx":    "cmd:pnpm --dir apps/web test 'src/app/(auth)/page.test.tsx' => exit 0",
		"apps/web/src/routes/user.$id.test.tsx ok": "cmd:<a script file ",
	} {
		if p := LintProblems("1. x - test:" + proof); len(p) != 1 || !strings.Contains(p[0], form) {
			t.Errorf("%q: %v", proof, p)
		}
	}
	for _, acc := range []string{"1. x - test:pnpm --dir apps/web test src/lib/x.test.ts", "1. x - " + want} {
		if p := LintProblems(acc); len(p) != 0 {
			t.Errorf("%q: %v", acc, p)
		}
	}
}

// T-2362: a proof the gate or its shell cannot run (no command, exit 126 or 127) never holds the run for the owner: it fails at the cap as a
// spec defect, and the planner or the boss retries it once the acceptance is fixed.
func TestUnrunnableProofIsRetriedNotHeld(t *testing.T) {
	for _, c := range []struct{ actor, proof string }{
		{"planner", "test:apps/web/src/lib/x.test.ts proves the sum"}, // exit 126
		{"planner", "test:apps/web/src/lib/x.test.ts"},                // no tests/ dir: the gate has no command
		{"boss", "cmd:zz-no-such-proof-cmd => exit 0"},                // exit 127
	} {
		actor, proof := c.actor, c.proof
		t.Run(proof, func(t *testing.T) {
			r, s := testRunner(t, "claude-task-t-0001")
			// The real shell must not run the test binary as the affected CLI.
			for _, query := range []string{
				`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 60`,
				`UPDATE projects SET gate_cmd='true' WHERE id='www'`,
			} {
				if _, err := s.db.Exec(query); err != nil {
					t.Fatal(err)
				}
			}
			real, wt := RealTools(r.Env), t.TempDir()
			git := func(args ...string) {
				t.Helper()
				if rc, _, errs := real.Git(wt, append([]string{"-c", "user.name=zz", "-c", "user.email=zz@users.noreply.github.com",
					"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...); rc != 0 {
					t.Fatalf("git %v: %s", args, errs)
				}
			}
			for name, text := range map[string]string{".gitignore": ".hivemill/\n", "apps/web/src/lib/x.test.ts": "test()\n",
				".hivemill/findings.json": `{"findings": []}`, ".hivemill/evidence.json": `{"criteria": [{"id": 1}]}`} {
				_ = os.MkdirAll(filepath.Dir(filepath.Join(wt, name)), 0o755)
				if err := os.WriteFile(filepath.Join(wt, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git("init", "-q", "-b", "main")
			git("add", "-A")
			git("commit", "-q", "-m", "base")
			git("update-ref", "refs/remotes/origin/main", "HEAD")
			r.Tools.Git = func(dir string, args ...string) (int, string, string) {
				if args[0] == "fetch" {
					return 0, "", ""
				}
				return real.Git(dir, args...)
			}
			r.Tools.Sh = real.Sh
			acceptance := func(text string) {
				t.Helper()
				if _, err := s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, "1. the sum - "+text); err != nil {
					t.Fatal(err)
				}
			}
			acceptance(proof)
			if err := s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: wt,
				Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Working, Round: 1, Dispatched: "d-1"}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				var out bytes.Buffer
				if err := r.GateHook(strings.NewReader(`{}`), &out); err != nil {
					t.Fatal(err)
				}
				if i < 2 && !strings.Contains(out.String(), `"decision":"block"`) {
					t.Fatalf("stop %d is not blocked: %q", i+1, out.String())
				}
			}
			got, err := s.Run("T-0001")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != Failed || got.MergeHold != "" || got.FailKind != reasonSpecDefect || events(t, r, "run.held") != 0 {
				t.Fatalf("run %s hold %q kind %q: %s", got.State, got.MergeHold, got.FailKind, got.FailReason)
			}
			acceptance("cmd:true => exit 0")
			r.Env.Actor, r.Env.AgentSession = actor, true
			if msg, err := r.Retry("T-0001", "proof fixed"); err != nil || !strings.Contains(msg, "retried") {
				t.Errorf("retry by %s: %q %v", actor, msg, err)
			}
		})
	}
}
