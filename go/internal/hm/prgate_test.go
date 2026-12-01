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
