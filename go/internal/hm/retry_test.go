package hm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func readyIDs(t *testing.T, r *Runner) map[string]bool {
	t.Helper()
	ready, _, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, x := range ready {
		out[x.ID] = true
	}
	return out
}

func failRun(t *testing.T, r *Runner, s *SQLite, id, dispatched, reason string) {
	t.Helper()
	run := &Run{Task: id, Goal: "G-001", Project: "www", Repo: "zz-test/www", Dispatched: dispatched}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	r.fail(run, reason)
}

func TestRetryInPlace(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id := refileAdd(t, s, "zz-test task", "todo", "[]")
	if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("never ran: %v", err)
	}
	failRun(t, r, s, id, "2026-11-27T01:00:00Z", "stalled: idle")
	if readyIDs(t, r)[id] {
		t.Fatal("a failed run is not started again without a retry")
	}
	out, err := r.Retry(id, "zz-test fix the proof")
	if err != nil || !strings.Contains(out, "attempt 2 of 3") {
		t.Fatalf("retry: %q %v", out, err)
	}
	if tk, _ := s.Task(id); tk.Status != "todo" {
		t.Fatalf("status %s, want todo", tk.Status)
	}
	if !readyIDs(t, r)[id] {
		t.Fatal("a retried task is ready")
	}
	if out, err := r.Retry(id, ""); err != nil || !strings.Contains(out, "already retried") {
		t.Fatalf("second retry before the run: %q %v", out, err)
	}
	if m := r.retryMark(id); m.N != 1 || m.Note != "zz-test fix the proof" {
		t.Fatalf("mark %+v", m)
	}

	// the new run replaces the failed one: no longer pending, and its failure needs its own retry
	failRun(t, r, s, id, "2026-11-27T02:00:00Z", "budget")
	if readyIDs(t, r)[id] {
		t.Fatal("second failure: not ready until retried")
	}
	if _, err := r.Retry(id, ""); err != nil {
		t.Fatal(err)
	}
	failRun(t, r, s, id, "2026-11-27T03:00:00Z", "budget")
	if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "ask the owner") {
		t.Fatalf("past retry_max: %v", err)
	}
	if err := s.SetCfg("retry_max", "3"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retry(id, ""); err != nil {
		t.Fatalf("retry_max raised: %v", err)
	}
}

func TestRetryRefusesHeldAndOwnerClosed(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	held := refileAdd(t, s, "zz-test held", "blocked", "[]")
	if err := s.PutRun(&Run{Task: held, State: Held}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retry(held, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "held") {
		t.Fatalf("held: %v", err)
	}
	closed := refileAdd(t, s, "zz-test closed", "todo", "[]")
	failRun(t, r, s, closed, "2026-11-27T01:00:00Z", "the owner closed the held PR")
	if _, err := r.Retry(closed, ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("owner closed: %v", err)
	}
	gone := refileAdd(t, s, "zz-test cancelled", "todo", "[]")
	failRun(t, r, s, gone, "2026-11-27T01:00:00Z", "stalled")
	cancelTask(t, s, gone)
	if _, err := r.Retry(gone, ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestRetryBriefKeepsThePR(t *testing.T) {
	b := retryBrief(2, &Run{FailReason: "gate blocked 3 times"}, "factory/t-0001", "https://github.com/zz-test/www/pull/7", "zz-test note")
	for _, want := range []string{"attempt 2", "gate blocked 3 times", "factory/t-0001", "pull/7", "never open a second PR", "zz-test note"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief misses %q: %s", want, b)
		}
	}
}

func TestCloseTaskPR(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id := refileAdd(t, s, "zz-test task", "todo", "[]")
	setStatus(t, s, id, "cancelled")
	tk, _ := s.Task(id)
	var calls []string
	closed := false
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if args[0] == "api" {
			if closed {
				return 0, fakeTransitionJSON("CLOSED", 1), ""
			}
			return 0, fakeTransitionJSON("OPEN", 0), ""
		}
		calls = append(calls, strings.Join(args, " "))
		if args[1] == "list" {
			return 0, "https://github.com/zz-test/www/pull/9\n", ""
		}
		if args[1] == "view" {
			p := openPRof(9, "factory/"+strings.ToLower(id))
			if closed {
				p.State = "CLOSED"
				p.ClosedAt = nowISO()
			}
			b, _ := json.Marshal(p)
			return 0, string(b), ""
		}
		if args[1] == "close" {
			closed = true
		}
		return 0, "", ""
	}
	pr, err := r.CloseTaskPR(tk)
	if err != nil || pr != "https://github.com/zz-test/www/pull/9" {
		t.Fatalf("close: %q %v", pr, err)
	}
	if len(calls) != 4 || !strings.Contains(calls[0], "--head factory/"+strings.ToLower(id)) || !strings.HasPrefix(calls[2], "pr close https://github.com/zz-test/www/pull/9") {
		t.Fatalf("gh calls %q", calls)
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" }
	if pr, err := r.CloseTaskPR(tk); pr != "" || err != nil {
		t.Fatalf("no PR: %q %v", pr, err)
	}
}

// fakePRLookup answers the PR lookup: `pr list` finds branchPR ("": none) as the branch's newest PR, `pr view` reports
// PR 7 in state and any other PR open. A state-only `pr list` (requeue's own check) gets state.
func fakePRLookup(branchPR, state string) func(string, ...string) (int, string, string) {
	return func(_ string, args ...string) (int, string, string) {
		if args[1] == "view" {
			if !strings.HasSuffix(args[2], "/7") {
				return 0, `{"number":9,"state":"OPEN"}`, ""
			}
			return 0, `{"number":7,"state":"` + state + `"}`, ""
		}
		if strings.Contains(strings.Join(args, " "), "url,isCrossRepository") {
			return 0, branchPR, ""
		}
		return 0, state + "\n", ""
	}
}

func TestRetryRefusesMergedPR(t *testing.T) {
	const want = "PR #7 already merged: reconcile the task to done, do not retry"
	const url, other = "https://github.com/zz-test/www/pull/7", "https://github.com/zz-test/www/pull/5"
	// where the merged PR 7 is known: recorded on the run or task only, or the branch's newest, past a stale record
	for _, recorded := range []string{"run", "task", "branch", "branch past a stale record"} {
		r, s, _ := plannerRunner(t, "")
		id := refileAdd(t, s, "zz-test task", "todo", "[]")
		failRun(t, r, s, id, "2026-11-27T01:00:00Z", "stalled")
		branchPR := url
		if recorded == "run" || recorded == "task" {
			branchPR = ""
		}
		switch recorded {
		case "run":
			run, _ := s.Run(id)
			run.PRURL = url
			if err := s.PutRun(run); err != nil {
				t.Fatal(err)
			}
		case "task":
			if err := s.TaskPR(id, url, ""); err != nil {
				t.Fatal(err)
			}
		case "branch past a stale record":
			if err := s.TaskPR(id, other, ""); err != nil {
				t.Fatal(err)
			}
		}
		r.Tools.GH = fakePRLookup(branchPR, "MERGED")
		before, _ := s.Task(id)
		for name, retry := range map[string]func(string, string) (string, error){"retry": r.Retry, "requeue": r.Requeue} {
			if _, err := retry(id, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) {
				t.Fatalf("%s, PR on the %s: %v", name, recorded, err)
			}
		}
		// task add --refile-of makes the same check
		if err := r.RefuseMergedPR(before); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Fatalf("refile, PR on the %s: %v", recorded, err)
		}
		if after, _ := s.Task(id); after.Status != before.Status || r.retryMark(id).Of != "" {
			t.Fatalf("a refused retry changed the task: %s %+v", after.Status, r.retryMark(id))
		}
		r.Tools.GH = fakePRLookup(branchPR, "OPEN")
		if out, err := r.Retry(id, ""); err != nil || !strings.Contains(out, "attempt 2") {
			t.Fatalf("open PR on the %s: %q %v", recorded, out, err)
		}
	}
	// a newer open PR of the branch outweighs a recorded merged one
	r, s, _ := plannerRunner(t, "")
	id := refileAdd(t, s, "zz-test task", "todo", "[]")
	failRun(t, r, s, id, "2026-11-27T01:00:00Z", "stalled")
	if err := s.TaskPR(id, url, ""); err != nil {
		t.Fatal(err)
	}
	r.Tools.GH = fakePRLookup("https://github.com/zz-test/www/pull/9", "MERGED")
	if _, err := r.Retry(id, ""); err != nil {
		t.Fatalf("stale merged record: %v", err)
	}
}

func TestRetryWarnsWhenPRLookupFails(t *testing.T) {
	for _, url := range []string{"", "https://github.com/zz-test/www/pull/7"} {
		r, s, _ := plannerRunner(t, "")
		id := refileAdd(t, s, "zz-test task", "todo", "[]")
		failRun(t, r, s, id, "2026-11-27T01:00:00Z", "stalled")
		if url != "" {
			if err := s.TaskPR(id, url, ""); err != nil {
				t.Fatal(err)
			}
		}
		var log strings.Builder
		r.Out = &log
		// first gh is down altogether; with a recorded PR, the list answers and only the view fails
		r.Tools.GH = func(_ string, args ...string) (int, string, string) {
			if url != "" && strings.Contains(strings.Join(args, " "), "url,isCrossRepository") {
				return 0, "", ""
			}
			return 1, "", "zz-test down"
		}
		// today's behaviour: requeue needs the PR state and refuses, retry of a failed run goes on
		if _, err := r.Requeue(id, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "cannot read task PR") {
			t.Fatalf("requeue: %v", err)
		}
		if out, err := r.Retry(id, ""); err != nil || !strings.Contains(out, "attempt 2") {
			t.Fatalf("retry: %q %v", out, err)
		}
		if got := log.String(); strings.Count(got, "warning: "+id+": cannot check whether its PR merged") != 2 ||
			!strings.Contains(got, "zz-test down") {
			t.Fatalf("warnings: %q", got)
		}
	}
}

// stopRun records a run of task id and stops it with run stop.
func stopRun(t *testing.T, r *Runner, s *SQLite, id string, run Run) {
	t.Helper()
	run.Task, run.Goal, run.Project, run.Repo = id, "G-001", "www", "zz-test/www"
	if err := s.PutRun(&run); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(id); err != nil {
		t.Fatal(err)
	}
}

func TestRetryRestartsStoppedRun(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id := refileAdd(t, s, "zz-test task", "todo", "[]")
	if err := s.SetCfg("retry_max", "0"); err != nil { // a stopped run uses no retry
		t.Fatal(err)
	}
	stopRun(t, r, s, id, Run{State: Working, Branch: "factory/zz-kept", Dispatched: "2026-11-27T01:00:00Z"})
	if readyIDs(t, r)[id] {
		t.Fatal("a stopped run is not started again without a retry")
	}
	_, blocked, err := r.Queue([]string{"www"})
	if err != nil || len(blocked) != 1 || blocked[0].Reason != "stopped by run stop (`hivemill task retry` starts it again)" {
		t.Fatalf("blocked: %+v %v", blocked, err)
	}
	tk, _ := s.Task(id)
	prState := "OPEN\n"
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if !strings.Contains(strings.Join(args, " "), "--head factory/zz-kept") {
			t.Fatalf("retry checked a different branch: %v", args)
		}
		return 0, prState, ""
	}
	out, err := r.Retry(id, "zz-test slots are free")
	if err != nil || !strings.Contains(out, id+" restarted: the stopped run starts on the next pass, on "+"factory/zz-kept and its open PR") {
		t.Fatalf("restart: %q %v", out, err)
	}
	if m := r.retryMark(id); m.N != 0 || m.Note != "zz-test slots are free" {
		t.Fatalf("mark %+v", m)
	}
	if !readyIDs(t, r)[id] {
		t.Fatal("a restarted task is ready")
	}
	if got, _ := s.Task(id); got.Branch != tk.Branch {
		t.Fatalf("branch %q, want %q", got.Branch, tk.Branch)
	}
	if out, err := r.Retry(id, ""); err != nil || !strings.Contains(out, "already restarted") {
		t.Fatalf("again: %q %v", out, err)
	}
	old, _ := s.Run(id)
	brief := retryBrief(1, old, old.Branch, "", "")
	if !strings.Contains(brief, "restarted") || strings.Contains(brief, "failed:") || !strings.Contains(brief, "factory/zz-kept") {
		t.Fatalf("brief: %s", brief)
	}
	// a second stop before the next pass revokes the restart
	if err := r.Stop(id); err != nil {
		t.Fatal(err)
	}
	if readyIDs(t, r)[id] {
		t.Fatal("a stop revokes the pending restart")
	}
	for _, state := range []string{"CLOSED", "MERGED"} {
		prState = state
		if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "ask the owner") {
			t.Fatalf("PR %s: %v", state, err)
		}
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 1, "", "zz-test down" }
	if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("PR unreadable: %v", err)
	}
	prState = ""
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, prState, "" }
	out, err = r.Retry(id, "")
	if err != nil || strings.Contains(out, "PR") || r.retryMark(id).Note != "zz-test slots are free" {
		t.Fatalf("no PR, kept note: %q %v %+v", out, err, r.retryMark(id))
	}
}

func TestRetryStopKeepsHoldAndFailure(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	held := refileAdd(t, s, "zz-test held", "blocked", "[]")
	stopRun(t, r, s, held, Run{State: Held})
	if _, err := r.Retry(held, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "held") {
		t.Fatalf("held then stopped: %v", err)
	}
	eval := refileAdd(t, s, "zz-test eval", "todo", "[]")
	stopRun(t, r, s, eval, Run{State: Working, Eval: true})
	if _, err := r.Retry(eval, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "eval") {
		t.Fatalf("eval: %v", err)
	}
	// a stop that revokes a retry gives it back
	revoked := refileAdd(t, s, "zz-test revoked", "todo", "[]")
	failRun(t, r, s, revoked, "2026-11-27T01:00:00Z", "budget")
	if _, err := r.Retry(revoked, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(revoked); err != nil {
		t.Fatal(err)
	}
	if m := r.retryMark(revoked); m.N != 0 || m.Of != "" {
		t.Fatalf("revoked mark %+v", m)
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" } // no PR
	// Revoking a retry of an already-stopped failure also refunds the unused attempt.
	if _, err := r.Retry(revoked, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(revoked); err != nil {
		t.Fatal(err)
	}
	if m := r.retryMark(revoked); m.N != 0 || m.Of != "" {
		t.Fatalf("stopped failure refund: %+v", m)
	}
	// a failed run that was stopped still counts as a failure
	failed := refileAdd(t, s, "zz-test failed", "todo", "[]")
	stopRun(t, r, s, failed, Run{State: Failed, FailReason: "budget", Dispatched: "2026-11-27T01:00:00Z"})
	if err := s.SetCfg("retry_max", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retry(failed, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "ask the owner") {
		t.Fatalf("failed then stopped: %v", err)
	}
}

func TestRetryRefusesCancelledTask(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id := refileAdd(t, s, "zz-test task", "todo", "[]")
	stopRun(t, r, s, id, Run{State: Working, Dispatched: "2026-11-27T01:00:00Z"})
	cancelTask(t, s, id)
	if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "is cancelled") {
		t.Fatalf("cancelled: %v", err)
	}
	if m := r.retryMark(id); m.Of != "" {
		t.Fatalf("mark %+v", m)
	}
}

func TestRetryStoppedLocalCIWait(t *testing.T) {
	for _, status := range []string{"queued", "running"} {
		t.Run(status, func(t *testing.T) {
			r, s, _ := plannerRunner(t, "")
			id := refileAdd(t, s, "zz-test interrupted CI", "todo", "[]")
			const url = "https://github.com/zz-test/www/pull/7"
			stopRun(t, r, s, id, Run{
				State: Gated, Branch: "factory/zz-kept", PRURL: url,
				Head: strings.Repeat("a", 40), Dispatched: "2025-01-01T01:00:00Z", Gated: "2025-01-01T01:02:00Z",
				MergeHold: "local CI " + status + " since 2025-01-01T01:01:00Z",
			})
			if readyIDs(t, r)[id] {
				t.Fatal("a stopped task was dispatched without an explicit retry")
			}
			r.Tools.GH = fakePRLookup(url, "CLOSED")
			if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) || readyIDs(t, r)[id] {
				t.Fatalf("retry with closed PR: %v", err)
			}
			r.Tools.GH = fakePRLookup(url, "OPEN")
			if _, err := r.Retry(id, ""); err != nil || !readyIDs(t, r)[id] {
				t.Fatalf("retry did not restore eligibility: %v", err)
			}
			saved, _ := s.Run(id)
			if saved.State != Cancelled || saved.Branch != "factory/zz-kept" || saved.PRURL == "" {
				t.Fatalf("lost the stopped attempt or its PR: %+v", saved)
			}
		})
	}
}

func TestStoppedCIWaitKeepsAmbiguousHolds(t *testing.T) {
	for name, change := range map[string]func(*Run){
		"explicit hold":   func(x *Run) { x.HeldStop = true },
		"hold time":       func(x *Run) { x.HeldAt = x.Gated },
		"judge":           func(x *Run) { x.JudgeHead = x.Head },
		"failure":         func(x *Run) { x.FailReason = "merge blocked: owner review" },
		"mixed reason":    func(x *Run) { x.MergeHold += " (owner review)" },
		"invalid time":    func(x *Run) { x.MergeHold = "local CI queued since yesterday" },
		"earlier attempt": func(x *Run) { x.Dispatched = x.Gated },
		"missing gate":    func(x *Run) { x.Gated = "" },
		"missing PR":      func(x *Run) { x.PRURL = "" },
	} {
		x := Run{State: Cancelled, Outcome: "cancelled", PRURL: "https://github.com/zz-test/www/pull/1",
			Head: strings.Repeat("a", 40), Dispatched: "2025-01-01T01:00:00Z", Gated: "2025-01-01T01:02:00Z",
			Ended: "2025-01-01T02:00:00Z", MergeHold: "local CI queued since 2025-01-01T01:01:00Z"}
		if stoppedOwnerHold(&x) {
			t.Fatal("plain queue wait classified as a hold")
		}
		change(&x)
		if !stoppedOwnerHold(&x) {
			t.Errorf("%s lost its hold", name)
		}
	}
}

func TestRetryPreservesLegacyStoppedHold(t *testing.T) {
	for _, run := range []Run{
		{State: Cancelled, MergeHold: "owner review required"},
		{State: Cancelled, FailReason: "merge blocked: tier high; the owner merges"},
	} {
		r, s, _ := plannerRunner(t, "")
		id := refileAdd(t, s, "zz-test legacy hold", "todo", "[]")
		run.Task, run.Dispatched = id, "2026-11-27T01:00:00Z"
		if err := s.PutRun(&run); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Retry(id, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "held") {
			t.Fatalf("legacy hold: %v", err)
		}
		if readyIDs(t, r)[id] {
			t.Fatal("legacy hold became ready")
		}
		if err := r.Stop(id); err != nil {
			t.Fatal(err)
		}
		saved, _ := s.Run(id)
		if !saved.HeldStop {
			t.Fatal("second stop lost legacy hold")
		}
	}
}
