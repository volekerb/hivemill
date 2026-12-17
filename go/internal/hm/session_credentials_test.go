package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/workercred"
)

func TestSessionCredentialPolicy(t *testing.T) {
	r, s := testRunner(t, "")
	set := func(key, value string) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO config(key,value) VALUES(?,?)`, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := r.sessionCredentialPolicy(Launch{Role: "task"}, r.Env.UserHome); err != nil || p != "" {
		t.Fatal("unset policy must leave session unchanged", err)
	}
	set("worker_gh_roles", "coder,judge")
	set("worker_gh_repos", "org/repo,org/tools")
	for _, role := range []string{"task", "task-judge"} {
		p, err := r.sessionCredentialPolicy(Launch{Role: role, Name: "worker-1"}, "/opt/worker")
		var policy workercred.Session
		if err != nil || json.Unmarshal([]byte(p), &policy) != nil {
			t.Fatal(err)
		}
		if policy.TokenPath != "/opt/worker/.config/factory/gh-worker-rw-token" || len(policy.Repos) != 2 {
			t.Fatalf("wrong policy: %+v", policy)
		}
	}
	set("gh_rw_roles", "") // explicit blank must not restore the default write roles
	p, err := r.sessionCredentialPolicy(Launch{Role: "task", Name: "worker-1"}, r.Env.UserHome)
	if err != nil || !strings.Contains(p, "gh-worker-ro-token") {
		t.Fatal("blank write roles ignored", err)
	}
	set("gh_token_ro", filepath.Join(r.Env.UserHome, ".config/factory/custom-token"))
	p, err = r.sessionCredentialPolicy(Launch{Role: "task", Name: "worker-1"}, "/opt/worker")
	if err != nil || !strings.Contains(p, "/opt/worker/.config/factory/custom-token") {
		t.Fatal("placed token path not mapped", err)
	}
	if p, err := r.sessionCredentialPolicy(Launch{Role: "planner"}, r.Env.UserHome); err != nil || p != "" {
		t.Fatal("planner inherited coder policy", err)
	}
	if _, err := s.db.Exec(`DROP TABLE config`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.sessionCredentialPolicy(Launch{Role: "task"}, r.Env.UserHome); err == nil {
		t.Fatal("failed policy read allowed spawn")
	}
}

func TestStartSessionChecksCredentialsBeforeLaunch(t *testing.T) {
	for _, machine := range []string{"", "worker-box"} {
		for _, refuse := range []bool{false, true} {
			t.Run(machine+map[bool]string{true: "refuse", false: "allow"}[refuse], func(t *testing.T) {
				r, s, f := herdrRunner(t)
				if _, err := s.db.Exec(`INSERT INTO config(key,value) VALUES('worker_gh_roles','coder'),('worker_gh_repos','org/repo')`); err != nil {
					t.Fatal(err)
				}
				checks := 0
				check := func(args []string) int {
					checks++
					if !strings.Contains(strings.Join(args, " "), "worker-credential session-check") {
						t.Fatal("wrong preflight")
					}
					if refuse {
						return 4
					}
					return 0
				}
				r.Tools.Sh = func(_ string, _ time.Duration, _ []string, args ...string) (int, string) { return check(args), "" }
				hc := r.Tools.HC
				r.Tools.HC = func(args ...string) (int, string, string) {
					if args[0] == "exec" && strings.Contains(strings.Join(args, " "), "session-check") {
						return check(args), "", ""
					}
					return hc(args...)
				}
				name := "claude-coder-check"
				_, err := r.StartSession(herdrTask(t, s), Launch{Role: "task", Name: name, Cwd: t.TempDir(), Model: "test", Effort: "medium", Machine: machine, PromptFile: r.Env.Home + "/roles/hivemill/task.md", Env: map[string]string{"GH_TOKEN": "wrong"}})
				if (err != nil) != refuse || checks != 1 {
					t.Fatalf("err=%v checks=%d", err, checks)
				}
				if refuse {
					for _, call := range f.calls {
						if call[0] == "run" {
							t.Fatal("refused worker launched")
						}
					}
					return
				}
				b, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", name+".sh"))
				if err != nil || !strings.Contains(string(b), "worker-credential session ") || !strings.Contains(string(b), "claude --model") {
					t.Fatal("spawn bypasses credential wrapper", err)
				}
			})
		}
	}
}

// failCredentialCheck makes the session-check fail on every placed machine and on the local core with output.
func failCredentialCheck(t *testing.T, r *Runner, s *SQLite, output string) {
	t.Helper()
	for k, v := range map[string]string{"worker_gh_roles": "coder", "worker_gh_repos": "org/repo"} {
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO config(key,value) VALUES(?,?)`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "exec" && strings.Contains(strings.Join(args, " "), "session-check") {
			return 2, "", output
		}
		return hc(args...)
	}
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { return 2, output }
}

func TestSessionCheckFailureNamesMachine(t *testing.T) {
	for _, c := range []struct{ machine, output, want string }{
		{"worker-box", "unknown command session-check\nusage: more", "worker credentials unavailable on worker-box: unknown command session-check: session not started"},
		{"worker-box", "", "worker credentials unavailable on worker-box: exit 2 with no output: session not started"},
		{"", "token file missing\n", "worker credentials unavailable on local: token file missing: session not started"},
	} {
		r, s, _ := herdrRunner(t)
		failCredentialCheck(t, r, s, c.output)
		_, err := r.StartSession(herdrTask(t, s), Launch{Role: "task", Name: "claude-coder-check", Cwd: t.TempDir(), Model: "test",
			Effort: "medium", Machine: c.machine, PromptFile: r.Env.Home + "/roles/hivemill/task.md"})
		if err == nil || err.Error() != c.want {
			t.Errorf("err = %v, want %q", err, c.want)
		}
		if got := r.failedCredentialCheck(c.machine); (got != "") != (c.machine != "") {
			t.Errorf("%q: recorded %q", c.machine, got)
		}
	}
}

func TestCredentialCheckFailureKeepsRetry(t *testing.T) {
	t.Run("stopped during the check", func(t *testing.T) {
		r, s, _ := herdrRunner(t)
		run := herdrTask(t, s)
		run.State, run.Dispatched = Cancelled, nowISO()
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		live := *run
		live.State = Working
		if !r.requeueUnchecked(&live, &credentialCheckError{"worker-box", "x"}, "") || r.retryMark(run.Task).Of != "" {
			t.Fatal("a stopped run was requeued or failed")
		}
	})
	t.Run("undelivered message", func(t *testing.T) {
		old := &Run{State: Cancelled, NotStarted: "check failed", Unsent: "fix the red check"}
		if brief := retryBrief(1, old, "factory/x", "", ""); !strings.Contains(brief, "did not receive this message") ||
			!strings.Contains(brief, "fix the red check") {
			t.Fatalf("brief %q", brief)
		}
	})
	t.Run("no directory", func(t *testing.T) {
		r, s, _ := herdrRunner(t)
		failCredentialCheck(t, r, s, "")
		hc := r.Tools.HC
		r.Tools.HC = func(args ...string) (int, string, string) {
			if args[0] == "exec" && strings.Contains(strings.Join(args, " "), "session-check") {
				return noCwd, "", "cd: no such directory"
			}
			return hc(args...)
		}
		_, err := r.StartSession(herdrTask(t, s), Launch{Role: "task", Name: "claude-coder-check", Cwd: t.TempDir(), Model: "test",
			Effort: "medium", Machine: "worker-box", PromptFile: r.Env.Home + "/roles/hivemill/task.md"})
		if err == nil || !strings.HasPrefix(err.Error(), "cannot enter ") || r.failedCredentialCheck("worker-box") != "" {
			t.Fatalf("err = %v", err)
		}
	})
	for _, c := range []struct {
		name, machine, priorFail string
		retries                  int
	}{
		{name: "first attempt", machine: "worker-box"},
		{name: "retried attempt", machine: "worker-box", priorFail: "gate blocked 3 times", retries: 2},
		{name: "local core", machine: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s, _ := herdrRunner(t)
			failCredentialCheck(t, r, s, "unknown command session-check")
			id := herdrTask(t, s).Task
			if err := s.TaskStatus(id, "in_progress", ""); err != nil {
				t.Fatal(err)
			}
			if err := r.saveRetry(id, retryMark{N: c.retries, Note: "keep me"}); err != nil {
				t.Fatal(err)
			}
			run := &Run{Task: id, Goal: "G-001", Project: "www", Worktree: t.TempDir(), Branch: "factory/x", Agent: "claude-coder-x-a7",
				State: Working, Machine: c.machine, Model: "test", Effort: "medium", Dispatched: nowISO(), PriorFail: c.priorFail}
			if err := s.PutRun(run); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(r.Env.Home, "task.md"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := r.launchTask(run, "go"); err == nil {
				t.Fatal("launch succeeded")
			}
			got, err := s.Run(id)
			if err != nil {
				t.Fatal(err)
			}
			task, err := s.Task(id)
			if err != nil {
				t.Fatal(err)
			}
			m := r.retryMark(id)
			if m.N != c.retries || m.Note != "keep me" {
				t.Fatalf("retry mark %+v", m)
			}
			if c.machine == "" { // the core is never passed over, so a requeue would only fail there again
				if got.State != Failed || task.Status != "blocked" || r.retryPending(id, got) {
					t.Fatalf("local: run %s, task %s", got.State, task.Status)
				}
				return
			}
			if !stoppedRun(got) || task.Status != "todo" || !r.retryPending(id, got) {
				t.Fatalf("run %s %q, task %s, mark %+v", got.State, got.FailReason, task.Status, m)
			}
			brief := retryBrief(m.N+1, got, got.Branch, "", m.Note)
			want := "unavailable on worker-box"
			if c.priorFail != "" {
				want = "The previous attempt failed: " + c.priorFail
			}
			if !strings.Contains(brief, want) || strings.Contains(brief, "run stop ended") {
				t.Fatalf("brief %q", brief)
			}
		})
	}
}

func TestCredentialRecoveryPreservesRunLimits(t *testing.T) {
	r, s, _, _ := cloneRunner(t)
	if err := s.SetCfg("session_machines", ""); err != nil {
		t.Fatal(err)
	}
	newFakePRs(r)
	if err := r.Start("T-0001"); err != nil {
		t.Fatal(err)
	}
	old, err := s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	old.Round, old.JudgeRounds, old.CIRounds, old.Resumes = 4, 2, 3, 1
	old.GateBlocks, old.GateBlocksTotal, old.BlockStops = 2, 7, 5
	old.GuardBlocks, old.JudgeBlocks, old.Refreshes, old.RerunFailures = 2, 1, 3, 2
	if err := s.PutRun(old); err != nil {
		t.Fatal(err)
	}
	if !r.requeueUnchecked(old, &credentialCheckError{"w1", "check failed"}, "fix the red check") {
		t.Fatal("not requeued")
	}
	if err := r.Start(old.Task); err != nil {
		t.Fatal(err)
	}
	got, err := s.Run(old.Task)
	if err != nil {
		t.Fatal(err)
	}
	if got.Resumes != 1 || got.Round != 4 || got.JudgeRounds != 2 || got.CIRounds != 3 || got.GateBlocks != 2 || got.GateBlocksTotal != 7 || got.BlockStops != 5 || got.GuardBlocks != 2 || got.JudgeBlocks != 1 || got.Refreshes != 3 || got.RerunFailures != 2 {
		t.Fatalf("recovery reset run limits: resumes=%d round=%d judge=%d ci=%d gate=%d total=%d stops=%d guard=%d judgeblocks=%d refreshes=%d reruns=%d", got.Resumes, got.Round, got.JudgeRounds, got.CIRounds, got.GateBlocks, got.GateBlocksTotal, got.BlockStops, got.GuardBlocks, got.JudgeBlocks, got.Refreshes, got.RerunFailures)
	}
}

const signedInClaude = `{"loggedIn":true,"authMethod":"claude.ai"}`

func isClaudeAuth(args []string) bool {
	return len(args) > 0 && args[0] == "exec" && strings.HasSuffix(args[len(args)-1], "claude auth status")
}

func TestClaudeAuthAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, machine string
		rc            int
		reply, want   string
	}{
		{"signed out", "worker-box", 1, `{"loggedIn":false,"email":"discard-me"}`, "auth_required"},
		{"local signed out", "", 1, `{"loggedIn":false}`, "auth_required"},
		{"timeout", "", 124, "", "unknown"},
		{"missing executable", "worker-box", 127, "", "unknown"},
		{"bad output", "", 0, "discard-me", "unknown"},
		{"other method", "", 0, `{"loggedIn":true,"authMethod":"api_key"}`, "wrong_auth_method"},
		{"signed in", "worker-box", 0, `{"loggedIn":true,"authMethod":"claude.ai"}`, ""},
		{"local signed in", "", 0, `{"loggedIn":true,"authMethod":"claude.ai"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, f := herdrRunner(t)
			if _, err := s.db.Exec(`INSERT INTO config(key,value) VALUES('worker_gh_roles','coder'),('worker_gh_repos','org/repo')`); err != nil {
				t.Fatal(err)
			}
			hc := r.Tools.HC
			name, cwd := "claude-coder-login", t.TempDir()+"/with a space"
			core := tc.machine
			if core == "" {
				core = "core-a"
			}
			probes := 0
			r.Tools.HC = func(args ...string) (int, string, string) {
				line := strings.Join(args, " ")
				if args[0] == "exec" && strings.Contains(line, "claude auth status") {
					probes++
					for _, part := range []string{"--timeout 15", "--on " + core, "env -i", "HOME=" + r.Env.UserHome, "FACTORY_AGENT=" + name, cwd, "worker-credential session "} {
						if !strings.Contains(line, part) {
							t.Errorf("auth probe omitted %q", part)
						}
					}
					return tc.rc, tc.reply, "discard-me"
				}
				return hc(args...)
			}
			r.SSH = func(string, string, time.Duration, string) (int, string, string) {
				t.Fatal("login checked through SSH")
				return 1, "", ""
			}
			_, err := r.StartSession(herdrTask(t, s), Launch{Role: "task", Name: name, Cwd: cwd, Model: "test", Effort: "medium", Machine: tc.machine, PromptFile: r.Env.Home + "/roles/hivemill/task.md", Kickoff: "do work"})
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "discard-me") || f.count("run") != 0 || f.count("send") != 0 || s.AgentRole(name) != "" {
					t.Fatalf("refused login: err=%v, runs=%d, sends=%d, role=%q", err, f.count("run"), f.count("send"), s.AgentRole(name))
				}
			} else if err != nil || f.count("run") != 1 || f.count("send") != 1 {
				t.Fatalf("allowed login: err=%v, runs=%d, sends=%d", err, f.count("run"), f.count("send"))
			}
			if probes != 1 {
				t.Fatalf("got %d auth probes", probes)
			}
		})
	}
}

func TestClaudeAuthCooldownAndRecovery(t *testing.T) {
	r, s, f := herdrRunner(t)
	run := herdrTask(t, s)
	auth := Launch{Role: "task", Name: "claude-coder-a", Cwd: t.TempDir(), Model: "test", Effort: "medium", PromptFile: r.Env.Home + "/roles/hivemill/task.md"}
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if isClaudeAuth(args) {
			return 0, `{"loggedIn":true,"authMethod":"api_key"}`, ""
		}
		return hc(args...)
	}
	expire := func() {
		old, _ := json.Marshal(credentialFailure{At: time.Now().Add(-11 * time.Minute), Line: "wrong_auth_method"})
		if err := s.SetMeta(claudeAuthKey(""), string(old)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := r.StartSession(run, auth); err == nil {
			t.Fatal("unexpected auth method accepted")
		}
		expire()
	}
	alert, err := os.ReadFile(r.Env.AlertLog())
	if err != nil || strings.Count(string(alert), "hivemill-claude-auth") != 1 || f.count("run") != 0 {
		t.Fatalf("alerts %q, err=%v", alert, err)
	}
	if err := s.SetCfg("claude_auth_method", "api_key"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.StartSession(run, auth); err != nil {
		t.Fatal(err)
	}
	var open int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM owner_alert_feed WHERE kind='hivemill-claude-auth' AND closed IS NULL`).Scan(&open); err != nil || open != 0 || s.Meta(claudeAuthKey("")) != "" || f.count("run") != 1 {
		t.Fatalf("uncleared auth failure, open=%d err=%v", open, err)
	}
}
