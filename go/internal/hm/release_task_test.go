package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const releaseJWT = "eyJhbGciOiJFUzI1NiJ9.eyJpc3MiOiJ6ei10ZXN0In0.c2lnbmF0dXJl"

// releaseRig is a runner whose project www has a real origin, a stale and dirty checkout of it, and a fake release_cmd.
type releaseRig struct {
	r                      *Runner
	s                      *SQLite
	task, calls, tip, seed string
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=zz", "-c", "user.email=zz@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeT(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// newReleaseRig files one release task. The fake command records its arguments, directory, HEAD, branch and git status,
// then runs body.
func newReleaseRig(t *testing.T, config, body string) *releaseRig {
	t.Helper()
	r, s := testRunner(t, "owner")
	root := t.TempDir()
	origin, seed, checkout := filepath.Join(root, "origin"), filepath.Join(root, "seed"), filepath.Join(root, "checkout")
	gitT(t, root, "init", "--quiet", "--bare", "--initial-branch=main", origin)
	gitT(t, root, "clone", "--quiet", origin, seed)
	if err := os.MkdirAll(filepath.Join(seed, ".hivemill"), 0o700); err != nil {
		t.Fatal(err)
	}
	if config == "" {
		config = `{"submitExternal": false}`
	}
	writeT(t, filepath.Join(seed, ".hivemill", "ios-release.json"), config, 0o600)
	gitT(t, seed, "add", ".")
	gitT(t, seed, "commit", "--quiet", "-m", "one")
	gitT(t, seed, "push", "--quiet", "origin", "HEAD:main")
	gitT(t, root, "clone", "--quiet", origin, checkout)
	gitT(t, checkout, "checkout", "--quiet", "-b", "work")
	writeT(t, filepath.Join(checkout, "dirty"), "x", 0o600)
	// origin moves after the checkout was cloned: only a fetch sees it
	gitT(t, seed, "commit", "--quiet", "--allow-empty", "-m", "two")
	gitT(t, seed, "push", "--quiet", "origin", "HEAD:main")
	if _, err := s.db.Exec(`UPDATE projects SET repo_path=? WHERE id='www'`, checkout); err != nil {
		t.Fatal(err)
	}

	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			return 1, "", string(out)
		}
		return 0, string(out), ""
	}

	calls := filepath.Join(root, "calls")
	script := "#!/bin/sh\n" +
		`echo "args=$* dir=$(pwd -P) head=$(git rev-parse HEAD) branch=$(git rev-parse --abbrev-ref HEAD) dirty=$(git status --porcelain | wc -l | tr -d '[:space:]')" >> '` +
		calls + "'\n" + body
	writeT(t, filepath.Join(r.Env.UserHome, "release.sh"), script, 0o700)
	if err := s.SetReleaseCmd("www", "~/release.sh"); err != nil {
		t.Fatal(err)
	}
	task, err := s.AddReleaseTask("G-001", "release build of www", "", "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	return &releaseRig{r: r, s: s, task: task, calls: calls, tip: gitT(t, seed, "rev-parse", "HEAD"), seed: seed}
}

const releaseOK = `echo "uploading" >&2
echo '{"ok":true,"exitCode":0,"mode":"release","build":42,"groups":[{"name":"Team","status":"added"}],"error":null}'
`

func (g *releaseRig) lines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(g.calls)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (g *releaseRig) start(t *testing.T) {
	t.Helper()
	if err := g.r.Start(g.task); err != nil {
		t.Fatal(err)
	}
}

func (g *releaseRig) want(t *testing.T, status, state string) string {
	t.Helper()
	got, _, err := g.s.TaskState(g.task)
	if err != nil {
		t.Fatal(err)
	}
	st, result, err := g.s.Release(g.task)
	if err != nil {
		t.Fatal(err)
	}
	if got != status || st != state {
		t.Fatalf("task %s, release %q; want %s, %q\nlog:\n%s", got, st, status, state, g.log())
	}
	return result
}

func (g *releaseRig) log() string {
	b, _ := os.ReadFile(g.r.ReleaseLog(g.task))
	return string(b)
}

func (g *releaseRig) openAsk(t *testing.T) Ask {
	t.Helper()
	asks, err := g.s.Asks("open")
	if err != nil {
		t.Fatal(err)
	}
	if len(asks) != 1 || asks[0].Task != g.task {
		t.Fatalf("open questions: %+v", asks)
	}
	return asks[0]
}

func TestReleaseTaskRunsFromCleanMain(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	ready, _, err := g.r.Queue([]string{"www"})
	if err != nil || len(ready) != 1 || ready[0].ID != g.task || ready[0].Kind != KindRelease {
		t.Fatalf("a release task needs no spec or criteria to be startable: %+v %v", ready, err)
	}
	g.start(t)
	g.want(t, "done", releaseDone)
	wt := filepath.Join(g.r.Env.Home, "worktrees", "release-"+g.task)
	real, err := filepath.EvalSymlinks(g.r.Env.Home)
	if err != nil {
		t.Fatal(err)
	}
	where := "dir=" + filepath.Join(real, "worktrees", "release-"+g.task) + " head=" + g.tip + " branch=HEAD dirty=0"
	for _, line := range g.lines(t) {
		if !strings.Contains(line, where) {
			t.Errorf("ran %q, want %q", line, where)
		}
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	if run, _ := g.s.Run(g.task); run != nil {
		t.Errorf("a release task has no session run: %+v", run)
	}
}

func TestReleaseTaskDryRunFirst(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	g.start(t)
	lines := g.lines(t)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "args=--dry-run dir=") || !strings.HasPrefix(lines[1], "args= dir=") {
		t.Fatalf("calls: %q", lines)
	}

	t.Setenv("HIVEMILL_REDACT_VALUES", "/zz/keys/AuthKey_ZZTEST.p8")
	g = newReleaseRig(t, "", `i=0; while [ $i -lt 60 ]; do echo "line $i"; i=$((i+1)); done
echo "token `+releaseJWT+` key AuthKey_ZZTEST.p8"
echo '{"ok":false,"exitCode":4,"mode":"dry-run","build":null,"error":"no signing identity"}'
exit 4
`)
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if lines := g.lines(t); len(lines) != 1 {
		t.Fatalf("a failed dry run must not be followed by a release: %q", lines)
	}
	q := g.openAsk(t).Question
	for _, s := range []string{"exit 4", "no signing identity", "line 59", redactMask} {
		if !strings.Contains(q, s) {
			t.Errorf("the question lacks %q:\n%s", s, q)
		}
	}
	if strings.Contains(q, "line 5\n") {
		t.Errorf("the question holds more than the last %d lines:\n%s", releaseTailLines, q)
	}
	for _, secret := range []string{releaseJWT, "AuthKey_ZZTEST"} {
		if strings.Contains(q, secret) || strings.Contains(g.log(), secret) {
			t.Errorf("%q is not redacted", secret)
		}
	}
	var work int
	if err := g.s.db.QueryRow(`SELECT COUNT(*) FROM planner_work WHERE kind='release.failed' AND ref=?`, g.task).Scan(&work); err != nil || work != 1 {
		t.Errorf("planner work items: %d %v", work, err)
	}
}

func TestReleaseTaskRecordsBuild(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	g.start(t)
	result := g.want(t, "done", releaseDone)
	for _, s := range []string{`"build":42`, `"state":"VALID"`, `"name":"Team"`} {
		if !strings.Contains(result, s) {
			t.Errorf("the result lacks %s: %s", s, result)
		}
	}
	if err := g.r.Start(g.task); err == nil {
		t.Error("a done release started again")
	}

	// the release job that died is failed, not run again
	g = newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "in_progress", ""); err != nil {
		t.Fatal(err)
	}
	g.r.sweepReleases()
	g.want(t, "blocked", releaseFailed)
	if lines := g.lines(t); len(lines) != 0 {
		t.Errorf("calls: %q", lines)
	}
}

func TestReleaseTaskRefusesSubmit(t *testing.T) {
	answer := func(g *releaseRig, id int64, text string) {
		t.Helper()
		if err := g.s.CloseAsk(id, "answered", text, "owner"); err != nil {
			t.Fatal(err)
		}
		if err := g.s.TaskStatus(g.task, "todo", ""); err != nil {
			t.Fatal(err)
		}
	}

	// a command that names submit does not run at all
	g := newReleaseRig(t, "", releaseOK)
	if err := g.s.SetReleaseCmd("www", "~/release.sh --submit"); err != nil {
		t.Fatal(err)
	}
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	q := g.openAsk(t)
	if !strings.Contains(q.Question, "release build N") || len(g.lines(t)) != 0 {
		t.Fatalf("question %q, calls %q", q.Question, g.lines(t))
	}
	// an answer for another build lets the dry run happen and nothing else
	answer(g, q.ID, "release build 41")
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if lines := g.lines(t); len(lines) != 1 || !strings.HasPrefix(lines[0], "args=--submit --dry-run ") {
		t.Fatalf("calls: %q", lines)
	}

	// without an approval the real run is told not to submit, whatever config a wrapper names
	g = newReleaseRig(t, "", `echo "step=$1 nosubmit=$HIVEMILL_NO_SUBMIT" >&2`+"\n"+releaseOK)
	g.start(t)
	g.want(t, "done", releaseDone)
	if log := g.log(); !strings.Contains(log, "step= nosubmit=1") {
		t.Fatalf("log:\n%s", log)
	}

	// submitExternal true in the config: the dry run only, until the owner names the build
	g = newReleaseRig(t, `{"submitExternal": true}`, releaseOK)
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	q = g.openAsk(t)
	if lines := g.lines(t); len(lines) != 1 || !strings.Contains(q.Question, `"release build 42"`) {
		t.Fatalf("question %q, calls %q", q.Question, lines)
	}
	answer(g, q.ID, "release build 42")
	g.start(t)
	g.want(t, "done", releaseDone)
	if lines := g.lines(t); len(lines) != 3 {
		t.Fatalf("calls: %q", lines)
	}

	// an approval given to another task's question does not count
	g = newReleaseRig(t, `{"submitExternal": true}`, releaseOK)
	id, _, err := g.s.AddAsk(Ask{Project: "www", Question: "ship?", AskedBy: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.s.CloseAsk(id, "answered", "release build 42", "owner"); err != nil {
		t.Fatal(err)
	}
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if lines := g.lines(t); len(lines) != 1 {
		t.Fatalf("calls: %q", lines)
	}

	// submit hidden in a variable is still seen, and the variable's value is not logged
	t.Setenv("ZZ_RELEASE_FLAG", "--submit")
	g = newReleaseRig(t, "", releaseOK)
	if err := g.s.SetReleaseCmd("www", "~/release.sh $ZZ_RELEASE_FLAG"); err != nil {
		t.Fatal(err)
	}
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if lines := g.lines(t); len(lines) != 0 {
		t.Fatalf("calls: %q", lines)
	}
	t.Setenv("ZZ_RELEASE_FLAG", "zz-plain-value")
	g = newReleaseRig(t, "", releaseOK)
	if err := g.s.SetReleaseCmd("www", "~/release.sh $ZZ_RELEASE_FLAG"); err != nil {
		t.Fatal(err)
	}
	g.start(t)
	g.want(t, "done", releaseDone)
	if strings.Contains(g.log(), "zz-plain-value") {
		t.Errorf("the expanded value is logged:\n%s", g.log())
	}

	// a config nobody can read is refused too
	g = newReleaseRig(t, `{"submitExternal": `, releaseOK)
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if lines := g.lines(t); len(lines) != 0 {
		t.Fatalf("calls: %q", lines)
	}

	// and so is a --config that is not there
	g = newReleaseRig(t, "", releaseOK)
	if err := g.s.SetReleaseCmd("www", "~/release.sh --config=~/missing.json"); err != nil {
		t.Fatal(err)
	}
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if q := g.openAsk(t).Question; !strings.Contains(q, filepath.Join(g.r.Env.UserHome, "missing.json")) || len(g.lines(t)) != 0 {
		t.Errorf("question %q", q)
	}
}

// An approved submit cuts the approved build and no other, and a running release is not started again.
func TestReleaseTaskGuards(t *testing.T) {
	other := `case "$1" in --dry-run) echo '{"ok":true,"build":42}' ;; *) echo '{"ok":true,"build":43}' ;; esac
`
	g := newReleaseRig(t, `{"submitExternal": true}`, other)
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if err := g.s.CloseAsk(g.openAsk(t).ID, "answered", "release build 42", "owner"); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "todo", ""); err != nil {
		t.Fatal(err)
	}
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if q := g.openAsk(t).Question; !strings.Contains(q, "allowed build 42") {
		t.Errorf("question %q", q)
	}

	g = newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Start(g.task); err == nil || len(g.lines(t)) != 0 {
		t.Errorf("a running release started again: %v", err)
	}
}

// A dead job whose release_cmd still runs stays live; once its processes are gone it is failed. The dashboard sees both
// ends of a release.
func TestReleaseTaskOrphanAndOutcome(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "in_progress", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(g.r.releaseDir(g.task), 0o700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command("sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill() })
	writeT(t, g.r.releasePgid(g.task), strconv.Itoa(child.Process.Pid), 0o600)
	if _, err := g.r.HoldRelease(g.task); err == nil {
		t.Error("a running release was held for a status change")
	}
	g.r.sweepReleases()
	g.want(t, "in_progress", releaseRunning)
	_ = child.Process.Kill()
	_, _ = child.Process.Wait()
	g.r.sweepReleases()
	g.want(t, "blocked", releaseFailed)

	for event, outcome := range map[string]string{"release.done": "released", "release.failed": "FAIL: no", "release.started": "open"} {
		x := Row{Outcome: "FAIL: old"}
		x.apply(Event{Event: event, Data: map[string]any{"why": "no"}})
		if x.Outcome != outcome || terminalEvents[event] != (event != "release.started") {
			t.Errorf("%s: outcome %q, terminal %v", event, x.Outcome, terminalEvents[event])
		}
	}
}

func TestReleaseBuildIdentityIsExact(t *testing.T) {
	for _, c := range []struct {
		build, approval string
		pass            bool
	}{
		{`"42"`, "42", true},
		{`42.4`, "42", false},
		{`9007199254740993`, "9007199254740992", false},
		{`9007199254740993`, "9007199254740993", true},
	} {
		t.Run(c.build+"/"+c.approval, func(t *testing.T) {
			g := newReleaseRig(t, `{"submitExternal":true}`, `echo '{"ok":true,"build":`+c.build+`}'`+"\n")
			id, _, err := g.s.AddAsk(Ask{Project: "www", Task: g.task, Question: "approve build?", AskedBy: "runner"})
			if err != nil {
				t.Fatal(err)
			}
			if err := g.s.CloseAsk(id, "answered", "release build "+c.approval, "owner"); err != nil {
				t.Fatal(err)
			}
			g.start(t)
			if c.pass {
				g.want(t, "done", releaseDone)
			} else {
				g.want(t, "blocked", releaseFailed)
				if got := len(g.lines(t)); got != 1 {
					t.Fatalf("unapproved real command ran: %d calls", got)
				}
			}
		})
	}
}

func TestReleaseOrphanDoesNotExpireWhileAlive(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if err := os.MkdirAll(g.r.releaseDir(g.task), 0700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command("sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	p := g.r.releasePgid(g.task)
	writeT(t, p, strconv.Itoa(child.Process.Pid), 0600)
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	if !g.r.releaseOrphaned(g.task) {
		t.Fatal("live upload treated as gone solely because its record is old")
	}
	writeT(t, p, "incomplete", 0600)
	if !g.r.releaseOrphaned(g.task) {
		t.Fatal("unreadable identity treated as proof the upload ended")
	}
}

func TestReleaseEnvironmentCannotSupplyApproval(t *testing.T) {
	t.Setenv("HIVEMILL_RELEASE_BUILD", "999")
	t.Setenv("HIVEMILL_NO_SUBMIT", "0")
	for _, approved := range []bool{false, true} {
		t.Run(strconv.FormatBool(approved), func(t *testing.T) {
			config := `{"submitExternal":false}`
			if approved {
				config = `{"submitExternal":true}`
			}
			body := `if [ "$1" = --dry-run ]; then
 [ "$HIVEMILL_NO_SUBMIT" = 1 ] && [ -z "$HIVEMILL_RELEASE_BUILD" ] || exit 91
else
`
			if approved {
				body += ` [ "$HIVEMILL_RELEASE_BUILD" = 42 ] && [ "$HIVEMILL_NO_SUBMIT" != 1 ] || exit 92`
			} else {
				body += ` [ "$HIVEMILL_NO_SUBMIT" = 1 ] && [ -z "$HIVEMILL_RELEASE_BUILD" ] || exit 93`
			}
			body += "\nfi\n" + releaseOK
			g := newReleaseRig(t, config, body)
			if approved {
				id, _, err := g.s.AddAsk(Ask{Project: "www", Task: g.task, Question: "approve build?", AskedBy: "runner"})
				if err != nil {
					t.Fatal(err)
				}
				if err := g.s.CloseAsk(id, "answered", "release build 42", "owner"); err != nil {
					t.Fatal(err)
				}
			}
			g.start(t)
			g.want(t, "done", releaseDone)
		})
	}
}

func TestReleaseSummaryRejectsTrailingDataAndNonintegerBuild(t *testing.T) {
	for _, out := range []string{`{"ok":true,"build":42} trailing`, `{"ok":true,"build":42}{"ok":true}`} {
		if got := releaseSummary(out); got != nil {
			t.Fatalf("accepted trailing data: %v", got)
		}
	}
	for _, build := range []string{`42.4`, `4.2e1`, `null`, `true`, `"42.0"`, `"-42"`} {
		sum := releaseSummary(`{"ok":true,"build":` + build + `}`)
		if n := releaseBuildNumber(sum["build"]); n != "" {
			t.Fatalf("accepted %s as build %s", build, n)
		}
	}
}

func TestReleaseStopQueuedNeverRunsCommand(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseQueued, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "in_progress", ""); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Stop(g.task); err != nil {
		t.Fatal(err)
	}
	g.want(t, "in_progress", releaseQueued)
	if err := g.r.RunRelease(g.task); err != nil {
		t.Fatal(err)
	}
	g.want(t, "blocked", releaseFailed)
	if len(g.lines(t)) != 0 {
		t.Fatal("stopped queued release executed a command")
	}
}

func TestReleaseStopCancelsOwnedCommand(t *testing.T) {
	dir := t.TempDir()
	pgid := filepath.Join(dir, "pgid")
	done := make(chan int, 1)
	go func() {
		rc, _, _ := runReleaseCmd(time.Minute, dir, os.Environ(), []string{"sh", "-c", "exec sleep 60"}, pgid)
		done <- rc
	}()
	waitFor(t, "release command start", func() bool { _, err := os.Stat(pgid); return err == nil })
	b, err := os.ReadFile(pgid)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	writeT(t, filepath.Join(dir, "stop-requested"), "stop", 0600)
	select {
	case rc := <-done:
		if rc != 143 {
			t.Fatalf("stop rc=%d", rc)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop ignored")
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("release process survived: %v", err)
	}
}

func TestReleaseOutcomeWaitsForRemainingProcesses(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "in_progress", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(g.r.releaseDir(g.task), 0700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command("sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	writeT(t, g.r.releasePgid(g.task), strconv.Itoa(child.Process.Pid), 0600)
	task, err := g.s.Task(g.task)
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []bool{false, true} {
		if err := g.r.recordRelease(task, releaseResult{ok: ok, summary: map[string]any{"build": 42}}); err == nil {
			t.Fatal("finalized outcome while release processes remain")
		}
		g.want(t, "in_progress", releaseRunning)
	}
}

func TestReleasePreservesPreexistingWorktreePath(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	wt := filepath.Join(g.r.Env.Home, "worktrees", "release-"+g.task)
	if err := os.MkdirAll(wt, 0700); err != nil {
		t.Fatal(err)
	}
	writeT(t, filepath.Join(wt, "notes"), "unsaved work", 0600)
	g.start(t)
	g.want(t, "blocked", releaseFailed)
	if len(g.lines(t)) != 0 {
		t.Fatal("release executed despite existing work")
	}
	b, err := os.ReadFile(filepath.Join(wt, "notes"))
	if err != nil || string(b) != "unsaved work" {
		t.Fatalf("lost existing work: %s %v", b, err)
	}
}

func TestReleaseCleanupPreservesReplacementAndFailedRemoval(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	task, err := g.s.Task(g.task)
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "worktree")
	if err := os.Mkdir(wt, 0700); err != nil {
		t.Fatal(err)
	}
	owned, err := os.Lstat(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(wt, wt+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(wt, 0700); err != nil {
		t.Fatal(err)
	}
	writeT(t, filepath.Join(wt, "notes"), "keep", 0600)
	calls := 0
	g.r.Tools.Git = func(string, ...string) (int, string, string) { calls++; return 1, "", "refused" }
	if err := g.r.dropReleaseWorktree(task, wt, owned); err == nil || calls != 0 {
		t.Fatalf("replacement cleanup: %v calls=%d", err, calls)
	}
	owned, err = os.Lstat(wt)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.r.dropReleaseWorktree(task, wt, owned); err == nil || calls != 1 {
		t.Fatalf("failed Git removal hidden: %v calls=%d", err, calls)
	}
	b, err := os.ReadFile(filepath.Join(wt, "notes"))
	if err != nil || string(b) != "keep" {
		t.Fatalf("fallback removed work: %s %v", b, err)
	}
}

func TestReleaseLastTaskChecksGoalWithoutChangingSharedCheckout(t *testing.T) {
	for _, pass := range []bool{false, true} {
		t.Run(strconv.FormatBool(pass), func(t *testing.T) {
			g := newReleaseRig(t, "", releaseOK)
			g.r.Tools.Sh = RealTools(g.r.Env).Sh
			if _, err := g.s.db.Exec(`UPDATE tasks SET status='done' WHERE id<>?`, g.task); err != nil {
				t.Fatal(err)
			}
			proof := `test -z "$(git status --porcelain)" && test -f .hivemill/ios-release.json`
			if !pass {
				proof = "false"
			}
			if _, err := g.s.db.Exec(`UPDATE goals SET success_criteria=? WHERE id='G-001'`, "1. verify release goal - cmd:"+proof+" => exit 0"); err != nil {
				t.Fatal(err)
			}
			task, err := g.s.Task(g.task)
			if err != nil {
				t.Fatal(err)
			}
			before := gitT(t, task.RepoPath, "status", "--porcelain")
			branch := gitT(t, task.RepoPath, "symbolic-ref", "HEAD")
			g.start(t)
			result := g.want(t, "done", releaseDone)
			want := "fail"
			if pass {
				want = "pass"
			}
			if !strings.Contains(result, `"goal_check":"`+want+`"`) {
				t.Fatalf("missing proof result: %s", result)
			}
			if len(g.lines(t)) != 2 {
				t.Fatal("goal verification reran the release")
			}
			if got := gitT(t, task.RepoPath, "status", "--porcelain"); got != before {
				t.Fatalf("shared work changed: %q -> %q", before, got)
			}
			if got := gitT(t, task.RepoPath, "symbolic-ref", "HEAD"); got != branch {
				t.Fatal("shared checkout branch changed")
			}
			leftovers, err := filepath.Glob(filepath.Join(g.r.Env.Home, "worktrees", "release-check-*"))
			if err != nil || len(leftovers) != 0 {
				t.Fatalf("goal worktree leftovers %v %v", leftovers, err)
			}
		})
	}
}

func TestReleaseRetryRequiresExplicitUploadRecovery(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseFailed, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "blocked", "owner"); err != nil {
		t.Fatal(err)
	}
	for _, requeue := range []bool{false, true} {
		out, err := g.r.retryTask(g.task, "try again", requeue)
		if err == nil || !strings.Contains(err.Error(), "existing upload") || out != "" {
			t.Fatalf("misleading release retry: %q %v", out, err)
		}
		g.want(t, "blocked", releaseFailed)
		if len(g.lines(t)) != 0 {
			t.Fatal("retry executed a release")
		}
	}
}

func TestReleaseDoesNotFillCodingQueueOrFinishGoalWhileChecking(t *testing.T) {
	r, store, _ := plannerRunner(t, "owner")
	id, err := store.AddReleaseTask("G-001", "release", "", "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	g := &releaseRig{r: r, s: store, task: id}
	if _, err := g.s.db.Exec(`UPDATE tasks SET status='done' WHERE id<>?`, g.task); err != nil {
		t.Fatal(err)
	}
	if err := g.s.SetCfg("planner_queue_min", "1"); err != nil {
		t.Fatal(err)
	}
	levels, err := g.r.PlannerLevels()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(levels, "queue_low:www=0/1") {
		t.Fatalf("release counted as coding work: %v", levels)
	}
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "done", ""); err != nil {
		t.Fatal(err)
	}
	levels, err = g.r.PlannerLevels()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(levels, "goal_done:G-001") {
		t.Fatalf("goal declared done before release verification ended: %v", levels)
	}
	if err := g.s.SetRelease(g.task, releaseDone, ""); err != nil {
		t.Fatal(err)
	}
	levels, err = g.r.PlannerLevels()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(levels, "goal_done:G-001") {
		t.Fatalf("completed goal never surfaced: %v", levels)
	}
}

func TestReleaseBucketDoesNotRequestCodingOrGoalClosure(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	if err := s.SetGoalStatus("G-001", "done"); err != nil {
		t.Fatal(err)
	}
	goal, err := s.NewGoal("www", "Releases", "release builds", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.AddReleaseTask(goal, "release", "", "done", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRelease(task, releaseDone, ""); err != nil {
		t.Fatal(err)
	}
	levels, err := r.PlannerLevels()
	if err != nil {
		t.Fatal(err)
	}
	for _, level := range levels {
		if strings.HasPrefix(level, "queue_low:") || strings.HasPrefix(level, "goal_done:") {
			t.Fatalf("release bucket created unnecessary planning work: %v", levels)
		}
	}
	if _, err := s.AddTask(goal, "real coding work", "s", "1. works - cmd:true => exit 0", "todo", "[]", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("planner_queue_min", "2"); err != nil {
		t.Fatal(err)
	}
	levels, err = r.PlannerLevels()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(levels, "queue_low:www=1/2") {
		t.Fatalf("mixed goal lost coding planning: %v", levels)
	}
}

func TestReleaseBucketAndTaskAreAtomic(t *testing.T) {
	_, s, _ := plannerRunner(t, "owner")
	reject := func() {
		t.Helper()
		if _, err := s.db.Exec(`CREATE TRIGGER reject_release_task BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT,'test refusal'); END`); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int) {
		t.Helper()
		goals, err := s.Goals("active")
		if err != nil || len(goals) != want {
			t.Fatalf("active goals=%v err=%v want=%d", goals, err, want)
		}
	}
	reject()
	if _, _, err := s.AddReleaseBucketTask("www", "release", "", "todo", "[]", 1); err == nil {
		t.Fatal("refused task succeeded")
	}
	count(1)
	if _, err := s.db.Exec(`DROP TRIGGER reject_release_task`); err != nil {
		t.Fatal(err)
	}
	id, goal, err := s.AddReleaseBucketTask("www", "release", "", "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	count(2)
	task, err := s.Task(id)
	if err != nil || task.Kind != KindRelease || task.Goal != goal {
		t.Fatalf("missing release task: %+v %v", task, err)
	}
	_, second, err := s.AddReleaseBucketTask("www", "second release", "", "draft", "[]", 1)
	if err != nil || second != goal {
		t.Fatalf("did not reuse bucket: %s %v", second, err)
	}
	count(2)
	reject()
	if _, _, err := s.AddReleaseBucketTask("www", "refused release", "", "todo", "[]", 1); err == nil {
		t.Fatal("refused insertion succeeded")
	}
	count(2)
	tasks, err := s.Tasks(goal, "")
	if err != nil || len(tasks) != 2 {
		t.Fatalf("failed insertion changed existing bucket: %v %v", tasks, err)
	}
}

func TestReleaseManualClosureDoesNotClaimUpload(t *testing.T) {
	row := Row{Outcome: "FAIL: previous attempt"}
	row.apply(Event{Event: "release.closed"})
	if row.Outcome != "closed manually" || !terminalEvents["release.closed"] {
		t.Fatalf("closure outcome=%q terminal=%v", row.Outcome, terminalEvents["release.closed"])
	}
}

func TestReleaseNormalExitStopsBackgroundGroup(t *testing.T) {
	dir := t.TempDir()
	childFile := filepath.Join(dir, "child")
	rc, _, stderr := runReleaseCmd(10*time.Second, dir, os.Environ(), []string{"sh", "-c", `sleep 60 & echo $! > child; exit 7`}, filepath.Join(dir, "pgid"))
	if rc != 7 {
		t.Fatalf("lost command exit code: %d %s", rc, stderr)
	}
	b, err := os.ReadFile(childFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	waitFor(t, "release background child exit", func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH || zombie(pid) })
}

func TestReleaseOrphanRecoveryIsVisibleAndDeduplicated(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	if err := g.s.TaskStatus(g.task, "in_progress", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(g.r.releaseDir(g.task), 0700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command("sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill() })
	writeT(t, g.r.releasePgid(g.task), strconv.Itoa(child.Process.Pid), 0600)
	g.r.sweepReleases()
	g.r.sweepReleases()
	q := g.openAsk(t)
	if !strings.HasPrefix(q.Question, releaseRecoveryQuestion) {
		t.Fatalf("missing recovery guidance: %s", q.Question)
	}
	g.want(t, "in_progress", releaseRunning)
	_ = child.Process.Kill()
	_ = child.Wait()
	g.r.sweepReleases()
	g.want(t, "blocked", releaseFailed)
	q = g.openAsk(t)
	if strings.HasPrefix(q.Question, releaseRecoveryQuestion) {
		t.Fatal("stale process-recovery question left open")
	}
}
