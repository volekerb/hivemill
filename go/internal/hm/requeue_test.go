package hm

import (
	"encoding/json"
	"strings"
	"testing"
)

func requeueFixture(t *testing.T) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s := testRunner(t, "")
	failRun(t, r, s, "T-0001", "2026-11-27T01:00:00Z", "stalled")
	run, err := s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	run.PRURL = "https://github.com/zz-test/www/pull/1"
	run.Branch = "factory/t-0001"
	if err = s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err = s.TaskPR(run.Task, run.PRURL, "T1"); err != nil {
		t.Fatal(err)
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "OPEN", "" }
	return r, s, run
}

func TestRequeuePreservesHistoryPRAndLimit(t *testing.T) {
	r, s, run := requeueFixture(t)
	if _, _, err := s.AddAsk(Ask{Ref: "held:" + run.Task + ":1", Task: run.Task, Question: "old hold"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Requeue(run.Task, "fix proof"); err != nil {
		t.Fatal(err)
	}
	var history strings.Builder
	if err := r.PrintRunHistory(run.Task, &history); err != nil || !strings.Contains(history.String(), run.PRURL) || !strings.Contains(history.String(), run.FailReason) {
		t.Fatal(history.String(), err)
	}
	open, err := s.Asks("open")
	if err != nil || len(open) != 0 {
		t.Fatal("old hold remains open", open, err)
	}
	current, err := s.Run(run.Task)
	if err != nil || current.PRURL != run.PRURL || current.State != Failed {
		t.Fatal(current, err)
	}
	tk, err := s.Task(run.Task)
	if err != nil || tk.PRURL != run.PRURL || tk.Status != "todo" {
		t.Fatal(tk, err)
	}
	var data string
	if err = s.db.QueryRow("SELECT data FROM hm_run_history WHERE task=?", run.Task).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var saved Run
	if err = json.Unmarshal([]byte(data), &saved); err != nil || saved.Dispatched != run.Dispatched || saved.PRURL != run.PRURL {
		t.Fatal(saved, err)
	}
	if _, err = r.Requeue(run.Task, "fix proof"); err != nil {
		t.Fatal(err)
	}
	if r.retryMark(run.Task).N != 1 {
		t.Fatal("repeated request spent another retry")
	}
	run.Dispatched = "2026-11-28T01:00:00Z"
	if err = s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err = s.SetCfg("retry_max", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Requeue(run.Task, ""); err == nil || !strings.Contains(err.Error(), "retry_max") {
		t.Fatal("requeue bypassed retry limit", err)
	}
}

func TestRequeueCancellationRequiresOwner(t *testing.T) {
	t.Parallel()
	for _, actor := range []string{"", "owner", "planner", "director"} {
		for _, session := range []bool{false, true} {
			r, s, run := requeueFixture(t)
			if err := s.TaskStatus(run.Task, "cancelled", ""); err != nil {
				t.Fatal(err)
			}
			r.Env.Actor, r.Env.AgentSession = actor, session
			_, err := r.Requeue(run.Task, "")
			allowed := !session && (actor == "" || actor == "owner")
			if (err == nil) != allowed {
				t.Fatalf("actor %q session %v: %v", actor, session, err)
			}
		}
	}
}

func TestRequeueRefusalsAndRollback(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"owner hold", "owner closed", "closed PR", "merged PR", "unread PR", "active", "eval", "audit failure"} {
		t.Run(kind, func(t *testing.T) {
			r, s, run := requeueFixture(t)
			switch kind {
			case "owner hold":
				run.State = Cancelled
				run.HeldStop = true
			case "owner closed":
				run.FailReason = "the owner closed the held PR"
			case "closed PR":
				r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "CLOSED", "" }
			case "merged PR":
				r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "MERGED", "" }
			case "unread PR":
				r.Tools.GH = func(string, ...string) (int, string, string) { return 1, "", "offline" }
			case "active":
				run.State = Working
			case "eval":
				run.Eval = true
			case "audit failure":
				if _, err := s.db.Exec("CREATE TRIGGER reject_requeue BEFORE INSERT ON events WHEN NEW.action='run-requeued' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.PutRun(run); err != nil {
				t.Fatal(err)
			}
			before, _ := s.Task(run.Task)
			if _, err := r.Requeue(run.Task, ""); err == nil {
				t.Fatal("unsafe requeue accepted")
			}
			after, _ := s.Task(run.Task)
			var n int
			if err := s.db.QueryRow("SELECT count(*) FROM hm_run_history").Scan(&n); err != nil {
				t.Fatal(err)
			}
			if after.Status != before.Status || n != 0 || r.retryMark(run.Task).N != 0 {
				t.Fatal("refusal changed state", after.Status, n, r.retryMark(run.Task))
			}
		})
	}
}

func TestRequeueNeverStartedCancelledTask(t *testing.T) {
	r, s := testRunner(t, "")
	if err := s.TaskStatus("T-0001", "cancelled", ""); err != nil {
		t.Fatal(err)
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" }
	if _, err := r.Requeue("T-0001", ""); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task("T-0001")
	if err != nil || task.Status != "todo" {
		t.Fatal(task, err)
	}
	if run, err := s.Run("T-0001"); err != nil || run != nil {
		t.Fatal(run, err)
	}
}
