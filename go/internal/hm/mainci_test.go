package hm

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var headD = strings.Repeat("d", 40)

// mergeRun merges PR n at head: the project's origin/main is then head.
func (f *localCIFake) mergeRun(n, head string) {
	run := *f.run
	run.PRURL, run.MergeSHA, f.clone = "https://github.com/zz-test/www/pull/"+n, head, head
	f.r.startMainCI(&run)
}

func (f *localCIFake) mainJobs() (out []string) {
	for _, j := range f.r.ciJobs() {
		state := "queued"
		if !j.Started.IsZero() {
			state = "started"
		}
		out = append(out, j.Head[:1]+" "+state)
	}
	slices.Sort(out)
	return out
}

func (f *localCIFake) redSHA() string {
	st, red := f.s.RedMain("zz-test/www")
	if !red {
		return ""
	}
	sha, _ := st["sha"].(string)
	return sha
}

func mainEvents(t *testing.T, r *Runner, kind string) (out []Event) {
	t.Helper()
	all, err := r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Event == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestMainCIStartsAfterMerge(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.clone = headC
	f.r.finish(f.run, &PR{MergedAt: "2026-01-01T00:00:00Z"})
	if strings.Join(f.gateAt, ",") != headC {
		t.Fatalf("gate_cmd runs on the new main head: %v", f.gateAt)
	}
	j := theJob(t, f.r, "main-www")
	if j.Main != "www" || j.Head != headC || j.Rank != 1 || j.Clone != "/nonexistent" {
		t.Fatalf("job %+v", j)
	}
	if b, err := os.ReadFile(filepath.Join(j.Dir, "result")); err != nil || string(b) != "0" {
		t.Fatalf("exit code file %q %v", b, err)
	}
	f.r.sweepLocalCI()
	if len(f.r.ciJobs()) != 0 || f.gateDir != "" {
		t.Fatalf("jobs %v, worktree %q", f.mainJobs(), f.gateDir)
	}
	if b, err := os.ReadFile(filepath.Join(j.Dir, "gate-cmd.log")); err != nil || !strings.Contains(string(b), "zz-gate") {
		t.Errorf("log %q %v", b, err)
	}

	// never without ci_gate none and a gate_cmd
	for _, c := range []struct{ ciGate, cmd string }{{"pr", "make test"}, {"", "make test"}, {"none", " "}} {
		f := newLocalCIFake(t, c.ciGate, c.cmd)
		f.r.finish(f.run, &PR{})
		f.r.sweepLocalCI()
		if _, err := os.Stat(f.r.mainCIDir()); len(f.gateAt) != 0 || len(f.r.ciJobs()) != 0 || err == nil {
			t.Errorf("ci_gate %q gate_cmd %q: runs %v", c.ciGate, c.cmd, f.gateAt)
		}
	}
}

func TestMainCIRedSetsRedMain(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	if _, err := f.s.db.Exec(`CREATE TABLE owner_alert_feed (org TEXT, kind TEXT, ref TEXT, since TEXT, link TEXT, first_seen TEXT)`); err != nil {
		t.Fatal(err)
	}
	f.mergeRun("7", headA)
	f.r.sweepLocalCI() // green: PR 7 is not blamed later
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		rank := map[string]int{headA: 1, headC: 2, headD: 3}
		if args[0] == "merge-base" && rank[args[2]] > rank[args[3]] {
			return 1, "", ""
		}
		return git(dir, args...)
	}
	f.gateRC = 2
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	st, red := f.s.RedMain("zz-test/www")
	if !red || st["sha"] != headC || st["run"] != "main-ci:"+headC[:12] || st["since"] == "" || st["by"] != "main_ci" {
		t.Fatalf("record %v", st)
	}
	ev := mainEvents(t, f.r, "main_ci.red")
	if len(ev) != 1 || ev[0].Project != "www" {
		t.Fatalf("events %+v", ev)
	}
	b, _ := json.Marshal(ev[0].Data)
	if !strings.Contains(string(b), `"exit":2`) || !strings.Contains(string(b), `"head":"`+headC+`"`) || !strings.Contains(string(b), `"prs":[8]`) {
		t.Errorf("event data %s", b)
	}
	var ref string
	if err := f.s.db.QueryRow(`SELECT ref FROM owner_alert_feed WHERE kind='red-main'`).Scan(&ref); err != nil || ref != "zz-test/www@"+headC[:12] {
		t.Errorf("alert feed %q %v", ref, err)
	}

	// a stale result of an older head changes nothing once a newer one passed
	m, err := f.r.readMainCI("www")
	if err != nil {
		t.Fatal(err)
	}
	m.Green = headD
	f.r.saveMainCI(m)
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	if n := len(mainEvents(t, f.r, "main_ci.red")); n != 1 || len(f.r.ciJobs()) != 0 {
		t.Fatalf("stale head: %d red events, jobs %v", n, f.mainJobs())
	}
	m.Green = headA
	f.r.saveMainCI(m)

	// the named fix task stays, and the PRs add up until main is green again
	if err := f.s.SetRedMainFix("zz-test/www", "T-0009"); err != nil {
		t.Fatal(err)
	}
	f.mergeRun("9", headD)
	f.r.sweepLocalCI()
	st, _ = f.s.RedMain("zz-test/www")
	b, _ = json.Marshal(mainEvents(t, f.r, "main_ci.red")[1].Data)
	if st["sha"] != headD || st["task"] != "T-0009" || !strings.Contains(string(b), `"prs":[8,9]`) {
		t.Errorf("record %v, event %s", st, b)
	}

	// Main jobs use the same persistent single-retry budget as PR jobs.
	if err := f.s.SetRedMain("zz-test/www", nil); err != nil {
		t.Fatal(err)
	}
	f.gateRC = 124
	f.mergeRun("10", headC)
	j := theJob(t, f.r, "main-www")
	j.TimedOut = true
	if !f.r.requeueTimedOut(j, 124) || j.Timeouts != 1 {
		t.Fatal("first timeout not requeued", j)
	}
	if outcome, err := f.r.startCIJob(j); outcome != ciStarted || err != nil {
		t.Fatal(err)
	}
	j.TimedOut = true
	if f.r.requeueTimedOut(j, 124) {
		t.Fatal("second timeout requeued")
	}
	if err := f.r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	f.r.adoptMainCI(m, j)
	if f.redSHA() != headC {
		t.Fatal("second timeout did not freeze", f.redSHA())
	}

}

func TestMainCIGreenClearsRedMain(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if args[0] == "merge-base" && args[2] == headD { // headD is not in this history
			return 1, "", ""
		}
		return git(dir, args...)
	}
	for _, c := range []struct{ record, head, want string }{
		{headA, headC, ""},    // an older head
		{headC, headC, ""},    // the same head
		{headD, headC, headD}, // not an ancestor: newer, or another history
	} {
		if err := f.s.SetRedMain("zz-test/www", map[string]any{"run": "1", "sha": c.record, "by": mainCIBy, "main_failures": map[string]any{"www": c.record}}); err != nil {
			t.Fatal(err)
		}
		f.mergeRun("1", c.head)
		f.r.sweepLocalCI()
		if got := f.redSHA(); got != c.want {
			t.Errorf("record %.1s, green %.1s: red %.1s, want %.1s", c.record, c.head, got, c.want)
		}
	}
	m, err := f.r.readMainCI("www")
	if err != nil || m.Green != headC || len(m.Merged) != 0 {
		t.Errorf("state %+v %v", m, err)
	}
}

func TestMainCINewerHeadReplacesQueued(t *testing.T) {
	f, dir := jobFake(t)
	f.factoryCfg(t, "local_ci_jobs", "3")
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		rank := map[string]int{headA: 1, headC: 2, headD: 3}
		if args[0] == "merge-base" && rank[args[2]] > rank[args[3]] {
			return 1, "", ""
		}
		return git(dir, args...)
	}
	f.mergeRun("1", headA)
	waitFor(t, "gate_cmd", func() bool { return started(dir) == "main-www" })
	f.mergeRun("2", headC)
	f.mergeRun("3", headD)
	f.r.sweepLocalCI() // the running job has no run and stays
	if got := strings.Join(f.mainJobs(), ", "); got != "a started, d queued" {
		t.Fatalf("jobs: %s", got)
	}
	release(t, dir, "main-www", 0)
	waitFor(t, "both results", func() bool {
		f.r.sweepLocalCI()
		return len(f.r.ciJobs()) == 0
	})
	if m, err := f.r.readMainCI("www"); err != nil || m.Green != headD {
		t.Errorf("state %+v %v", m, err)
	}
	if started(dir) != "main-www main-www" {
		t.Errorf("the replaced head never ran: %q", started(dir))
	}
}

func TestMainCIProjectFailuresRemainIndependent(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	a := &mainCI{Project: "www", Slug: "zz-test/www", Repo: "/nonexistent"}
	b := &mainCI{Project: "other", Slug: a.Slug, Repo: a.Repo}
	j := &ciJob{Head: headC, Dir: t.TempDir()}
	if err := f.r.mainRed(a, j, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.r.mainRed(b, j, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.r.mainGreen(a, headC); err != nil {
		t.Fatal(err)
	}
	st, red := f.s.RedMain(a.Slug)
	if !red {
		t.Fatal("one project's green cleared another project's failure")
	}
	failures := st["main_failures"].(map[string]any)
	if len(failures) != 1 || failures["other"] != headC {
		t.Fatal(failures)
	}
	if err := f.r.mainGreen(b, headC); err != nil {
		t.Fatal(err)
	}
	if _, red = f.s.RedMain(a.Slug); red {
		t.Fatal("all green still frozen")
	}
	// An unrelated monitor's record survives even after this gate passes.
	if err := f.s.SetRedMain(a.Slug, map[string]any{"sha": headC, "run": "external"}); err != nil {
		t.Fatal(err)
	}
	if err := f.r.mainRed(a, j, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.r.mainGreen(a, headC); err != nil {
		t.Fatal(err)
	}
	if st, red = f.s.RedMain(a.Slug); !red || st["run"] != "external" {
		t.Fatal(st)
	}
}

func TestMainCIKeepsResultWhenStateCannotBeSaved(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.mergeRun("1", headC)
	j := theJob(t, f.r, "main-www")
	m, err := f.r.readMainCI("www")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.r.mainCIDir(), "www.json")
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(file, 0700); err != nil {
		t.Fatal(err)
	}
	f.r.adoptMainCI(m, j)
	if len(f.r.ciJobs()) != 1 {
		t.Fatal("forgot result before persisting main state")
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	f.r.adoptMainCI(m, j)
	if len(f.r.ciJobs()) != 0 {
		t.Fatal("result not collected after storage recovered")
	}
	saved, err := f.r.readMainCI("www")
	if err != nil || saved.Green != headC {
		t.Fatal(saved, err)
	}
}

func recheckBoss(f *localCIFake, t *testing.T) {
	t.Helper()
	if _, err := f.s.db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	f.r.Env.Actor, f.r.Env.AgentSession = "boss", true
}

func TestMainCIRecheckQueuesOnceAndAdopts(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	recheckBoss(f, t)
	f.gateRC = 2
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	if f.redSHA() != headC {
		t.Fatal("main not red")
	}
	if _, err := f.r.MainCIRecheck("www", " ", false); err == nil {
		t.Fatal("recheck without a reason")
	}
	runs := len(f.gateAt)
	f.gateRC = 0
	head, err := f.r.MainCIRecheck("www", "intermittent test", false)
	if err != nil || head != headC {
		t.Fatalf("recheck: %q %v", head, err)
	}
	f.r.sweepLocalCI()
	if len(f.gateAt) != runs+1 || len(f.r.ciJobs()) != 0 || f.redSHA() != "" {
		t.Fatalf("runs %d->%d, jobs %v, red %q", runs, len(f.gateAt), f.mainJobs(), f.redSHA())
	}
	m, _ := f.r.readMainCI("www")
	if m.Green != headC || m.Rechecks[headC] != "intermittent test" {
		t.Fatalf("state %+v", m)
	}
	if ev := mainEvents(t, f.r, "main_ci.recheck"); len(ev) != 1 {
		t.Fatalf("events %+v", ev)
	}
}

func TestMainCIRecheckRefusesSecondAtSameHead(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	recheckBoss(f, t)
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	if _, err := f.r.MainCIRecheck("www", "first", false); err != nil {
		t.Fatal(err)
	}
	f.r.sweepLocalCI()
	if _, err := f.r.MainCIRecheck("www", "second", false); err == nil {
		t.Fatal("second recheck at the same head allowed")
	}
	if _, err := f.r.MainCIRecheck("www", "second", true); err == nil {
		t.Fatal("boss approved a second recheck")
	}
	f.r.Env.Actor, f.r.Env.AgentSession = "owner", false
	if _, err := f.r.MainCIRecheck("www", "second", true); err != nil {
		t.Fatalf("owner approval: %v", err)
	}
	f.r.sweepLocalCI()
	// a session cannot claim to be the owner
	f.r.Env.AgentSession = true
	if _, err := f.r.MainCIRecheck("www", "third", true); err == nil {
		t.Fatal("session claimed owner")
	}
}

func TestMainCIRecheckRefusesWhileJobActive(t *testing.T) {
	f, dir := jobFake(t)
	recheckBoss(f, t)
	f.mergeRun("1", headC)
	waitFor(t, "gate_cmd", func() bool { return started(dir) == "main-www" })
	if _, err := f.r.MainCIRecheck("www", "r", false); err == nil || !strings.Contains(err.Error(), "queued or running") {
		t.Fatalf("running job: %v", err)
	}
	release(t, dir, "main-www", 0)
	waitFor(t, "result", func() bool { f.r.sweepLocalCI(); return len(f.r.ciJobs()) == 0 })
	if _, err := f.r.MainCIRecheck("www", "r", false); err != nil {
		t.Fatalf("idle: %v", err)
	}
	if _, err := f.r.MainCIRecheck("www", "r", true); err == nil {
		t.Fatal("queued job did not refuse")
	}
}

func TestMainCIKeepsFailingStepOutputScrubbed(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	const key = "-----BEGIN " + "PRIVATE KEY-----\nMIIBVgIBADANBgkqhkiG9w0BAQEFAASC\n-----END " + "PRIVATE KEY-----"
	f.gateOut = strings.Repeat("x", failingOutputMax) + "\n--- FAIL: TestIntermittent (0.01s)\ntoken " + key + "\n"
	f.gateRC = 1
	f.mergeRun("8", headC)
	j := theJob(t, f.r, "main-www")
	dir := j.Dir
	f.r.sweepLocalCI()
	b, err := os.ReadFile(filepath.Join(dir, "failing-output.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "--- FAIL: TestIntermittent") || strings.Contains(string(b), key) || len(b) > failingOutputMax+200 {
		t.Fatalf("kept %d bytes, key present %v", len(b), strings.Contains(string(b), key))
	}
	if f.gateDir != "" {
		t.Fatal("worktree still there")
	}
}

// preUpgradeState turns the saved main CI state of www into what the version before Tested wrote: no Tested, Green at
// green, the other fields as they were.
func preUpgradeState(t *testing.T, f *localCIFake, green string) {
	t.Helper()
	file := filepath.Join(f.r.mainCIDir(), "www.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	delete(raw, "Tested")
	raw["Green"] = green
	if b, err = json.Marshal(raw); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if m, err := f.r.readMainCI("www"); err != nil || m.Tested != "" || m.Green != green {
		t.Fatalf("state %+v %v", m, err)
	}
}

// redMainAt: main of www failed at headC and the job is adopted; the state is then rewritten as pre-upgrade state.
func redMainAt(t *testing.T, green string) *localCIFake {
	f := newLocalCIFake(t, "none", "make test")
	recheckBoss(f, t)
	f.gateRC = 2
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	if f.redSHA() != headC || len(f.r.ciJobs()) != 0 {
		t.Fatal("main not red")
	}
	preUpgradeState(t, f, green)
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if args[0] == "merge-base" && args[len(args)-2] == headC && args[len(args)-1] == headA {
			return 1, "", "" // headC does not contain headA's successor: headA is the older head
		}
		return git(dir, args...)
	}
	return f
}

func TestMainCIRecheckPreUpgradeRedState(t *testing.T) {
	f := redMainAt(t, headA)
	f.gateRC = 0
	head, err := f.r.MainCIRecheck("www", "intermittent", false)
	if err != nil || head != headC {
		t.Fatalf("recheck: %q %v", head, err)
	}
	if got := f.mainJobs(); len(got) != 1 || !strings.HasPrefix(got[0], headC[:1]+" ") {
		t.Fatalf("jobs %v", got)
	}
	job := theJob(t, f.r, "main-www")
	oldSteps := filepath.Join(job.Dir, "failing-steps")
	_ = os.MkdirAll(oldSteps, 0700)
	_ = os.WriteFile(filepath.Join(oldSteps, "001.log"), []byte("old failure"), 0600)
	_ = os.WriteFile(filepath.Join(job.Dir, "failing-output.log"), []byte("old failure"), 0600)
	f.r.sweepLocalCI()
	if f.redSHA() != "" {
		t.Fatal("main still red after the green recheck")
	}
	for _, old := range []string{oldSteps, filepath.Join(job.Dir, "failing-output.log")} {
		if _, err := os.Stat(old); !os.IsNotExist(err) {
			t.Fatalf("stale failure survives green run: %s (%v)", old, err)
		}
	}
}

func TestMainCIRecheckFailsClosedOnUnknownState(t *testing.T) {
	refused := func(t *testing.T, f *localCIFake, want string) {
		t.Helper()
		_, err := f.r.MainCIRecheck("www", "r", false)
		if err == nil || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Fatalf("want a refusal with %q: %v", want, err)
		}
		if len(f.r.ciJobs()) != 0 {
			t.Fatal("a job was queued")
		}
		if m, _ := f.r.readMainCI("www"); len(m.Rechecks) != 0 || m.Want {
			t.Fatalf("state changed: %+v", m)
		}
	}
	t.Run("no failure and no green", func(t *testing.T) {
		f := redMainAt(t, "")
		if err := f.s.SetRedMain("zz-test/www", nil); err != nil {
			t.Fatal(err)
		}
		refused(t, f, "unknown")
	})
	t.Run("failure at another head", func(t *testing.T) {
		f := redMainAt(t, headA)
		if err := f.s.SetRedMain("zz-test/www", map[string]any{"by": mainCIBy, "sha": headD, "run": "x",
			"main_failures": map[string]any{"www": headD}}); err != nil {
			t.Fatal(err)
		}
		refused(t, f, "last tested at")
	})
	t.Run("red-main record unreadable", func(t *testing.T) {
		f := redMainAt(t, headA)
		if _, err := f.s.db.Exec(`UPDATE config SET value='{not json' WHERE key='red_main:zz-test/www'`); err != nil {
			t.Fatal(err)
		}
		refused(t, f, "cannot be read")
	})
}

// TestMainCIKeepsFullStepLogNotSummary runs a real gate_cmd script that writes its full step log under the working
// directory, with the failing test far before the end, and prints only a short summary. After the checkout is removed
// as the runner does, the kept file holds the test name, is bounded and scrubbed, and the exit code is the gate's own.
func TestMainCIKeepsFullStepLogNotSummary(t *testing.T) {
	const key = "-----BEGIN " + "PRIVATE KEY-----\nMIIBVgIBADANBgkqhkiG9w0BAQEFAASC\n-----END " + "PRIVATE KEY-----"
	gate := `mkdir -p .gate-tmp
{ echo "=== RUN TestOnlyInStepLog"; echo "--- FAIL: TestOnlyInStepLog (0.01s)"; echo "token ` + strings.ReplaceAll(key, "\n", `\n`) + `"
  for i in $(seq 1600); do echo "successful sibling output $i"; done; } > .gate-tmp/go-test.log
head -c 400000 /dev/zero | tr "\0" x > .gate-tmp/big.log; echo error >> .gate-tmp/big.log
{ echo "--- FAIL: TestOutsideTail (0.01s)"; head -c 9000000 /dev/zero | tr "\0" x; echo; } > .gate-tmp/huge.log
printf "go-test 3\nbig 1\nhuge 1" > .gate-tmp/pr.steps
echo "go-test FAIL"; tail -n 15 .gate-tmp/go-test.log; exit 3`
	f := newLocalCIFake(t, "none", gate)
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		switch {
		case args[0] == "worktree" && args[1] == "add": // a real, empty repository where the checkout is
			if out, err := exec.Command("git", "-C", args[len(args)-2], "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v %s", err, out)
			}
		case args[0] == "worktree" && args[1] == "remove":
			_ = os.RemoveAll(args[len(args)-1])
		}
		return git(dir, args...)
	}
	f.r.Tools.Sh = func(dir string, _ time.Duration, env []string, a ...string) (int, string) {
		cmd := exec.Command(a[0], a[1:]...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), string(out)
		}
		return 0, string(out)
	}
	f.mergeRun("8", headC)
	j := theJob(t, f.r, "main-www")
	dir, checkout := j.Dir, j.Checkout
	f.r.sweepLocalCI()
	if _, err := os.Stat(checkout); err == nil {
		t.Fatal("the checkout is still there")
	}
	b, err := os.ReadFile(filepath.Join(dir, "failing-output.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "--- FAIL: TestOnlyInStepLog") || strings.Contains(string(b), "MIIBVgIBADANBgkq") || len(b) > failingOutputMax+200 {
		t.Fatalf("kept %d bytes, name present %v", len(b), strings.Contains(string(b), "TestOnlyInStepLog"))
	}
	full, err := os.ReadFile(filepath.Join(dir, "failing-steps", "001.log"))
	if err != nil || !strings.Contains(string(full), "successful sibling output 1600") || !strings.Contains(string(full), "TestOnlyInStepLog") || strings.Contains(string(full), "MIIBVgIBADANBgkq") {
		t.Fatalf("complete failed step was lost or unsanitized: %v", err)
	}
	big, err := os.ReadFile(filepath.Join(dir, "failing-steps", "002.log"))
	if err != nil || len(big) > failingOutputMax+200 || !strings.Contains(string(big), "bytes cut from the start") {
		t.Fatalf("large step is not individually bounded: %d bytes, %v", len(big), err)
	}
	if !strings.Contains(string(b), "TestOutsideTail") {
		t.Fatal("large log lost its early failing test name")
	}
	if _, err := os.Stat(filepath.Join(dir, "failing-steps", "003.log")); err != nil {
		t.Fatal("manifest's final non-newline entry was dropped:", err)
	}
	if g, _ := os.ReadFile(filepath.Join(dir, "gate-cmd.log")); strings.Contains(string(g), "TestOnlyInStepLog") {
		t.Fatal("the name is in the summary: the test proves nothing")
	}
	if ev := mainEvents(t, f.r, "main_ci.red"); len(ev) != 1 || ev[0].Data["exit"] != float64(3) && ev[0].Data["exit"] != 3 {
		t.Fatalf("red events %+v", ev)
	}
}

func TestMainCIScrubsBeforeStepTruncation(t *testing.T) {
	raw := "prefix\n-----BEGIN " + "PRIVATE KEY-----\n" + strings.Repeat("SENSITIVEBODY", 2000) + "\n-----END " + "PRIVATE KEY-----\n--- FAIL: TestAfterKey (0.01s)\n"
	got := scrubbedLogTail([]byte(raw), 6144)
	if strings.Contains(got, "SENSITIVEBODY") || !strings.Contains(got, "TestAfterKey") {
		t.Fatal("key block split before scrubbing")
	}
}

func TestMainCIStepSliceDropsPartialKey(t *testing.T) {
	raw := "SENSITIVEPARTIAL\nSENSITIVEBODY\n-----END " + "PRIVATE KEY-----\n--- FAIL: TestAfterKey (0.01s)\n"
	got := scrubStepSlice([]byte(raw), true)
	if strings.Contains(got, "SENSITIVE") || !strings.Contains(got, "TestAfterKey") {
		t.Fatal("partial key block leaked or failure lost")
	}
}
func TestMainCIStepIndexPrioritizesActualFailures(t *testing.T) {
	strong := "--- FAIL: TestActualFailure (0.01s)\n"
	tail := "error " + strings.Repeat("x", 9000) + "\n" + strings.Repeat("ordinary error detail\n", 600) + strong
	got := stepDiagnosticIndex(strong, tail)
	if !strings.HasPrefix(got, strong) || len(got) > 6144 {
		t.Fatal("actual failure lost behind generic or long lines")
	}
}
