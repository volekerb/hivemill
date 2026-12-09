package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func answerFixture(t *testing.T, answer string) (*Runner, *SQLite, *Run, *[]string, []Terminal) {
	t.Helper()
	r, s, run := held(t, landHead, answer)
	dir := filepath.Join(r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), []byte(fmt.Sprintf(`{"five_hour_pct":1,"seven_day_pct":1,"updated_at":%d}`, time.Now().Unix())), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("mem_floor_mb", "0"); err != nil {
		t.Fatal(err)
	}
	var sent []string
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "ls" {
			return 0, fmt.Sprintf(`{"terminals":[{"name":%q,"state":"live"}]}`, run.Agent), ""
		}
		if args[0] == "send" {
			sent = append(sent, args[2])
		}
		return 0, "{}", ""
	}
	return r, s, run, &sent, []Terminal{{Name: run.Agent, State: "live"}}
}

func TestHeldAnswerResumesOnceAndKeepsPR(t *testing.T) {
	r, s, run, sent, list := answerFixture(t, "merge main first, then fix the test")
	r.answerHeld(run, list, true)
	if run.State != Working || run.Round != 2 || run.PRURL != landPR || len(*sent) != 1 || !strings.Contains((*sent)[0], "merge main first") {
		t.Fatal(run.State, run.Round, run.PRURL, *sent)
	}
	r.answerHeld(run, list, true)
	if len(*sent) != 1 {
		t.Fatal("answer replayed")
	}
	asks, err := s.Asks("answered")
	if err != nil || len(asks) != 1 || !strings.HasPrefix(asks[0].Ref, "used:") {
		t.Fatal(asks, err)
	}
}

func TestHeldAnswerDefersWithoutConsuming(t *testing.T) {
	for _, kind := range []string{"drain", "capacity", "usage", "task budget", "gate infrastructure", "unknown terminals", "missing PR", "cancelled", "approval", "older round"} {
		t.Run(kind, func(t *testing.T) {
			answer := "change the title"
			if kind == "approval" {
				answer = "approved"
			}
			r, s, run, sent, list := answerFixture(t, answer)
			listed := true
			switch kind {
			case "drain":
				if err := r.SetDrain(true); err != nil {
					t.Fatal(err)
				}
			case "capacity":
				other := *run
				other.Task = "T-0002"
				other.State = Working
				if err := s.PutRun(&other); err != nil {
					t.Fatal(err)
				}
				if err := s.SetCfg("max_concurrent", "1"); err != nil {
					t.Fatal(err)
				}
			case "usage":
				if err := os.Remove(filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json")); err != nil {
					t.Fatal(err)
				}
			case "task budget":
				// Force an unreadable session history: unknown usage must not launch work.
				if _, err := s.db.Exec("DROP TABLE hm_sessions"); err != nil {
					t.Fatal(err)
				}
			case "gate infrastructure":
				run.LocalCI = &LocalCI{Head: landHead, RC: 75, Blocked: "gate infrastructure failure"}
			case "unknown terminals":
				listed = false
			case "missing PR":
				r.Tools.GH = func(string, ...string) (int, string, string) { return 1, "", "unavailable" }
			case "cancelled":
				if err := s.TaskStatus(run.Task, "cancelled", ""); err != nil {
					t.Fatal(err)
				}
			case "older round":
				run.Round++
			}
			r.answerHeld(run, list, listed)
			if run.State != Held || len(*sent) != 0 || run.HeldAnswer != 0 {
				t.Fatal(run.State, *sent, run.HeldAnswer)
			}
			asks, err := s.Asks("answered")
			if err != nil || len(asks) != 1 || strings.HasPrefix(asks[0].Ref, "used:") {
				t.Fatal(asks, err)
			}
		})
	}
}

func TestHeldAnswerClaimFailureDoesNotSend(t *testing.T) {
	r, s, run, sent, list := answerFixture(t, "change the title")
	if _, err := s.db.Exec("CREATE TRIGGER reject_claim BEFORE UPDATE ON hm_runs BEGIN SELECT RAISE(ABORT,'storage unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	r.answerHeld(run, list, true)
	if run.State != Held || len(*sent) != 0 {
		t.Fatal(run.State, *sent)
	}
	asks, err := s.Asks("answered")
	if err != nil || strings.HasPrefix(asks[0].Ref, "used:") {
		t.Fatal(asks, err)
	}
}

func TestHeldAnswerInterruptedClaimDoesNotReplay(t *testing.T) {
	r, s, run, sent, list := answerFixture(t, "change the title")
	asks, err := s.Asks("answered")
	if err != nil {
		t.Fatal(err)
	}
	run.HeldAnswer = asks[0].ID
	run.MergeHold = "answer delivery interrupted"
	if err := s.claimHeldAnswer(run, asks[0]); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Run(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	r.answerHeld(loaded, list, true)
	if len(*sent) != 0 || loaded.State != Held {
		t.Fatal(*sent, loaded.State)
	}
	r.fileHeldAsk(s, loaded, loaded.MergeHold)
	open, err := s.Asks("open")
	if err != nil || len(open) != 1 {
		t.Fatal(open, err)
	}
}

func TestHeldAnswerReopensClosedSession(t *testing.T) {
	r, s, run, sent, _ := answerFixture(t, "fix the acceptance proof")
	dir := filepath.Join(r.Env.Home, "roles", "hivemill")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"task.json.in", "task.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(r.Env.UserHome, ".claude.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSession(Session{SID: "held-session", Task: run.Task, Agent: run.Agent, Role: "task", Started: run.Dispatched}); err != nil {
		t.Fatal(err)
	}
	live := false
	spawns := 0
	r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "ls":
			if live {
				return 0, fmt.Sprintf(`{"terminals":[{"name":%q,"state":"live","status":"idle"}]}`, run.Agent), ""
			}
			return 0, `{"terminals":[]}`, ""
		case "run":
			live = true
			spawns++
		case "send":
			*sent = append(*sent, args[2])
		}
		return 0, "{}", ""
	}
	run.Model = "claude-sonnet-5-5"
	run.Effort = "medium"
	r.answerHeld(run, nil, true)
	if run.State != Working || spawns != 1 {
		t.Fatal(run.State, run.FailReason, spawns)
	}
	script, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", run.Agent+".sh"))
	if err != nil || !strings.Contains(string(script), "--resume held-session") {
		t.Fatal(string(script), err)
	}
}

func TestHeldAnswerClaimChecksCancellation(t *testing.T) {
	r, s, run, _, _ := answerFixture(t, "fix it")
	asks, err := s.Asks("answered")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.TaskStatus(run.Task, "cancelled", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.claimHeldAnswer(run, asks[0]); err == nil {
		t.Fatal("claimed cancelled task")
	}
	a, err := s.Ask(asks[0].ID)
	if err != nil || strings.HasPrefix(a.Ref, "used:") {
		t.Fatal(a, err)
	}
	_ = r
}

func TestHeldAnswerIsProcessedByPass(t *testing.T) {
	r, s, run, sent, _ := answerFixture(t, "fix the acceptance proof")
	gh := r.Tools.GH
	r.Tools.GH = func(input string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "api" && args[1] == "graphql" {
			return 0, fmt.Sprintf(`{"data":{"r0":{"p1":{"number":1,"state":"OPEN","headRefOid":%q}}}}`, landHead), ""
		}
		return gh(input, args...)
	}
	if err := r.Pass(false); err != nil {
		t.Fatal(err)
	}
	got, err := s.Run(run.Task)
	if err != nil || got.State != Working || got.Round != 2 || len(*sent) != 1 {
		t.Fatal(got, err, *sent)
	}
}

func TestHeldAnswerRestoresCloneWorktree(t *testing.T) {
	r, s, _, run := startedClone(t)
	run.State = Held
	r.removeRemoteWorktree(run)
	if !run.RemoteDone || !run.RemoteGone {
		t.Fatal("fixture did not remove worktree")
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	r.fileHeldAsk(s, run, "make changes")
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatal(asks, err)
	}
	r.Env.Actor = ""
	if err := r.AskClose(asks[0].ID, true, "fix the acceptance proof"); err != nil {
		t.Fatal(err)
	}
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "ls" {
			return 0, fmt.Sprintf(`{"machines":[{"name":"w1","state":"connected"}],"terminals":[{"name":%q,"state":"live"}]}`, run.Agent), ""
		}
		return hc(args...)
	}
	r.answerHeld(run, []Terminal{{Name: run.Agent, State: "live"}}, true)
	if run.State != Working || run.RemoteDone || run.RemoteGone {
		t.Fatal(run.State, run.FailReason, run.RemoteDone, run.RemoteGone)
	}
	if b, err := os.ReadFile(filepath.Join(run.Worktree, "marker.txt")); err != nil || string(b) != "x\n" {
		t.Fatal("lost pushed work", string(b), err)
	}
}

// heldEvidenceOnly holds the rejected fixture's run on its passing head and answers it with an evidence-only request.
func heldEvidenceOnly(t *testing.T) *rejectedFake {
	t.Helper()
	f := rejected(t)
	// the run is held on the head its gate passed, as after a judge HOLD; an older head was rejected once
	f.run.State, f.run.MergeHold = Held, "judge HOLD"
	f.run.RejectedHead, f.run.RejectedText, f.run.RejectedTree = "an-older-head", "", ""
	f.run.Dispatched = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if err := os.Remove(filepath.Join(f.run.Worktree, ".hivemill", "findings-r1.json")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	putRuns(t, f.s, f.run)
	dir := filepath.Join(f.r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), []byte(fmt.Sprintf(`{"five_hour_pct":1,"seven_day_pct":1,"updated_at":%d}`, time.Now().Unix())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetCfg("mem_floor_mb", "0"); err != nil {
		t.Fatal(err)
	}
	f.r.fileHeldAsk(f.s, f.run, "judge HOLD")
	asks, err := f.s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %v %v", asks, err)
	}
	f.r.Env.Actor = ""
	if err := f.r.AskClose(asks[0].ID, true, "rerun the tests and show the output in the PR body"); err != nil {
		t.Fatal(err)
	}
	f.prompts = nil
	list := []Terminal{{Name: f.run.Agent, State: "live"}}
	f.r.answerHeld(f.run, list, true)
	f.reload(t)
	if f.run.State != Working || f.run.RejectedHead != f.head || len(f.prompts) != 1 {
		t.Fatalf("answer: %s (%s) rejected %q prompts %v", f.run.State, f.run.FailReason, f.run.RejectedHead, f.prompts)
	}
	return f
}

// The held-answer resume prompt for an unchanged head says no commit is needed and names the files to write.
func TestHeldAnswerResumePromptSameHead(t *testing.T) {
	f := heldEvidenceOnly(t)
	for _, want := range []string{"no commit is needed", ".hivemill/evidence.json", ".hivemill/findings.json"} {
		if !strings.Contains(f.prompts[0], want) {
			t.Errorf("resume prompt lacks %q: %s", want, f.prompts[0])
		}
	}
}

// A held run answered with an evidence-only request: the session edits only the PR body on the same head and stops.
// That stop is gated on that head, with no idle nudge and no stalled failure.
func TestHeldAnswerEvidenceOnlyGatesSameHead(t *testing.T) {
	f := heldEvidenceOnly(t)
	f.body = rejectedBody("evidence: rerun output")
	if out := f.stop(t); out != "" {
		t.Fatalf("blocked: %s", out)
	}
	if f.run.State != Gated || f.run.Head != f.head || f.run.IdleNudges != 0 || f.run.FailReason != "" || len(f.events(t, "gate.passed")) != 1 {
		t.Fatalf("after the stop: %s head %q nudges %d (%s)", f.run.State, f.run.Head, f.run.IdleNudges, f.run.FailReason)
	}
}
