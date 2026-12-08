package hm

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func addTaskAsk(t *testing.T, s *SQLite, task string) int64 {
	t.Helper()
	id, _, err := s.AddAsk(Ask{Task: task, Question: "hold the draft until the release?", AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// An open ask on the task keeps the PR of its failed run open, however long ago the run ended, and the sweep says so.
func TestSweepPRsKeepsPRWithOpenAsk(t *testing.T) {
	r, s, f, out := draftBlocked(t, 3*time.Hour)
	id := addTaskAsk(t, s, "T-0001")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed a PR its open ask holds: %v", f.calls)
	}
	want := fmt.Sprintf("T-0001: kept its PR: open ask #%d on T-0001 holds it from the failed-run sweep\n", id)
	if out.String() != want {
		t.Fatalf("log %q, want %q", out.String(), want)
	}
	// an ask on a failed re-file that shares the PR holds it too, and the line names the task of the ask
	r4, s4, f4, out4 := draftBlocked(t, 3*time.Hour)
	shared := endedRun("T-0002", Failed, "https://github.com/zz-test/www/pull/1", 3*time.Hour)
	shared.Branch = "factory/t-0001"
	putRuns(t, s4, shared)
	addRefile(t, s4, "T-0002", "T-0001")
	held := addTaskAsk(t, s4, "T-0001")
	r4.sweepPRs()
	if len(f4.did("close")) != 0 {
		t.Fatalf("closed a shared PR its origin's open ask holds: %v", f4.calls)
	}
	if !strings.Contains(out4.String(), fmt.Sprintf("T-0002: kept its PR: open ask #%d on T-0001 holds it", held)) {
		t.Fatalf("log %q", out4.String())
	}
	// an ask on another task holds nothing, nor does an ask on a failed re-file of the task with its own PR
	r3, s3, f3, _ := draftBlocked(t, 3*time.Hour)
	refile := endedRun("T-0002", Failed, "", 3*time.Hour)
	putRuns(t, s3, refile)
	addRefile(t, s3, "T-0002", "T-0001")
	addTaskAsk(t, s3, "T-0002")
	r3.sweepPRs()
	if len(f3.did("close")) != 1 {
		t.Fatalf("a re-file's ask kept the origin's PR: %v", f3.calls)
	}
	r2, s2, f2, _ := draftBlocked(t, 3*time.Hour)
	addTaskAsk(t, s2, "T-0002")
	r2.sweepPRs()
	if len(f2.did("close")) != 1 {
		t.Fatalf("another task's ask kept the PR: %v", f2.calls)
	}
}

// Once the ask is answered or withdrawn the drop grace applies again, counted from when it closed.
func TestSweepPRsGraceAfterAskClosed(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		ago    time.Duration
		closed bool
	}{
		{"answered 5 minutes ago", "answered", 5 * time.Minute, false},
		{"withdrawn 5 minutes ago", "withdrawn", 5 * time.Minute, false},
		{"answered over 30 minutes ago", "answered", prDropGrace + 5*time.Minute, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s, f, out := draftBlocked(t, 3*time.Hour)
			id := addTaskAsk(t, s, "T-0001")
			at := time.Now().Add(-c.ago).Format(time.RFC3339)
			if _, err := s.db.Exec(`UPDATE hm_asks SET status=?, answer='ok', answered=? WHERE id=?`, c.status, at, id); err != nil {
				t.Fatal(err)
			}
			r.sweepPRs()
			if got := len(f.did("close")) == 1; got != c.closed {
				t.Fatalf("closed %v, want %v: %v", got, c.closed, f.calls)
			}
			if strings.Contains(out.String(), "open ask") {
				t.Fatalf("a closed ask logged as open: %q", out.String())
			}
		})
	}
}

// The last ask to close is the latest instant, whatever offset its time was written in: text order would pick the
// older close here and drop the PR early.
func TestSweepPRsGraceAfterAskClosedComparesInstants(t *testing.T) {
	r, s, f, _ := draftBlocked(t, 3*time.Hour)
	older := time.Now().Add(-time.Hour).In(time.FixedZone("", -7*3600)).Format(time.RFC3339)
	newer := time.Now().Add(-5 * time.Minute).In(time.FixedZone("", -8*3600)).Format(time.RFC3339)
	if older <= newer {
		t.Fatalf("setup: %s does not sort after %s", older, newer)
	}
	for _, at := range []string{older, newer} {
		id := addTaskAsk(t, s, "T-0001")
		if _, err := s.db.Exec(`UPDATE hm_asks SET status='answered', answer='ok', answered=? WHERE id=?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("closed inside the grace of the latest ask close: %v", f.calls)
	}
}

// Without an ask the failed draft-blocked run's PR closes after prDropGrace, as before.
func TestSweepPRsClosesWithoutAsk(t *testing.T) {
	r, _, f, _ := draftBlocked(t, 3*time.Hour)
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatalf("did not close the failed run's PR: %v", f.calls)
	}
}

// A re-file that shares its origin's PR, recorded on its task row rather than its run, is held by the origin's open
// ask, and once that ask is answered the grace counts from the answer for the re-file too.
func TestSweepPRsSharedPRAskGrace(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		ago    time.Duration
		closed bool
	}{
		{"open", "open", 0, false},
		{"answered 5 minutes ago", "answered", 5 * time.Minute, false},
		{"answered over 30 minutes ago", "answered", prDropGrace + 5*time.Minute, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s, f, _ := draftBlocked(t, 3*time.Hour)
			refile := endedRun("T-0002", Failed, "", 3*time.Hour)
			refile.Branch = "factory/t-0001"
			putRuns(t, s, refile)
			addRefile(t, s, "T-0002", "T-0001")
			if _, err := s.db.Exec(`UPDATE tasks SET pr_url=? WHERE id='T-0002'`, "https://github.com/zz-test/www/pull/1"); err != nil {
				t.Fatal(err)
			}
			id := addTaskAsk(t, s, "T-0001")
			if c.status != "open" {
				at := time.Now().Add(-c.ago).Format(time.RFC3339)
				if _, err := s.db.Exec(`UPDATE hm_asks SET status=?, answer='ok', answered=? WHERE id=?`, c.status, at, id); err != nil {
					t.Fatal(err)
				}
			}
			r.sweepPRs()
			if got := len(f.did("close")) > 0; got != c.closed {
				t.Fatalf("closed %v, want %v: %v", got, c.closed, f.calls)
			}
			if c.closed && !strings.Contains(strings.Join(f.did("close"), "\n"), "after the last ask holding this PR closed") {
				t.Fatalf("shared-PR close comment misattributes the ask: %v", f.did("close"))
			}
		})
	}
}

// A re-file on its origin's branch with no PR url recorded anywhere is held by the origin's open ask: closePR records
// the PR it finds by branch on the task and re-reads the sweep before closing. An open ask on a cancelled task holds no
// PR it shares.
func TestSweepPRsBranchShareAndCancelledAsk(t *testing.T) {
	r, s, f, _ := draftBlocked(t, 3*time.Hour)
	refile := endedRun("T-0002", Failed, "", 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	addTaskAsk(t, s, "T-0001")
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("a re-file found the held PR by branch and closed it: %v", f.calls)
	}

	r2, s2, f2, out2 := draftBlocked(t, 3*time.Hour)
	cancelled := endedRun("T-0002", Failed, "https://github.com/zz-test/www/pull/1", 3*time.Hour)
	cancelled.Branch = "factory/t-0001"
	putRuns(t, s2, cancelled)
	addRefile(t, s2, "T-0002", "T-0001")
	setStatus(t, s2, "T-0002", "cancelled")
	addTaskAsk(t, s2, "T-0002")
	r2.sweepPRs()
	if len(f2.did("close")) == 0 {
		t.Fatalf("a cancelled task's ask held the shared PR: %v", f2.calls)
	}
	if strings.Contains(out2.String(), "kept its PR") {
		t.Fatalf("logged a hold by a cancelled task's ask: %q", out2.String())
	}
}

// closePR, finding the task's recorded PR stale, closes the branch's open PR instead only when no open ask holds that
// one: a re-file whose ask holds the branch's PR keeps it from its origin's sweep too.
func TestSweepPRsHoldsBranchPRFoundForStaleURL(t *testing.T) {
	r, s := testRunner(t, "")
	stale := openPRof(1, "factory/elsewhere")
	live := openPRof(2, "factory/t-0001")
	f := newFakePRs(r, stale, live)
	origin := endedRun("T-0001", Failed, stale.URL, 3*time.Hour)
	putRuns(t, s, origin)
	setStatus(t, s, "T-0001", "blocked")
	refile := endedRun("T-0002", Failed, live.URL, 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	addTaskAsk(t, s, "T-0002")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed the branch's PR its re-file's open ask holds: %v", f.calls)
	}
	if len(f.calls) != 0 {
		t.Fatalf("acted on a held branch PR: %v", f.calls)
	}
}

// A re-file on its origin's branch that failed before recording the PR it shares holds that PR with its own ask.
func TestSweepPRsUnrecordedRefileAskHoldsBranchPR(t *testing.T) {
	r, s, f, out := draftBlocked(t, 3*time.Hour)
	refile := endedRun("T-0002", Failed, "", 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	id := addTaskAsk(t, s, "T-0002")
	r.sweepPRs()
	if len(f.did("close")) != 0 {
		t.Fatalf("closed the PR a re-file's ask holds on the shared branch: %v", f.calls)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("T-0001: kept its PR: open ask #%d on T-0002", id)) {
		t.Fatalf("log %q", out.String())
	}
}

// A PR closePR finds by branch keeps the grace of an ask on its own task that closed a minute ago.
func TestSweepPRsBranchPRFoundKeepsAskGrace(t *testing.T) {
	for _, c := range []struct {
		name   string
		ago    time.Duration
		spec   bool
		closed bool
	}{
		{"answered a minute ago", time.Minute, false, false},
		{"answered over 30 minutes ago", prDropGrace + 5*time.Minute, false, true},
		{"spec defect answered an hour ago", time.Hour, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s := testRunner(t, "")
			stale := openPRof(1, "factory/elsewhere")
			live := openPRof(2, "factory/t-0001")
			f := newFakePRs(r, stale, live)
			origin := endedRun("T-0001", Failed, stale.URL, 3*time.Hour)
			putRuns(t, s, origin)
			setStatus(t, s, "T-0001", "blocked")
			owner := endedRun("T-0003", Failed, live.URL, 3*time.Hour)
			owner.Branch = "factory/t-0003"
			if c.spec {
				owner.FailKind = reasonSpecDefect
			}
			putRuns(t, s, owner)
			setStatus(t, s, "T-0003", "blocked")
			id := addTaskAsk(t, s, "T-0003")
			at := time.Now().Add(-c.ago).Format(time.RFC3339)
			if _, err := s.db.Exec(`UPDATE hm_asks SET status='answered', answer='ok', answered=? WHERE id=?`, at, id); err != nil {
				t.Fatal(err)
			}
			r.sweepPRs()
			closedLive := false
			for _, call := range f.did("close") {
				if strings.Contains(call, live.URL) {
					closedLive = true
				}
			}
			if closedLive != c.closed {
				t.Fatalf("closed %s %v, want %v: %v", live.URL, closedLive, c.closed, f.calls)
			}
		})
	}
}

// An open ask on a merged task that once used the branch holds no PR: its work is done.
func TestSweepPRsMergedTaskAskHoldsNoBranchPR(t *testing.T) {
	r, s, f, out := draftBlocked(t, 3*time.Hour)
	done := endedRun("T-0005", Merged, "", 3*time.Hour)
	done.Branch = "factory/t-0001"
	putRuns(t, s, done)
	addTaskAsk(t, s, "T-0005")
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatalf("a merged task's ask held the branch's PR: %v", f.calls)
	}
	if strings.Contains(out.String(), "kept its PR") {
		t.Fatalf("log %q", out.String())
	}
}

// An origin that failed on a spec defect keeps the PR its re-file shares for its own grace after its ask closes, and
// the sweep asks gh nothing about it.
func TestSweepPRsSharedPRKeepsHolderGrace(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	origin := endedRun("T-0001", Failed, pr.URL, 3*time.Hour)
	origin.FailKind = reasonSpecDefect
	putRuns(t, s, origin)
	setStatus(t, s, "T-0001", "blocked")
	refile := endedRun("T-0002", Failed, pr.URL, 3*time.Hour)
	refile.Branch = "factory/t-0001"
	addRefile(t, s, "T-0002", "T-0001")
	putRuns(t, s, refile)
	id := addTaskAsk(t, s, "T-0001")
	at := time.Now().Add(-time.Hour).Format(time.RFC3339)
	if _, err := s.db.Exec(`UPDATE hm_asks SET status='answered', answer='ok', answered=? WHERE id=?`, at, id); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if len(f.calls) != 0 {
		t.Fatalf("acted on a PR its spec-defect origin still holds: %v", f.calls)
	}
}

// Automatic withdrawals need a close time too: otherwise a long-held failed
// PR can become eligible for immediate cleanup when a retry retires its ask.
func TestSweepPRsAutomaticWithdrawalStartsGrace(t *testing.T) {
	for _, mode := range []string{"retire", "requeue"} {
		for _, status := range []string{"open", "answered", "withdrawn"} {
			t.Run(mode+"/"+status, func(t *testing.T) {
				r, s, f, _ := draftBlocked(t, 3*time.Hour)
				ref := "held:T-0001:1"
				id, _, err := s.AddAsk(Ask{Ref: ref, Task: "T-0001", Question: "hold this PR"})
				if err != nil {
					t.Fatal(err)
				}
				old := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
				closed := old
				if status == "open" {
					closed = ""
				}
				if _, err = s.db.Exec("UPDATE hm_asks SET asked=?, status=?, answered=? WHERE id=?", old, status, closed, id); err != nil {
					t.Fatal(err)
				}
				before := time.Now().Add(-time.Second)
				if mode == "retire" {
					err = s.retireOldHoldQuestion(ref, time.Now().Format(time.RFC3339))
				} else {
					task, taskErr := s.Task("T-0001")
					if taskErr != nil {
						t.Fatal(taskErr)
					}
					err = r.saveRetryState(task, nil, nil)
					// A subsequent failed attempt must still respect the withdrawn ask's grace.
					setStatus(t, s, "T-0001", "blocked")
				}
				if err != nil {
					t.Fatal(err)
				}
				var gotStatus, gotClosed string
				if err = s.db.QueryRow("SELECT status,answered FROM hm_asks WHERE id=?", id).Scan(&gotStatus, &gotClosed); err != nil {
					t.Fatal(err)
				}
				if status == "open" {
					at, parseErr := time.Parse(time.RFC3339, gotClosed)
					if gotStatus != "withdrawn" || parseErr != nil || at.Before(before) || at.After(time.Now()) {
						t.Fatalf("withdrawal lacks its actual close time: %q %q", gotStatus, gotClosed)
					}
				} else if gotStatus != status || gotClosed != closed {
					t.Fatalf("changed existing ask history: %q %q", gotStatus, gotClosed)
				}
				r.sweepPRs()
				if got := len(f.did("close")) > 0; got != (status != "open") {
					t.Fatalf("close=%v after %s ask: %v", got, status, f.calls)
				}
			})
		}
	}
}
