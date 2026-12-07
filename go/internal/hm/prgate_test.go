package hm

import (
	"strings"
	"testing"
	"time"
)

// recordGateCmds makes every project command succeed and returns what ran, in order.
func recordGateCmds(f *localCIFake) *[]string {
	var ran []string
	f.r.Tools.Sh = func(dir string, _ time.Duration, _ []string, a ...string) (int, string) {
		if len(a) == 3 && a[0] == "bash" && a[1] == "-c" {
			ran = append(ran, a[2])
		}
		return 0, "ok\n"
	}
	return &ran
}

func setPRGateCmd(t *testing.T, f *localCIFake, cmd string) {
	t.Helper()
	if _, err := f.s.db.Exec(`UPDATE projects SET pr_gate_cmd=? WHERE id='www'`, cmd); err != nil {
		t.Fatal(err)
	}
}

// A PR head runs pr_gate_cmd; the job record keeps the command it ran.
func TestPRGateCmdRunsOnPRHead(t *testing.T) {
	t.Parallel()
	f := newLocalCIFake(t, "none", "make test")
	setPRGateCmd(t, f, "make pr")
	ran := recordGateCmds(f)
	f.r.gated(f.run)
	if strings.Join(*ran, "|") != "make pr" {
		t.Fatalf("commands run on the PR head: %v", *ran)
	}
	if f.run.LocalCI == nil || f.run.LocalCI.Head != headA || f.run.LocalCI.RC != 0 {
		t.Fatalf("result %+v", f.run.LocalCI)
	}
	// the merge step's own request for a new head uses it too
	f.run.LocalCI, f.prHead, f.clone = nil, headC, headC
	*ran = nil
	if err := f.r.localCI(f.run, headC); err != nil || strings.Join(*ran, "|") != "make pr" {
		t.Fatalf("localCI: %v, commands %v", err, *ran)
	}
}

// Without pr_gate_cmd (empty or blank) a PR head runs gate_cmd, as before.
func TestPRGateCmdEmptyKeepsGateCmd(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"", "  "} {
		f := newLocalCIFake(t, "none", "make test")
		setPRGateCmd(t, f, v)
		ran := recordGateCmds(f)
		f.r.gated(f.run)
		if strings.Join(*ran, "|") != "make test" {
			t.Fatalf("pr_gate_cmd %q: commands run %v", v, *ran)
		}
	}
}

// Main always runs gate_cmd, whatever pr_gate_cmd says.
func TestMainCIIgnoresPRGateCmd(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	setPRGateCmd(t, f, "make pr")
	ran := recordGateCmds(f)
	f.mergeRun("7", headA)
	f.r.sweepLocalCI()
	if strings.Join(*ran, "|") != "make test" {
		t.Fatalf("commands run on main: %v", *ran)
	}
}

// A queued or finished PR job counts only for the command it ran: changing pr_gate_cmd drops it.
func TestPRGateCmdChangeDropsJob(t *testing.T) {
	t.Parallel()
	f, dir := jobFake(t)
	var script string
	if err := f.s.db.QueryRow(`SELECT gate_cmd FROM projects WHERE id='www'`).Scan(&script); err != nil {
		t.Fatal(err)
	}
	setPRGateCmd(t, f, script+"\n# pr")
	f.r.gated(f.run)
	j := theJob(t, f.r, "T-0001")
	if j.Cmd != script+"\n# pr" {
		t.Fatalf("job ran %q, want pr_gate_cmd", j.Cmd)
	}
	release(t, dir, "T-0001", 0)
	waitFor(t, "the result", ended(f.r, j))
	setPRGateCmd(t, f, "make other")
	f.r.sweepLocalCI()
	if run, err := f.s.Run("T-0001"); err != nil || run.LocalCI != nil || len(f.r.ciJobs()) != 0 {
		t.Fatalf("run %+v %v, jobs %v", run.LocalCI, err, f.r.ciJobs())
	}
}

func TestPRGateCachedResultRequiresCurrentCommand(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"set", "edit", "clear", "timeout", "legacy"} {
		t.Run(change, func(t *testing.T) {
			f := newLocalCIFake(t, "none", "make test")
			if change != "set" {
				setPRGateCmd(t, f, "make pr")
			}
			ran := recordGateCmds(f)
			if err := f.r.localCI(f.run, headA); err != nil {
				t.Fatal(err)
			}
			if len(*ran) != 1 {
				t.Fatal("initial job did not run")
			}
			switch change {
			case "set", "edit":
				setPRGateCmd(t, f, "make changed")
			case "clear":
				setPRGateCmd(t, f, "")
			case "timeout":
				if _, err := f.s.db.Exec(`UPDATE projects SET gate_timeout_s=27 WHERE id='www'`); err != nil {
					t.Fatal(err)
				}
			case "legacy":
				f.run.LocalCI.Cmd = ""
			}
			in, _, err := f.r.gatherMerge(f.run)
			if err != nil || in.CI != "pending" {
				t.Fatalf("stale result accepted: %s %v", in.CI, err)
			}
			if len(*ran) != 1 {
				t.Fatal("dry merge read launched a job")
			}
			if err := f.r.localCI(f.run, headA); err != nil {
				t.Fatal(err)
			}
			if len(*ran) != 2 {
				t.Fatal("changed gate was not tested")
			}
			if err := f.r.localCI(f.run, headA); err != nil || len(*ran) != 2 {
				t.Fatal("current result was not reused")
			}
		})
	}
}
func TestPRGateCannotReplaceMissingMainGate(t *testing.T) {
	f := newLocalCIFake(t, "none", "")
	setPRGateCmd(t, f, "make pr")
	if _, _, err := f.r.readPRGate("www"); err == nil {
		t.Fatal("PR-only testing silently disabled main gate")
	}
}

func TestPRGateCommandChangeDoesNotReleaseOwnerHold(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.run.LocalCI = &LocalCI{Head: headA, RC: 75, Blocked: "gate infrastructure failure"}
	setPRGateCmd(t, f, "make changed")
	ran := recordGateCmds(f)
	if err := f.r.localCI(f.run, headA); err != nil || len(*ran) != 0 || !f.run.LocalCI.blocked(headA) {
		t.Fatalf("owner hold lost: %v %+v", err, f.run.LocalCI)
	}
}
func TestPRGateMigrationPreservesFullGate(t *testing.T) {
	f := newLocalCIFake(t, "none", "make full")
	if _, err := f.s.db.Exec(`ALTER TABLE projects DROP COLUMN pr_gate_cmd`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := addPRGateCmd(f.s.db); err != nil {
			t.Fatal(err)
		}
	}
	if cmd, _, err := f.r.readPRGate("www"); err != nil || cmd != "make full" {
		t.Fatalf("migration changed default: %q %v", cmd, err)
	}
}
