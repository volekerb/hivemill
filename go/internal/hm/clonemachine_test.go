package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"factory/go/internal/guard"
)

// fakeRemote is a clone-mode machine that is a directory of this one: the fake ssh runs the command here with that
// directory as $HOME, so the scripts and git are real. stub writes a program into its ~/.local/bin.
type fakeRemote struct {
	t    *testing.T
	home string
	log  []string
	env  []string // the machine's own extra environment
}

func newFakeRemote(t *testing.T, r *Runner) *fakeRemote {
	m := &fakeRemote{t: t, home: t.TempDir()}
	r.SSH = func(machine, stdin string, timeout time.Duration, command string) (int, string, string) {
		if machine != "w1" {
			return 255, "", "no such host"
		}
		m.log = append(m.log, command)
		env := []string{"HOME=" + m.home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=zz", "GIT_AUTHOR_EMAIL=zz@users.noreply.github.com", "GIT_COMMITTER_NAME=zz",
			"GIT_COMMITTER_EMAIL=zz@users.noreply.github.com"}
		return run(timeout, m.home, stdin, append(env, m.env...), "sh", "-c", command)
	}
	return m
}

func (m *fakeRemote) put(rel, text string, mode os.FileMode) string {
	p := filepath.Join(m.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := writeFile(p, text, mode); err != nil {
		m.t.Fatal(err)
	}
	return p
}

func (m *fakeRemote) stub(name, body string) {
	m.put(".local/bin/"+name, "#!/bin/sh\n"+body+"\n", 0o755)
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	argv := append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "user.name=zz",
		"-c", "user.email=zz@users.noreply.github.com"}, args...)
	rc, out, errs := run(time.Minute, "", "", nil, argv...)
	if rc != 0 {
		t.Fatalf("git %v: %s", args, errs)
	}
	return strings.TrimSpace(out)
}

// cloneRunner is a runner with a real origin repository, a project clone of it, and the clone-mode machine w1.
func cloneRunner(t *testing.T) (*Runner, *SQLite, *fakeRemote, *[]string) {
	t.Helper()
	r, s := testRunner(t, "")
	trustFixtureHome(t, r.Env)
	withLocalMem(t, 8000)
	root := t.TempDir()
	origin, seed, repo := filepath.Join(root, "origin.git"), filepath.Join(root, "seed"), filepath.Join(root, "repo")
	mustGit(t, root, "init", "-q", "--bare", "-b", "main", origin)
	mustGit(t, root, "clone", "-q", origin, seed)
	if err := os.WriteFile(filepath.Join(seed, "index.html"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "index.html")
	mustGit(t, seed, "commit", "-qm", "seed")
	mustGit(t, seed, "push", "-q", "origin", "HEAD:main")
	mustGit(t, root, "clone", "-q", origin, repo)

	for _, q := range []string{`UPDATE projects SET repo_path='` + repo + `'`,
		`UPDATE tasks SET status='todo', acceptance='1. marker - cmd:test -f marker.txt => exit 0'`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"projects": "www", "session_machines": "w1", "machine_w1_mode": "clone",
		"machine_mem_floor_mb": "0"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.MkdirAll(filepath.Join(r.Env.UserHome, ".claude"), 0o700)
	_ = writeFile(filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json"),
		`{"five_hour_pct": "1", "seven_day_pct": "1", "updated_at": `+strconv.FormatInt(time.Now().Unix(), 10)+`}`, 0o600)

	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := run(time.Minute, "", "", nil, append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
		return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
	}
	var hc []string
	var pane string
	r.Tools.HCCheck = nil // this fake also serves session preflights
	r.Tools.HC = func(args ...string) (int, string, string) {
		hc = append(hc, strings.Join(args, " "))
		if isClaudeAuth(args) {
			return 0, signedInClaude, ""
		}
		switch args[0] {
		case "run":
			pane = flagValues(args, "--name")[0]
		case "kill":
			pane = ""
		case "read":
			return 0, "Welcome to Claude Code", ""
		case "server":
			return 0, `{"core": {"name": "coord-core"}}`, ""
		case "ls":
			if pane != "" {
				return 0, fmt.Sprintf(`{"machines": [{"name": "w1", "state": "connected"}], "terminals":[{"name":%q,"state":"live","agent":"claude-code","status":"idle"}]}`, pane), ""
			}
			return 0, `{"machines": [{"name": "w1", "state": "connected"}], "terminals": []}`, ""
		}
		return 0, "{}", ""
	}

	m := newFakeRemote(t, r)
	m.stub("hivemill", "exit 0")
	m.put(".config/hivemill/coordinator", "coord-core\nclone\n"+r.Env.Home+"\n", 0o600)
	return r, s, m, &hc
}

func TestCloneMachineWorktree(t *testing.T) {
	r, s, m, hc := cloneRunner(t)
	if err := r.Start("T-0001"); err != nil {
		t.Fatal(err)
	}
	run1, err := s.Run("T-0001")
	if err != nil || run1 == nil {
		t.Fatal(run1, err)
	}
	base := filepath.Join(m.home, "hivemill")
	wt := filepath.Join(base, "worktrees", "G-001-T-0001")
	if run1.Machine != "w1" || run1.Worktree != wt || run1.RemoteHome != m.home ||
		run1.Mirror != filepath.Join(r.Env.Home, "worktrees", "G-001-T-0001") {
		t.Fatalf("run placed as %q in %q (mirror %q)", run1.Machine, run1.Worktree, run1.Mirror)
	}
	if got := mustGit(t, wt, "branch", "--show-current"); got != "factory/t-0001" {
		t.Errorf("branch %q", got)
	}
	alt, err := os.ReadFile(filepath.Join(wt, ".git", "objects", "info", "alternates"))
	if err != nil || !strings.Contains(string(alt), filepath.Join(base, "cache")) {
		t.Errorf("the clone must reference the machine's cache: %q %v", alt, err)
	}
	for _, f := range []string{filepath.Join(wt, ".git", "hooks", "pre-push"), filepath.Join(base, "run", "guard-export.json"),
		filepath.Join(base, "state", "hivemill", "settings", "task.json"),
		filepath.Join(base, "state", "hivemill", "spawn", run1.Agent+".sh")} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("not written on the machine: %v", err)
		}
	}
	settings, _ := os.ReadFile(filepath.Join(base, "state", "hivemill", "settings", "task.json"))
	if !strings.Contains(string(settings), "hivemill-guard") || strings.Contains(string(settings), "roles/hooks/worker-guard") {
		t.Error("the remote settings must run that machine's `hivemill guard`")
	}
	started := ""
	for _, c := range *hc {
		if strings.HasPrefix(c, "run ") {
			started = c
		}
	}
	if !strings.Contains(started, "--cwd "+wt) || !strings.Contains(started, "--on w1") {
		t.Errorf("session start: %q", started)
	}

	// an ended run with unpushed work keeps its worktree; a pushed one loses it
	if err := os.WriteFile(filepath.Join(wt, "marker.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", "marker.txt")
	mustGit(t, wt, "commit", "-qm", "work")
	r.removeRemoteWorktrees() // still active
	run1.State = Failed
	_ = s.PutRun(run1)
	r.removeRemoteWorktrees()
	if _, err := os.Stat(wt); err != nil {
		t.Fatal("a worktree with unpushed work must stay")
	}
	if got, _ := s.Run("T-0001"); !got.RemoteDone || got.RemoteGone {
		t.Error("a kept worktree stays open for the attic")
	}
	mustGit(t, wt, "push", "-q", "origin", "HEAD:factory/t-0001")
	run1.RemoteDone = false
	_ = s.PutRun(run1)
	r.removeRemoteWorktrees()
	if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the pushed worktree must be removed: %v", err)
	}
	if got, _ := s.Run("T-0001"); !got.RemoteDone || !got.RemoteGone {
		t.Error("the run must record the removal")
	}
}

func TestCloneMachineGateReadsRemote(t *testing.T) {
	r, s, _, _ := cloneRunner(t)
	if err := r.Start("T-0001"); err != nil {
		t.Fatal(err)
	}
	run1, _ := s.Run("T-0001")
	wt := run1.Worktree
	// the session's work and its .hivemill files exist on the machine only
	if err := os.WriteFile(filepath.Join(wt, "marker.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", "marker.txt")
	mustGit(t, wt, "commit", "-qm", "work")
	mustGit(t, wt, "push", "-q", "origin", "HEAD:factory/t-0001")
	head := mustGit(t, wt, "rev-parse", "HEAD")
	_ = os.MkdirAll(filepath.Join(wt, ".hivemill"), 0o755)
	_ = writeFile(filepath.Join(wt, ".hivemill", "findings.json"), fmt.Sprintf(`{"head": %q, "findings": [{"severity": "low",
		"file": "marker.txt", "line": 1, "issue": "zz remote finding", "resolution": "fixed: done"}]}`, head), 0o600)
	_ = writeFile(filepath.Join(wt, ".hivemill", "evidence.json"), `{"criteria": [{"id": 1}]}`, 0o600)

	rec := r.Gate(run1)
	if rec.Head != head {
		t.Errorf("gate head %q, want the remote HEAD %q", rec.Head, head)
	}
	if len(rec.Findings) != 1 || rec.Findings[0].Issue != "zz remote finding" {
		t.Errorf("findings not read from the machine: %+v", rec.Findings)
	}
	for _, p := range rec.Problems {
		if strings.HasPrefix(p, "review:") || strings.HasPrefix(p, "pr:") {
			continue
		}
		if strings.Contains(p, "findings.json") || strings.Contains(p, "evidence.json") || strings.HasPrefix(p, "criterion ") ||
			strings.HasPrefix(p, "committed") || strings.HasPrefix(p, "identity") {
			t.Errorf("problem: %s", p)
		}
	}
	// the proof passes only where marker.txt is: in the worktree on the machine
	if len(rec.Reruns) != 1 || rec.Reruns[0].OK == nil || !*rec.Reruns[0].OK {
		t.Errorf("rerun on the machine: %+v (problems %v)", rec.Reruns, rec.Problems)
	}
	if _, err := os.Stat(filepath.Join(run1.Mirror, ".hivemill", "findings.json")); err == nil {
		t.Error("the coordinator's clone must not hold the session's files")
	}
	if got := mustGit(t, run1.Mirror, "rev-parse", "HEAD"); got != head {
		t.Errorf("the mirror is at %q, want %q", got, head)
	}
}

func TestMachineAddRefusesWithoutGuard(t *testing.T) {
	const guardOK = `case "$*" in guard*) grep -q 'push --force' && exit 2; exit 0;; esac; exit 0`
	r, s := testRunner(t, "owner")
	m := newFakeRemote(t, r)
	r.Tools.HC = func(...string) (int, string, string) { return 0, `{"core": {"name": "coord-core"}}`, "" }
	for _, tool := range []string{"claude", "git", "gh", "go", "ssh"} {
		m.stub(tool, "exit 0")
	}
	m.put(".claude.json", "{}", 0o600)
	add := func(body string) error {
		bin := filepath.Join(t.TempDir(), "hivemill")
		if err := writeFile(bin, "#!/bin/sh\n"+body+"\n", 0o755); err != nil {
			t.Fatal(err)
		}
		return r.MachineAdd(MachineOpts{Name: "w1", Binary: bin})
	}
	for name, body := range map[string]string{
		"a guard that allows everything": "exit 0",
		"a guard that does not run":      `case "$1" in guard) exit 1;; esac; exit 0`,
	} {
		err := add(body)
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "guard cannot be installed") {
			t.Errorf("%s: %v", name, err)
		}
		if got := s.Cfg("machine_w1_mode"); got == "clone" {
			t.Fatalf("%s: the machine was recorded", name)
		}
	}
	if err := add(guardOK); err != nil {
		t.Fatalf("a working guard: %v", err)
	}
	if s.Cfg("machine_w1_mode") != "clone" {
		t.Error("the mode is not recorded")
	}
	// the database marker is a directory: it is not a database, and a second add goes through
	if err := add(guardOK); err != nil {
		t.Fatalf("add again: %v", err)
	}
	coord, _ := os.ReadFile(filepath.Join(m.home, ".config", "hivemill", "coordinator"))
	if string(coord) != "coord-core\nclone\n"+r.Env.Home+"\n" {
		t.Errorf("coordinator file %q", coord)
	}
	for _, f := range []string{"hivemill/state/hivemill/settings/task.json", "hivemill/state/hivemill/settings/task-judge.json",
		"hivemill/run/guard-export.json", ".local/bin/hivemill"} {
		if _, err := os.Stat(filepath.Join(m.home, f)); err != nil {
			t.Error(err)
		}
	}

	// a real factory database on the machine is never touched, and a missing tool refuses
	_ = s.SetCfg("machine_w1_mode", "shared")
	if err := os.Remove(filepath.Join(m.home, "hivemill", "db", "factory.db")); err != nil {
		t.Fatal(err)
	}
	m.put("hivemill/db/factory.db", "data", 0o600)
	installed := m.put(".local/bin/hivemill", "its own", 0o755)
	if err := add(guardOK); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "own factory database") {
		t.Errorf("own database: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(m.home, "hivemill", "db", "factory.db")); string(b) != "data" {
		t.Error("the database was changed")
	}
	if b, _ := os.ReadFile(installed); string(b) != "its own" {
		t.Error("the binary of a refused machine was replaced")
	}
	if err := os.Remove(filepath.Join(m.home, ".local", "bin", "gh")); err != nil {
		t.Fatal(err)
	}
	m.stub("gh", "exit 1")
	if err := add(guardOK); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "gh is not logged in") {
		t.Errorf("gh: %v", err)
	}
}

func TestCloneMachineProofEnv(t *testing.T) {
	r, s, m, _ := cloneRunner(t)
	if err := r.Start("T-0001"); err != nil {
		t.Fatal(err)
	}
	run1, _ := s.Run("T-0001")
	m.env = []string{"CLAUDECODE=1", "CLAUDE_CODE_OAUTH_TOKEN=zz", "GH_TOKEN=zz", "GITHUB_TOKEN=zz", "ZZ_KEPT=1"}
	// the proof sees none of the machine's tokens or Claude variables, and the rest of its environment
	got := r.RerunProofs(run1, []Criterion{{ID: 1, Kind: "cmd", Expect: "exit 0",
		Proof: `test "$ZZ_KEPT" = 1 && ! env | grep -E '^(CLAUDE|GH_TOKEN=|GITHUB_TOKEN=)'`}}, t.TempDir())
	if len(got) != 1 || got[0].OK == nil || !*got[0].OK {
		t.Errorf("a proof on the machine sees its Claude or GitHub variables: %+v", got)
	}
}

// startedClone is a started run with one pushed commit in its worktree on w1.
func startedClone(t *testing.T) (*Runner, *SQLite, *fakeRemote, *Run) {
	t.Helper()
	r, s, m, _ := cloneRunner(t)
	if err := r.Start("T-0001"); err != nil {
		t.Fatal(err)
	}
	x, _ := s.Run("T-0001")
	if err := os.WriteFile(filepath.Join(x.Worktree, "marker.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, x.Worktree, "add", "marker.txt")
	mustGit(t, x.Worktree, "commit", "-qm", "work")
	mustGit(t, x.Worktree, "push", "-q", "origin", "HEAD:factory/t-0001")
	return r, s, m, x
}

func TestCloneMachineLostConnectionIsNoVerdict(t *testing.T) {
	r, _, _, x := startedClone(t)
	ssh := r.SSH
	r.SSH = func(machine, stdin string, timeout time.Duration, command string) (int, string, string) {
		if strings.Contains(command, "status") {
			return 255, "", "connection lost"
		}
		return ssh(machine, stdin, timeout, command)
	}
	rec := r.Gate(x)
	if !rec.Undecided || len(rec.Problems) != 1 || !strings.Contains(rec.Problems[0], "not decided") {
		t.Errorf("undecided=%v problems %v", rec.Undecided, rec.Problems)
	}
	r.SSH = func(string, string, time.Duration, string) (int, string, string) { return 255, "", "connection lost" }
	if r.worktreeLost(x) {
		t.Error("an unreachable machine has not lost the worktree")
	}
	if _, err := r.Packet(x); err == nil {
		t.Error("no judge packet without the diff")
	}
}

func TestCloneMachineReusedWorktreeFollowsBranch(t *testing.T) {
	r, s, _, x := startedClone(t)
	old := mustGit(t, x.Worktree, "rev-parse", "HEAD")
	other := filepath.Join(t.TempDir(), "other")
	mustGit(t, x.Mirror, "fetch", "-q", "origin")
	mustGit(t, filepath.Dir(other), "clone", "-q", "-b", "factory/t-0001", mustGit(t, x.Mirror, "remote", "get-url", "origin"), other)
	mustGit(t, other, "commit", "-q", "--allow-empty", "-m", "refresh")
	mustGit(t, other, "push", "-q", "origin", "HEAD:factory/t-0001")
	head := mustGit(t, other, "rev-parse", "HEAD")

	task, _ := s.Task("T-0001")
	if _, err := r.remoteWorktree("w1", x.RemoteHome, task, x.Branch); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, x.Worktree, "rev-parse", "HEAD"); got != head {
		t.Errorf("reused worktree at %s, want the pushed head %s", got, head)
	}

	if !r.worktreeLost(x) {
		if err := os.RemoveAll(x.Worktree); err != nil {
			t.Fatal(err)
		}
	}
	if !r.worktreeLost(x) {
		t.Error("a missing worktree must be seen")
	}
	if _, err := r.remoteWorktree("w1", x.RemoteHome, task, x.Branch); err != nil {
		t.Fatal(err)
	}

	// a merged run whose worktree stayed behind the merged head holds nothing unmerged
	mustGit(t, x.Worktree, "reset", "-q", "--hard", old)
	mustGit(t, other, "push", "-q", "origin", ":factory/t-0001")
	x.State, x.Head = Merged, head
	_ = s.PutRun(x)
	r.removeRemoteWorktrees()
	if _, err := os.Stat(x.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the merged worktree must be removed: %v", err)
	}
}

func TestCloneMachineTranscriptsReachCoordinator(t *testing.T) {
	r, _, m, x := startedClone(t)
	names := []string{".claude/projects/-wt/sid-1.jsonl", ".claude/projects/-wt/sid-1/subagents/a.jsonl",
		".claude/projects/-wt/sid-1/subagents/workflows/w/b.jsonl"}
	for _, n := range names {
		m.put(n, "one\n", 0o600)
	}
	m.put(".claude/projects/-wt/other.jsonl", "not ours\n", 0o600)
	r.syncTranscripts(x, []string{"sid-1", "x; touch pwned"})
	for _, n := range names {
		if b, err := os.ReadFile(filepath.Join(r.Env.UserHome, n)); err != nil || string(b) != "one\n" {
			t.Errorf("%s: %q %v", n, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.Env.UserHome, ".claude/projects/-wt/other.jsonl")); err == nil {
		t.Error("another session's transcript was copied")
	}
	if _, err := os.Stat(filepath.Join(m.home, "pwned")); err == nil {
		t.Error("a session id reached the shell")
	}
	m.put(names[0], "one\ntwo\n", 0o600)
	r.syncTranscripts(x, []string{"sid-1"})
	if b, _ := os.ReadFile(filepath.Join(r.Env.UserHome, names[0])); string(b) != "one\ntwo\n" {
		t.Errorf("a grown transcript is copied again: %q", b)
	}
}

func TestCloneMachineJudgeStartIsRetried(t *testing.T) {
	r, _, _, x := startedClone(t)
	x.State, x.Head = Gated, mustGit(t, x.Worktree, "rev-parse", "HEAD")
	r.SSH = func(string, string, time.Duration, string) (int, string, string) { return 255, "", "connection lost" }
	r.startJudge(x)
	if x.State != Gated || len(x.Judges) != 0 || x.judgeStartFails() != 1 {
		t.Errorf("state %s judges %v fails %d", x.State, x.Judges, x.judgeStartFails())
	}
}

func TestCloneMachineActiveRunOverBudgetStops(t *testing.T) {
	r, s, m, _ := startedClone(t)
	sess, err := s.Sessions("T-0001")
	if err != nil || len(sess) == 0 {
		t.Fatal(sess, err)
	}
	if err := s.SetCfg("task_budget_usd", "1"); err != nil {
		t.Fatal(err)
	}
	// the transcript is on the machine only, as while the session is still running
	m.put(".claude/projects/-wt/"+sess[0].SID+".jsonl", `{"type":"assistant","timestamp":"2026-11-27T10:00:00Z","requestId":"r1",`+
		`"message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"output_tokens":1000000}}}`+"\n", 0o600)
	if _, err := r.Advance("T-0001", nil, false); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Run("T-0001")
	if got.State != Failed || !strings.Contains(got.FailReason, "budget") {
		t.Errorf("state %s reason %q, want FAIL over budget", got.State, got.FailReason)
	}
}

func TestCloneMachineGuardFailsClosed(t *testing.T) {
	_, _, m, _ := startedClone(t)
	base := filepath.Join(m.home, "hivemill")
	// without a file at the DB path the guard never reads the export, and a missing one passes
	if st, err := os.Stat(filepath.Join(base, "db", "factory.db")); err != nil || !st.IsDir() {
		t.Fatalf("no database marker on the machine: %v", err)
	}
	if err := os.Remove(filepath.Join(base, "run", "guard-export.json")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_HOME", base)
	var out, errs strings.Builder
	rc := guard.HookMain([]string{"--role", "coder"},
		strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"git push origin HEAD:factory/t-0001"}}`), &out, &errs)
	if rc != 2 || !strings.Contains(errs.String(), "export") {
		t.Errorf("exit %d: %s", rc, errs.String())
	}
}
