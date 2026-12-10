package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// infraGate is a run whose gate_cmd exits 75 where its job first runs: on the clone-mode machine w1 when cloned, else
// here. Here, gate_cmd exits localRC.
type infraGate struct {
	r       *Runner
	run     *Run
	head    string
	localRC int
	ranHere int
}

func newInfraGate(t *testing.T, cloned bool) *infraGate {
	t.Helper()
	r, s := testRunner(t, "")
	g := &infraGate{r: r}
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := run(time.Minute, "", "", nil, append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
		return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
	}
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) {
		g.ranHere++
		return g.localRC, "zz-local-gate\n"
	}
	repo := t.TempDir()
	g.run = &Run{Task: "T-0001", Project: "www", State: Gated, Round: 1, Branch: "factory/t-0001", Worktree: repo}
	if cloned {
		m := newFakeRemote(t, r)
		repo = filepath.Join(m.home, "clone")
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		g.run.Machine, g.run.RemoteHome, g.run.Worktree = "w1", m.home, repo
	}
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "commit", "-q", "--allow-empty", "-m", "zz")
	g.head = mustGit(t, repo, "rev-parse", "HEAD")
	if cloned {
		g.run.Mirror = filepath.Join(t.TempDir(), "mirror")
		mustGit(t, repo, "clone", "-q", repo, g.run.Mirror)
	}
	if err := s.PutRun(g.run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, j := range r.ciJobs() {
			r.dropCIJob(j)
		}
	})
	return g
}

// result asks for the job until gate_cmd has a result on the run.
func (g *infraGate) result(t *testing.T) {
	t.Helper()
	waitFor(t, "the gate result", func() bool {
		_, err := g.r.requestCIJob(g.run, g.head, "exit 75", time.Minute, g.r.logDir(g.run), false)
		if err != nil && !errors.Is(err, errLocalCIRunning) {
			t.Fatal(err)
		}
		return err == nil
	})
}

func (g *infraGate) events(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(g.r.Log.Path)
	return string(b)
}

func TestGateInfraRetriesOnOtherMachine(t *testing.T) {
	g := newInfraGate(t, true)
	g.result(t)
	if g.ranHere != 1 || g.run.LocalCI.RC != 0 || g.run.LocalCI.blocked(g.head) || len(g.r.ciJobs()) != 0 {
		t.Fatalf("ran here %d, local ci %+v, jobs %v", g.ranHere, g.run.LocalCI, g.r.ciJobs())
	}
	ev := g.events(t)
	if !strings.Contains(ev, `"ci_gate.infra_retry"`) || !strings.Contains(ev, `"from":"w1"`) || !strings.Contains(ev, `"to":"local"`) {
		t.Fatalf("events %s", ev)
	}
	if run, err := g.r.Store.Run(g.run.Task); err != nil || run.LocalCI != nil {
		t.Fatalf("a retried head is not held: %+v %v", run, err)
	}
}

func TestGateInfraSecondFailureHolds(t *testing.T) {
	g := newInfraGate(t, true)
	g.localRC = 75
	g.result(t)
	c := g.run.LocalCI
	if g.ranHere != 1 || !c.blocked(g.head) || c.Blocked != "gate infrastructure failure (exit 75 on w1, then on local)" {
		t.Fatalf("ran here %d, local ci %+v", g.ranHere, c)
	}
	if strings.Count(g.events(t), `"ci_gate.infra_retry"`) != 1 {
		t.Fatal("one retry per head")
	}
	if run, err := g.r.Store.Run(g.run.Task); err != nil || !run.LocalCI.blocked(g.head) {
		t.Fatalf("the hold is not stored: %+v %v", run, err)
	}
	if why := c.gateHoldReason(); !strings.Contains(why, "w1, then on local") {
		t.Errorf("hold reason %q", why)
	}
}

func TestGateInfraNoOtherMachineHolds(t *testing.T) {
	g := newInfraGate(t, false) // a shared-home run: its code is only here
	g.localRC = 75
	g.result(t)
	c := g.run.LocalCI
	// 2 runs here: requeueTimedOut's one same-place re-run of an exit 75 (#1692), then the hold, as no other machine can take it
	if g.ranHere != 2 || !c.blocked(g.head) || c.Blocked != "gate infrastructure failure (exit 75 on local; no other machine can run the gate)" {
		t.Fatalf("ran here %d, local ci %+v", g.ranHere, c)
	}
	// a clone-mode run whose mirror is gone has no other machine either
	g = newInfraGate(t, true)
	if err := os.RemoveAll(g.run.Mirror); err != nil {
		t.Fatal(err)
	}
	g.result(t)
	if c := g.run.LocalCI; g.ranHere != 0 || !c.blocked(g.head) || !strings.Contains(c.Blocked, "exit 75 on w1; no other machine") {
		t.Fatalf("ran here %d, local ci %+v", g.ranHere, c)
	}
	if strings.Contains(g.events(t), "ci_gate.infra_retry") {
		t.Fatal("no retry without another machine")
	}
}

func TestWaitingSkipsInfraHold(t *testing.T) {
	infra := &LocalCI{Head: headA, RC: 75, Blocked: gateInfraFailure + " (exit 75 on w1, then on local)"}
	held := func(c *LocalCI, why string) *Run {
		return &Run{Task: "T-0001", State: Held, LocalCI: c, MergeHold: why}
	}
	x := held(infra, infra.gateHoldReason())
	if waiting(x) || !heldForOwner(x) {
		t.Fatal("a gate infrastructure hold is held but not counted against max_waiting")
	}
	baseline := &LocalCI{Head: headA, RC: 76, Blocked: "main baseline fails the same tests"}
	for name, x := range map[string]*Run{
		"baseline":     held(baseline, baseline.gateHoldReason()),
		"timeout":      held(&LocalCI{Head: headA, RC: 124, TimedOut: true}, "the local gate timed out twice on head "+headA[:12]),
		"another hold": held(infra, "judge HOLD: zz"),
		"no gate":      held(nil, "judge HOLD: zz"),
	} {
		if !waiting(x) {
			t.Errorf("%s: a hold for anything else still counts", name)
		}
	}
}
