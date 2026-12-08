package hm

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

type rejectMergedStore struct{ Store }

func (s rejectMergedStore) PutRun(run *Run) error {
	if run.State == Merged {
		return errors.New("injected merged-state write failure")
	}
	return s.Store.PutRun(run)
}

func TestReapMergeRequiresPersistedState(t *testing.T) {
	for _, reject := range []bool{true, false} {
		name := "saved"
		if reject {
			name = "save fails"
		}
		t.Run(name, func(t *testing.T) {
			r, s := reapRunner(t)
			wt := t.TempDir()
			run := &Run{Task: "T-0001", Round: 1, State: Merging, Worktree: wt, Agent: "zz-test-agent"}
			if err := s.PutRun(run); err != nil {
				t.Fatal(err)
			}
			p := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, marked(run.Task))
			// No group record: deferring only to reapEnded would miss this process.
			if _, err := os.Stat(r.procFile(run.Task)); !os.IsNotExist(err) {
				t.Fatalf("unexpected group record: %v", err)
			}
			if reject {
				r.Store = rejectMergedStore{s}
			}
			closed := false
			hc := r.Tools.HC
			r.Tools.HC = func(args ...string) (int, string, string) {
				if len(args) > 0 && args[0] == "kill" {
					closed = true
					saved, err := s.Run(run.Task)
					if err != nil || saved == nil || saved.State != Merged {
						t.Errorf("session closed before merged state was saved: %v %v", saved, err)
					}
				}
				return hc(args...)
			}
			r.finish(run, &PR{State: "MERGED"})
			if reject {
				if run.State != Merging || closed || p.ended(100*time.Millisecond) {
					t.Fatalf("failed save must retain retryable state and processes: state=%s closed=%v", run.State, closed)
				}
				r.Store = s
				r.finish(run, &PR{State: "MERGED"})
				if run.State != Merged || !closed || !p.ended(5*time.Second) {
					t.Fatal("retry after storage recovery did not finish cleanup")
				}
			} else if !closed || !p.ended(5*time.Second) {
				procs, err := listProcs()
				t.Fatalf("saved merge must close session and reap marker-only process immediately: closed=%v marker=%q cwd=%q scan=%v events=%v", closed, procMarker(p.cmd.Process.Pid), procCwds(procs)[p.cmd.Process.Pid], err, reapEvents(t, r))
			}
		})
	}
}
