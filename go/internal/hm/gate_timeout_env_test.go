package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectGateExportsRecordedTimeout(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Tools.Sh = RealTools(r.Env).Sh
	t.Setenv("GATE_TIMEOUT_S", "1")
	rc, out, _ := r.execProjectGate(t.TempDir(), `printf '%s' "$GATE_TIMEOUT_S"`, 2*time.Hour, t.TempDir())
	if rc != 0 || out != "7200" {
		t.Fatalf("timeout env: rc=%d out=%q", rc, out)
	}
}

func TestLocalCIExportsRecordedTimeout(t *testing.T) {
	for _, immediate := range []bool{false, true} {
		name := "background"
		if immediate {
			name = "immediate"
		}
		t.Run(name, func(t *testing.T) {
			f, _ := jobFake(t)
			t.Setenv("GATE_TIMEOUT_S", "1")
			if immediate {
				f.r.Tools.Detach = nil
				f.r.Tools.Sh = RealTools(f.r.Env).Sh
			}
			if _, err := f.s.db.Exec(`UPDATE projects SET gate_cmd='printf "%s" "$GATE_TIMEOUT_S"',gate_timeout_s=7200`); err != nil {
				t.Fatal(err)
			}
			// Fast commands may be adopted and removed during the first poll.
			waitFor(t, "recorded gate result", func() bool {
				err := f.r.localCI(f.run, headA)
				if err != nil && !errors.Is(err, errLocalCIRunning) {
					t.Fatal(err)
				}
				return f.run.LocalCI != nil
			})
			if f.run.LocalCI.RC != 0 || f.run.LocalCI.LimitS != 7200 {
				t.Fatalf("recorded gate: %+v", f.run.LocalCI)
			}
			b, err := os.ReadFile(filepath.Join(f.r.logDir(f.run), "gate-cmd.log"))
			if err != nil || strings.TrimSpace(string(b)) != "7200" {
				t.Fatalf("timeout env: %q %v", b, err)
			}
		})
	}
}

func TestRemoteGatesExportRecordedTimeout(t *testing.T) {
	r, _ := testRunner(t, "")
	m := newFakeRemote(t, r)
	m.env = []string{"GATE_TIMEOUT_S=1"}
	rc, out, _ := r.execProjectGateAt(place{r: r, machine: "w1"}, nil, m.home, `printf '%s' "$GATE_TIMEOUT_S"`, 2*time.Hour, t.TempDir())
	if rc != 0 || out != "7200" {
		t.Fatalf("foreground: %d %q", rc, out)
	}
	repo := filepath.Join(m.home, "clone")
	if err := os.MkdirAll(repo, 0700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "commit", "-q", "--allow-empty", "-m", "test")
	head := mustGit(t, repo, "rev-parse", "HEAD")
	task := &Run{Task: "T-0001", State: Gated, Round: 1, Machine: "w1", Mirror: t.TempDir(), RemoteHome: m.home, Worktree: repo}
	t.Cleanup(func() {
		for _, j := range r.ciJobs() {
			r.dropCIJob(j)
		}
	})
	waitFor(t, "remote gate", func() bool {
		_, err := r.requestCIJob(task, head, `printf '%s' "$GATE_TIMEOUT_S"`, 2*time.Hour, r.logDir(task), false)
		if err != nil && !strings.HasPrefix(err.Error(), "local CI running") {
			t.Fatal(err)
		}
		return err == nil
	})
	if task.LocalCI == nil || task.LocalCI.RC != 0 || strings.TrimSpace(task.LocalCI.Tail) != "7200" {
		t.Fatalf("background: %+v", task.LocalCI)
	}
}
