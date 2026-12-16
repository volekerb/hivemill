package hm

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Use real transcript pricing. Sonnet output costs $10 per million tokens.
func budgetTranscript(t *testing.T, r *Runner, path, request string, tokens int) {
	t.Helper()
	name := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture", path+".jsonl")
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(`{"type":"assistant","timestamp":"2026-11-27T10:00:00Z","requestId":"%s","message":{"id":"m-%s","model":"claude-sonnet-5-5","usage":{"output_tokens":%d}}}`, request, request, tokens)
	if err := os.WriteFile(name, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func combinedFixture(t *testing.T) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s := testRunner(t, "")
	for k, v := range map[string]string{"task_budget_usd": "4", "judge_budget_usd": "4", "task_total_budget_usd": "4", "budget_auto_week_usd": "100"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "claude-coder-t-0001-a7", State: Judging, Round: 1, Judges: []string{"claude-task-judge-t-0001-r1"}, Head: landHead, JudgeHead: landHead, PRURL: "https://github.com/zz-test/www/pull/1", Dispatched: nowISO()}
	putRuns(t, s, run)
	for sid, role := range map[string]string{"coder": "task", "judge": "judge"} {
		if err := s.AddSession(Session{SID: sid, Role: role, Task: run.Task, Agent: map[string]string{"coder": run.Agent, "judge": run.Judges[0]}[sid], Started: nowISO()}); err != nil {
			t.Fatal(err)
		}
	}
	budgetTranscript(t, r, "coder", "coding", 150000)
	budgetTranscript(t, r, "coder/subagents/agent-review", "review", 100000)
	budgetTranscript(t, r, "coder/subagents/workflows/run/agent-worker", "workflow", 50000)
	budgetTranscript(t, r, "judge", "judge", 100000)
	return r, s, run
}

func TestCombinedBudgetAllAttempts(t *testing.T) {
	r, s, x := combinedFixture(t)
	x.State = Failed
	putRuns(t, s, x)
	if sp := r.taskSpendOf(x.Task); sp.Coding != 3 || sp.Judge != 1 {
		t.Fatalf("fixture %+v", sp)
	}
	if r.taskBudgetReason("T-9999") != "" {
		t.Fatal("charged another task")
	}
	hc := 0
	r.Tools.HC = func(...string) (int, string, string) { hc++; return 0, "", "" }
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "task_total_budget_usd") {
			t.Fatalf("want combined refusal, got %v", err)
		}
	}
	check(r.Start(x.Task))
	_, err := r.Retry(x.Task, "again")
	check(err)
	_, err = r.TaskReview(x.Task, landHead)
	check(err)
	for _, mode := range []string{EvalFull, EvalReview, EvalJudgeOnly} {
		check(r.EvalStart(x.Task, mode))
	}
	if hc != 0 || r.retryMark(x.Task).N != 0 || mustRun(t, s).State != Failed {
		t.Fatalf("refusal changed the run or called hc: %d", hc)
	}
	if err := s.SetCfg("task_budget_usd", "off"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("judge_budget_usd", "off"); err != nil {
		t.Fatal(err)
	}
	if r.taskBudgetReason(x.Task) == "" {
		t.Fatal("role cap settings bypassed combined limit")
	}
	if err := s.SetCfg("task_total_budget_usd", "off"); err != nil {
		t.Fatal(err)
	}
	if why := r.taskBudgetReason(x.Task); why != "" {
		t.Fatal(why)
	}
}

func TestCombinedBudgetStopAndPreserve(t *testing.T) {
	for _, mode := range []string{"normal", EvalJudgeOnly, EvalReview, EvalFull} {
		t.Run(mode, func(t *testing.T) {
			r, s, x := combinedFixture(t)
			if mode != "normal" {
				x.Eval = true
				x.EvalMode = mode
				putRuns(t, s, x)
			}
			var sent []string
			r.Tools.HC = func(args ...string) (int, string, string) { sent = append(sent, args[0]); return 0, "{}", "" }
			r.Tools.GH = func(_ string, args ...string) (int, string, string) {
				t.Fatalf("budget stop touched the PR: %s", args)
				return 1, "", ""
			}
			if _, err := r.Advance(x.Task, nil, true); err != nil {
				t.Fatal(err)
			}
			got := mustRun(t, s)
			if got.State != Failed || got.FailKind != reasonBudget || !strings.Contains(got.FailReason, "task_total_budget_usd") || r.TaskBudgetOf(x.Task) != nil || s.Meta(autoRetryKey+x.Task) != "" {
				t.Fatalf("combined budget failed to fence judge: %s %s", got.State, got.FailReason)
			}
			if !strings.Contains(strings.Join(sent, " "), "kill") || strings.Contains(strings.Join(sent, " "), "send") {
				t.Fatalf("expected close without prompt: %v", sent)
			}
		})
	}
}

func TestCombinedBudgetBlocksTransitions(t *testing.T) {
	for _, step := range []string{"judge", "resend", "gate", "judge-hook"} {
		t.Run(step, func(t *testing.T) {
			r, s, x := combinedFixture(t)
			sent := sends(r)
			var out bytes.Buffer
			switch step {
			case "judge":
				x.State = Gated
				if err := r.StartJudge(x); err != nil {
					t.Fatal(err)
				}
			case "resend":
				r.resumeAs(x, "judge", "try again")
			case "gate":
				x.State = Working
				putRuns(t, s, x)
				r.Env.Actor = x.Agent
				if err := r.GateHook(strings.NewReader(`{"session_id":"coder"}`), &out); err != nil {
					t.Fatal(err)
				}
			case "judge-hook":
				r.Env.Actor = x.Judges[0]
				if err := r.JudgeHook(strings.NewReader(`{"session_id":"judge","last_assistant_message":"malformed"}`), &out); err != nil {
					t.Fatal(err)
				}
			}
			got := mustRun(t, s)
			if got.State != Failed || got.Round != 1 || len(*sent) != 0 || out.Len() != 0 || got.JudgeBlocks != 0 || got.GateBlocks != 0 {
				t.Fatalf("after %s: %s round %d sends %d reply %q", step, got.State, got.Round, len(*sent), out.String())
			}
		})
	}
}

func TestCombinedBudgetReconcilesSessions(t *testing.T) {
	r, s, x := combinedFixture(t)
	budgetTranscript(t, r, "judge", "judge", 90000)
	// Duplicate request in a child file and cumulative end records must count once.
	budgetTranscript(t, r, "coder/subagents/agent-duplicate", "coding", 200) // earlier streaming snapshot
	r.endSessions(x)
	r.endSessions(x)
	if why := r.taskBudgetReason(x.Task); why != "" {
		t.Fatal(why)
	}
	budgetTranscript(t, r, "judge", "judge", 100000)
	if why := r.taskBudgetReason(x.Task); why == "" {
		t.Fatal("late usage did not exhaust the cap")
	}
	budgetTranscript(t, r, "judge", "judge", 2000)
	restarted := &Runner{Env: r.Env, Store: s, Log: r.Log}
	if why := restarted.taskBudgetReason(x.Task); why == "" {
		t.Fatal("a smaller transcript restored a spent allowance after restart")
	}
}

func TestCombinedBudgetRefusesUnknown(t *testing.T) {
	for _, bad := range []string{"missing", "malformed", "unpriced", "invalid-config"} {
		t.Run(bad, func(t *testing.T) {
			r, s, x := combinedFixture(t)
			if err := s.SetCfg("task_total_budget_usd", "10"); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture", "coder.jsonl")
			var err error
			switch bad {
			case "missing":
				err = os.Remove(path)
			case "malformed":
				err = os.WriteFile(path, []byte("{incomplete"), 0600)
			case "unpriced":
				err = os.WriteFile(path, []byte(`{"timestamp":"2026-11-27T10:00:00Z","message":{"id":"k","model":"no-such-model","usage":{"output_tokens":5}}}`), 0600)
			case "invalid-config":
				_, err = s.db.Exec("UPDATE hm_config SET value='NaN' WHERE key='task_total_budget_usd'")
			}
			if err != nil {
				t.Fatal(err)
			}
			if why := r.taskBudgetReason(x.Task); !strings.Contains(why, "task_total_budget_usd") {
				t.Fatal("allowed unknown spend", why)
			}
		})
	}
}

func TestCombinedBudgetStopsOnStaleClone(t *testing.T) {
	r, s, x := combinedFixture(t)
	if err := s.SetCfg(totalBudgetKey, "10"); err != nil {
		t.Fatal(err)
	}
	x.Machine, x.Mirror = "worker-a", "mirror"
	putRuns(t, s, x)
	r.SSH = nil // available local copies cannot prove current remote usage
	if why := r.totalBudgetReason(x.Task); !strings.Contains(why, "remote transcripts") {
		t.Fatalf("stale clone admitted: %q", why)
	}
}

func TestCombinedBudgetLaunch(t *testing.T) {
	r, s, f := herdrRunner(t)
	x := herdrTask(t, s)
	x.State, x.Agent, x.Dispatched = Working, "claude-coder-a", nowISO()
	putRuns(t, s, x)
	if err := s.SetCfg(totalBudgetKey, "4"); err != nil {
		t.Fatal(err)
	}
	startHerdrSession(t, r, x, "task", x.Agent, "")
	first := r.sessionID(x.Task, x.Agent)
	if first == "" || f.count("run") != 1 || f.count("send") != 1 {
		t.Fatalf("first: %+v", f.calls)
	}
	// A daemon pass may run before Claude writes the first line. No second
	// action, including a relaunch when the terminal list is empty.
	if state, err := r.Advance(x.Task, nil, true); err != nil || state != Working || f.count("kill") != 0 || f.count("run") != 1 {
		t.Fatalf("new transcript pending: %v %v %v", state, err, f.calls)
	}
	if r.totalBudgetReason(x.Task) == "" {
		t.Fatal("pending usage admitted a second session")
	}
	budgetTranscript(t, r, first, "first", 200000)
	x.State, x.Judges = Judging, []string{"claude-task-judge-a"}
	putRuns(t, s, x)
	startHerdrSession(t, r, x, "task-judge", x.Judges[0], "")
	sid := r.sessionID(x.Task, x.Judges[0])
	if sid == "" || f.count("run") != 2 || f.count("send") != 2 {
		t.Fatalf("judge: %+v", f.calls)
	}
	if state, err := r.Advance(x.Task, nil, true); err != nil || state != Judging || f.count("kill") != 0 || f.count("run") != 2 {
		t.Fatalf("judge pending: %v %v %v", state, err, f.calls)
	}
	budgetTranscript(t, r, sid, "judge", 200000)
	if err := r.resumeSession(x, x.Judges[0], ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("resumed judge: %v", err)
	}
	if f.count("run") != 2 || f.count("send") != 2 {
		t.Fatalf("new paid action: %+v", f.calls)
	}
}

func TestCombinedBudgetMissingTimeout(t *testing.T) {
	r, s, x := combinedFixture(t)
	if err := os.Remove(filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture", "judge.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE hm_sessions SET started='2026-01-01T00:00:00Z' WHERE sid='judge'"); err != nil {
		t.Fatal(err)
	}
	if state, err := r.Advance(x.Task, nil, true); err != nil || state != Failed || mustRun(t, s).FailKind != reasonBudget {
		t.Fatalf("untracked judge: %v %v", state, err)
	}
}

func TestCombinedBudgetRejectsUntrackedSession(t *testing.T) {
	r, s, f := herdrRunner(t)
	x := herdrTask(t, s)
	if err := s.SetCfg(totalBudgetKey, "4"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("CREATE TRIGGER deny_insert BEFORE INSERT ON hm_sessions BEGIN SELECT RAISE(FAIL, 'test'); END"); err != nil {
		t.Fatal(err)
	}
	_, err := r.StartSession(x, Launch{Role: "task", Name: "claude-coder-a", Cwd: t.TempDir(), Model: "claude-sonnet-5-5", Effort: "medium", PromptFile: r.Env.Home + "/roles/hivemill/task.md", Kickoff: "do work"})
	if !errors.Is(err, ErrRefused) || f.count("send") != 0 || f.count("kill") != 1 {
		t.Fatalf("untracked paid work: %v %v", err, f.calls)
	}
}

func TestCombinedBudgetEndRefresh(t *testing.T) {
	r, s, x := combinedFixture(t)
	key := "task_total_spend:" + x.Task
	budgetTranscript(t, r, "judge", "judge", 90000)
	if why := r.totalBudgetReason(x.Task); why != "" {
		t.Fatal(why)
	}
	x.State = Held
	putRuns(t, s, x)
	r.Tools.HC = func(...string) (int, string, string) {
		t.Fatal("terminal accounting started a session action")
		return 0, "", ""
	}
	// The final response arrives after the Stop hook checked the cap.
	budgetTranscript(t, r, "judge", "judge", 100000)
	r.endSessions(x)
	peak := s.Meta(key)
	if peak != `{"coder":3,"judge":1}` || mustRun(t, s).State != Held {
		t.Fatalf("terminal peak %s", peak)
	}
	// A smaller or missing final copy must never refund the task.
	budgetTranscript(t, r, "judge", "judge", 1)
	r.endSessions(x)
	if s.Meta(key) != peak {
		t.Fatal("refunded on a truncated copy")
	}
	if err := os.Remove(filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture", "judge.jsonl")); err != nil {
		t.Fatal(err)
	}
	r.endSessions(x)
	if s.Meta(key) != peak || r.totalBudgetReason(x.Task) == "" {
		t.Fatal("lost missing-transcript protection")
	}
	if err := s.SetCfg(totalBudgetKey, "off"); err != nil {
		t.Fatal(err)
	}
	budgetTranscript(t, r, "judge", "judge", 200000)
	r.endSessions(x)
	if s.Meta(key) != peak {
		t.Fatal("disabled cap updated task spend")
	}
}

func TestCombinedBudgetSessionStartBeforeLaunch(t *testing.T) {
	r, s, x := combinedFixture(t)
	// SessionStart recorded coder with its owner but no routing metadata.
	launch := Session{SID: "coder", Task: x.Task, Role: "task", Agent: x.Agent, Model: "claude-sonnet-5-5", Effort: "medium", Started: "later"}
	wrong := launch
	wrong.Agent = "other-agent"
	if err := r.recordBudgetSession(wrong); !errors.Is(err, ErrRefused) {
		t.Fatalf("claimed another agent's session: %v", err)
	}
	if err := r.recordBudgetSession(launch); err != nil {
		t.Fatal(err)
	}
	repeat := launch
	repeat.Model, repeat.Effort = "other", "high"
	if err := r.recordBudgetSession(repeat); err != nil {
		t.Fatal(err)
	}
	sessions, err := s.Sessions(x.Task)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	for _, q := range sessions {
		if q.SID == launch.SID && (q.Model != launch.Model || q.Effort != launch.Effort || q.Started == "later") {
			t.Fatalf("wrong metadata: %+v", q)
		}
	}
	r.endSessions(x)
	evs, err := r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Event == "session.ended" && e.Session == launch.SID && e.Model == launch.Model && e.Effort == launch.Effort {
			return
		}
	}
	t.Fatal("session.ended lost launch metadata")
}
