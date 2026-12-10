package hm

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"factory/go/internal/kit/clean/fsx"
)

type cleanFix struct {
	r                           *Runner
	s                           *SQLite
	wt, repo, origin, head      string
	transcript, otherTranscript string
}

func zzGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=zz-test", "-c", "user.email=zz@example.invalid",
		"-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func zzWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newCleanFix is a done task (2 days ago) with a task clone as the runner makes it, its branch pushed to origin. Git
// and the process scan are real; unreadable processes of the test host are dropped from the scan.
func newCleanFix(t *testing.T) *cleanFix {
	t.Helper()
	r, s := testRunner(t, "")
	f := &cleanFix{r: r, s: s}
	base := t.TempDir()
	f.origin, f.repo = filepath.Join(base, "origin.git"), filepath.Join(base, "repo")
	zzGit(t, base, "init", "-q", "--bare", f.origin)
	zzGit(t, base, "clone", "-q", f.origin, f.repo)
	zzGit(t, f.repo, "checkout", "-q", "-B", "main")
	zzWrite(t, filepath.Join(f.repo, "a.txt"), "a\n")
	zzGit(t, f.repo, "add", "a.txt")
	zzGit(t, f.repo, "commit", "-q", "-m", "a")
	zzGit(t, f.repo, "push", "-q", "origin", "main")
	f.wt = filepath.Join(r.Env.Home, "worktrees", "G-001-T-0001")
	zzGit(t, base, "clone", "-q", "--shared", f.repo, f.wt)
	zzGit(t, f.wt, "remote", "set-url", "origin", f.origin)
	zzGit(t, f.wt, "fetch", "-q", "origin")
	zzGit(t, f.wt, "checkout", "-q", "-B", "factory/t-0001")
	zzWrite(t, filepath.Join(f.wt, "b.txt"), strings.Repeat("b", 2<<20))
	zzGit(t, f.wt, "add", "b.txt")
	zzGit(t, f.wt, "commit", "-q", "-m", "b")
	zzGit(t, f.wt, "push", "-q", "origin", "factory/t-0001")
	f.head = zzGit(t, f.wt, "rev-parse", "HEAD")
	f.exec(t, `UPDATE projects SET repo_path=?`, f.repo)
	f.exec(t, `UPDATE tasks SET status='done', branch='factory/t-0001', updated=?`,
		time.Now().Add(-48*time.Hour).Format("2006-01-02T15:04:05-07:00"))

	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		if err := cmd.Run(); err != nil {
			return 1, out.String(), errs.String()
		}
		return 0, out.String(), ""
	}
	sh := RealTools(r.Env).Sh
	r.Tools.Sh = func(dir string, timeout time.Duration, env []string, argv ...string) (int, string) {
		rc, out := sh(dir, timeout, env, argv...)
		var keep []string
		for _, line := range strings.Split(out, "\n") {
			if !strings.HasPrefix(line, "unread ") {
				keep = append(keep, line)
			}
		}
		return rc, strings.Join(keep, "\n")
	}
	r.DiskFree = func(string) (uint64, uint64, error) { return 1000 << 30, 900 << 30, nil } // the disk is 10% used, no pressure
	// a pressure alert only goes to the alert log
	if err := s.SetCfg("alert_cmd", "true"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *cleanFix) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *cleanFix) clean(t *testing.T, dry bool) *CleanReport {
	t.Helper()
	rep, err := f.r.Clean(context.Background(), dry, time.Now())
	if err != nil || len(rep.Errors) > 0 {
		t.Fatalf("clean: %v %v", err, rep)
	}
	return rep
}

func (f *cleanFix) events(t *testing.T, kind string) (out []Event) {
	t.Helper()
	all, err := f.r.Log.Read()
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

func (f *cleanFix) wantKept(t *testing.T, reason string) {
	t.Helper()
	rep := f.clean(t, false)
	if _, err := os.Stat(filepath.Join(f.wt, "a.txt")); err != nil {
		t.Fatalf("worktree removed: %v", err)
	}
	if len(rep.Kept) != 1 || !strings.Contains(rep.Kept[0].Reason, reason) {
		t.Fatalf("kept = %+v, want reason %q", rep.Kept, reason)
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestCleanRemovesFinishedWorktree(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	// squash-merged: the branch is gone on origin, the merged run records its head; the checkout has the local branch
	zzGit(t, f.repo, "fetch", "-q", f.wt, "factory/t-0001:factory/t-0001")
	zzGit(t, f.wt, "push", "-q", "origin", "--delete", "factory/t-0001")
	if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Merged, Head: f.head, Worktree: f.wt}); err != nil {
		t.Fatal(err)
	}
	rep := f.clean(t, false)
	if exists(f.wt) {
		t.Fatalf("worktree still there: %+v", rep.Kept)
	}
	if rep.MB(cleanWorktrees) < 2 {
		t.Errorf("MB freed = %d", rep.MB(cleanWorktrees))
	}
	if got := zzGit(t, f.repo, "branch", "--list", "factory/t-0001"); got != "" {
		t.Errorf("local branch of a merged PR stays: %q", got)
	}
	done := f.events(t, "clean.done")
	if len(done) != 1 || done[0].Data["worktrees"] != float64(1) || done[0].Data["worktrees_mb"].(float64) < 2 {
		t.Errorf("clean.done = %+v", done)
	}
}

func TestCleanRemovesLinkedWorktree(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	if err := os.RemoveAll(f.wt); err != nil {
		t.Fatal(err)
	}
	zzGit(t, f.repo, "worktree", "add", "-q", "--detach", f.wt, "main")
	f.clean(t, false)
	if exists(f.wt) || strings.Contains(zzGit(t, f.repo, "worktree", "list"), "G-001-T-0001") {
		t.Fatal("linked worktree not removed and pruned")
	}
}

func TestCleanKeepsDirtyWorktree(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	zzWrite(t, filepath.Join(f.wt, "new.txt"), "work\n")
	f.wantKept(t, "uncommitted changes")
	f.wantKept(t, "uncommitted changes")
	if got := f.events(t, "clean.kept"); len(got) != 1 || got[0].Data["reason"] != "uncommitted changes" {
		t.Errorf("clean.kept once per reason, got %+v", got)
	}
}

func TestCleanKeepsUnsavedCommits(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "local only")
	f.wantKept(t, "not on origin")
	zzGit(t, f.wt, "reset", "-q", "--hard", f.head)
	zzGit(t, f.wt, "checkout", "-q", "-b", "side")
	zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "side")
	zzGit(t, f.wt, "checkout", "-q", "factory/t-0001")
	f.wantKept(t, "branch side")
	zzGit(t, f.wt, "branch", "-q", "-D", "side")
	zzWrite(t, filepath.Join(f.wt, "a.txt"), "changed\n")
	zzGit(t, f.wt, "stash", "-q")
	f.wantKept(t, "stash")
}

func TestCleanClosedPRRemoves(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	zzGit(t, f.wt, "push", "-q", "origin", "--delete", "factory/t-0001")
	f.exec(t, `UPDATE tasks SET status='cancelled', pr_url='https://github.com/zz-test/www/pull/1'`)
	f.wantKept(t, "not on origin") // the PR state cannot be read: keep
	f.r.Tools.GH = func(string, ...string) (int, string, string) {
		return 0, `{"state": "CLOSED", "headRefOid": "` + f.head + `"}`, ""
	}
	zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "after the PR was closed")
	f.wantKept(t, "not on origin")
	zzGit(t, f.wt, "reset", "-q", "--hard", f.head)
	f.clean(t, false)
	if exists(f.wt) {
		t.Fatal("worktree of a closed PR stays")
	}
}

func TestCleanKeepsLiveCwd(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	sub := filepath.Join(f.wt, ".hivemill")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	zzWrite(t, filepath.Join(f.wt, ".git", "info", "exclude"), "/.hivemill/\n")
	cmd := exec.Command("sleep", "60")
	cmd.Dir = sub
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	f.wantKept(t, "has its cwd inside")
}

func TestCleanKeepsWhenAProcessCannotBeChecked(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	for out, want := range map[string]string{
		"unread zz-editor\ndone": "cannot read the cwd of process zz-editor",
		"cwd /\n":                "cannot check the processes", // cut short
	} {
		f.r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { return 0, out }
		f.wantKept(t, want)
	}
	// a session machine sharing the home is scanned too
	f.r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { return 0, "unread sshd-session\ndone" }
	if err := f.s.SetCfg("session_machines", "zz-worker,local"); err != nil {
		t.Fatal(err)
	}
	f.r.Tools.HC = func(...string) (int, string, string) { return 1, "", "down" }
	f.wantKept(t, "cannot check the processes on zz-worker")
}

func TestCleanKeepsRecent(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.exec(t, `UPDATE tasks SET updated=?`, time.Now().Add(-time.Hour).Format("2006-01-02T15:04:05-07:00"))
	f.wantKept(t, "less than 24 hours ago")
	f.exec(t, `UPDATE tasks SET status='in_progress', updated='2020-01-01T00:00:00+00:00'`)
	f.wantKept(t, "task is in_progress")
	f.exec(t, `UPDATE tasks SET status='done'`)
	if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Working}); err != nil {
		t.Fatal(err)
	}
	f.wantKept(t, "a run of the task is working")
}

// project is the Claude project directory of the fixture worktree, plus suffix.
func (f *cleanFix) project(suffix string) string {
	return filepath.Join(f.r.Env.UserHome, ".claude", "projects", projectChar.ReplaceAllString(f.wt, "-")+suffix)
}

// oldTranscripts adds the transcripts of a run that ended 40 days ago.
func (f *cleanFix) oldTranscripts(t *testing.T) {
	t.Helper()
	old := time.Now().Add(-40 * 24 * time.Hour)
	f.transcript = filepath.Join(f.project(""), "s1", "subagents", "agent-a.jsonl")
	f.otherTranscript = filepath.Join(f.project("1"), "s2.jsonl") // another task
	// the same goal and task of another factory home
	otherHome := filepath.Join(f.r.Env.UserHome, ".claude", "projects", "-zz-factory-worktrees-G-001-T-0001", "s3.jsonl")
	zzWrite(t, otherHome, "{}\n")
	if err := os.Chtimes(otherHome, old, old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !exists(otherHome) {
			t.Error("a transcript of another factory home was gzipped")
		}
	})
	for _, p := range []string{f.transcript, f.otherTranscript} {
		zzWrite(t, p, strings.Repeat(`{"type":"user"}`+"\n", 1000))
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Failed, Ended: old.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
}

func TestCleanDryRunListsOnly(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	// Cleanup reports canonical worktree paths (macOS temp roots can be aliases).
	canonical, err := filepath.EvalSymlinks(f.wt)
	if err != nil {
		t.Fatal(err)
	}
	f.oldTranscripts(t)
	cache := filepath.Join(f.r.Env.UserHome, ".cache", "go-build")
	zzWrite(t, filepath.Join(cache, "trim.txt"), "0")
	old := time.Now().Add(-8 * 24 * time.Hour)
	for _, p := range []string{filepath.Join(cache, "trim.txt"), cache} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	f.r.DiskFree = func(string) (uint64, uint64, error) { return 100, 5, nil }
	rep := f.clean(t, true)
	var out bytes.Buffer
	rep.Print(&out)
	for _, want := range []string{"would remove worktrees " + canonical, "would remove gocache " + cache,
		"would gzip transcripts " + f.transcript, "MB to free: worktrees "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if !exists(f.wt) || !exists(f.transcript) || exists(f.transcript+".gz") || !exists(filepath.Join(cache, "trim.txt")) {
		t.Error("a dry run changed files")
	}
	if all, _ := f.r.Log.Read(); len(all) != 0 || f.s.Meta("cleaned") != "" {
		t.Errorf("a dry run recorded something: %+v", all)
	}
}

func TestCleanReportsDiskPerMachine(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	if err := f.s.SetCfg("session_machines", "zz-worker,zz-gone,local"); err != nil {
		t.Fatal(err)
	}
	f.r.Tools.HC = func(args ...string) (int, string, string) {
		if len(args) > 2 && args[0] == "exec" && args[2] == "zz-worker" {
			return 0, "disk=/dev/x 1000 870 130 87% /\n---mem\n", ""
		}
		return 1, "", "down"
	}
	f.r.DiskFree = func(string) (uint64, uint64, error) { return 100, 58, nil }
	me := f.r.Machine()
	want := []MachineDisk{{me, 42}, {"zz-worker", 87}, {"zz-gone", -1}}

	var out bytes.Buffer
	f.clean(t, true).Print(&out)
	for _, line := range []string{"disk used on " + me + ": 42%", "disk used on zz-worker: 87%", "disk used on zz-gone: unknown"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out.String())
		}
	}

	f.clean(t, false)
	done := f.events(t, "clean.done")
	if len(done) != 1 {
		t.Fatalf("clean.done events: %+v", done)
	}
	got, err := json.Marshal(done[0].Data["disks"])
	if err != nil {
		t.Fatal(err)
	}
	var disks []MachineDisk
	if err := json.Unmarshal(got, &disks); err != nil || !slices.Equal(disks, want) {
		t.Errorf("clean.done disks = %s (%v), want %+v", got, err, want)
	}
}

func TestCleanTrimsIdleGoCachesOnAFullDisk(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	home := f.r.Env.UserHome
	idle, busy := filepath.Join(home, ".cache", "go", "build"), filepath.Join(home, ".cache", "go", "worker-build")
	old := time.Now().Add(-8 * 24 * time.Hour)
	for _, d := range []string{idle, busy} {
		zzWrite(t, filepath.Join(d, "trim.txt"), "0")
	}
	for _, p := range []string{filepath.Join(idle, "trim.txt"), idle} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	var cleaned []string
	f.r.Tools.Sh = func(_ string, _ time.Duration, env []string, argv ...string) (int, string) {
		if len(argv) == 3 && argv[1] == "clean" && argv[2] == "-cache" {
			cleaned = append(cleaned, env[len(env)-1])
		}
		return 0, "done"
	}
	f.clean(t, false)
	if len(cleaned) != 0 {
		t.Fatalf("trimmed a disk below the threshold: %v", cleaned)
	}
	f.r.DiskFree = func(string) (uint64, uint64, error) { return 100, 15, nil }
	f.clean(t, false)
	if len(cleaned) != 1 || cleaned[0] != "GOCACHE="+idle {
		t.Fatalf("go clean ran for %v, want only %s", cleaned, idle)
	}
}

func TestTranscriptGzipReadable(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.oldTranscripts(t)
	want, err := os.ReadFile(f.transcript)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(f.transcript)
	rep := f.clean(t, false)
	if exists(f.transcript) || !exists(f.otherTranscript) {
		t.Fatalf("wrong files gzipped: %+v", rep.Removed)
	}
	after, err := os.Stat(f.transcript + ".gz")
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("archive: %v, mtime must be kept", err)
	}
	in, err := os.Open(f.transcript + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	zr, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(zr); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("content differs: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(f.transcript)); len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}

func TestCleanGzippedTranscriptStillPriced(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.oldTranscripts(t)
	main := filepath.Join(f.project(""), "s1.jsonl")
	zzWrite(t, main, `{"type":"assistant","timestamp":"2026-01-02T03:04:05Z","requestId":"r1","message":{"id":"m1",`+
		`"model":"claude-sonnet-5-5","usage":{"input_tokens":1000,"output_tokens":1000}}}`+"\n")
	old := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(main, old, old); err != nil {
		t.Fatal(err)
	}
	want := SessionCosts(f.r.Env.UserHome, []string{"s1"})["s1"]
	if want <= 0 {
		t.Fatalf("the plain transcript has no cost: %v", want)
	}
	f.clean(t, false)
	if exists(main) || !exists(main+".gz") {
		t.Fatal("the main transcript was not gzipped")
	}
	if got := SessionCosts(f.r.Env.UserHome, []string{"s1"})["s1"]; got != want {
		t.Errorf("cost after gzip %v, want %v", got, want)
	}
}

func TestCleanDue(t *testing.T) {
	t.Parallel()
	r, s := testRunner(t, "")
	now := time.Now()
	if !r.CleanDue(now) {
		t.Error("never cleaned: due")
	}
	_ = s.SetMeta("cleaned", "100")
	if r.CleanDue(time.Unix(100+3599, 0)) || !r.CleanDue(time.Unix(100+3600, 0)) {
		t.Error("default is every 60 minutes")
	}
	_ = s.SetCfg("clean_every_min", "off")
	if r.CleanDue(now) {
		t.Error("off")
	}
}

func TestCleanKeepsABranchDeletedOnOrigin(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	zzGit(t, f.wt, "checkout", "-q", "-b", "side")
	zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "side")
	zzGit(t, f.wt, "push", "-q", "origin", "side")
	zzGit(t, f.wt, "checkout", "-q", "factory/t-0001")
	zzGit(t, f.origin, "branch", "-q", "-D", "side") // the remote-tracking ref stays in the clone
	f.wantKept(t, "branch side")
}

func TestCleanRemovesReadOnlyDirectories(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	zzWrite(t, filepath.Join(f.wt, ".git", "info", "exclude"), "/cache/\n")
	dir := filepath.Join(f.wt, "cache", "mod")
	zzWrite(t, filepath.Join(dir, "x.go"), "x\n")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	f.clean(t, false)
	if exists(f.wt) {
		t.Fatal("worktree with a read-only directory stays")
	}
}

func TestCleanFinishesAnInterruptedGzip(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.oldTranscripts(t)
	plain, err := os.ReadFile(f.transcript)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(f.transcript)
	if err != nil {
		t.Fatal(err)
	}
	f.clean(t, false)
	zzWrite(t, f.transcript, string(plain)) // cut short before the plain file was removed
	if err := os.Chtimes(f.transcript, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	f.clean(t, false)
	if exists(f.transcript) || !exists(f.transcript+".gz") {
		t.Fatal("the plain copy of an archive stays")
	}
	zzWrite(t, f.transcript, "other\n")
	if err := os.Chtimes(f.transcript, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	f.clean(t, false)
	if !exists(f.transcript) {
		t.Fatal("a transcript that differs from the archive was removed")
	}
}

// The daemon's clean goroutine waits on a context; a take-over must end it too, or the old daemon never exits.
func TestDaemonTakenOverStopsClean(t *testing.T) {
	r, s := testRunner(t, "")
	_ = s.SetCfg("pass_interval_s", "1")
	_ = s.SetCfg("clean_every_min", "off")
	done := make(chan error, 1)
	go func() { done <- r.Daemon(context.Background()) }()
	end := time.After(20 * time.Second)
	for {
		if h := lockHost(r); h != "" { // the daemon is up: another host takes the home
			writeForeignLock(t, r, 0)
		}
		select {
		case err := <-done:
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("taken-over daemon: %v", err)
			}
			return
		case <-end:
			t.Fatal("the taken-over daemon never returned")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// staleNow is the fixed clock of the stale-rule tests.
// It lies before the real time, so the attic entries the clean writes are not expired by it.
var staleNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// idle sets the task to status, last changed idle ago on staleNow, and every file of the worktree to the same age.
func (f *cleanFix) idle(t *testing.T, status string, idle time.Duration) {
	t.Helper()
	at := staleNow.Add(-idle)
	f.exec(t, `UPDATE tasks SET status=?, updated=?`, status, at.Format("2006-01-02T15:04:05-07:00"))
	f.touch(t, at)
}

func (f *cleanFix) touch(t *testing.T, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(f.wt, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *cleanFix) cleanAt(t *testing.T) *CleanReport {
	t.Helper()
	rep, err := f.r.Clean(context.Background(), false, staleNow)
	if err != nil || len(rep.Errors) > 0 {
		t.Fatalf("clean: %v %v", err, rep)
	}
	return rep
}

func (f *cleanFix) keptAt(t *testing.T, reason string) {
	t.Helper()
	rep := f.cleanAt(t)
	if !exists(filepath.Join(f.wt, "a.txt")) {
		t.Fatalf("worktree removed, want kept for %q: %+v", reason, rep.Removed)
	}
	if len(rep.Kept) != 1 || !strings.Contains(rep.Kept[0].Reason, reason) {
		t.Fatalf("kept = %+v, want reason %q", rep.Kept, reason)
	}
}

// attic lists the attic entries of the fixture's task.
func (f *cleanFix) attic(t *testing.T) []string {
	t.Helper()
	got, err := filepath.Glob(filepath.Join(f.r.atticDir(), "T-0001*"))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestCleanStaleOpenTaskWorktree(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"blocked", "in_review", "todo"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			f := newCleanFix(t)
			zzGit(t, f.repo, "fetch", "-q", f.wt, "factory/t-0001:factory/t-0001")
			f.idle(t, status, 10*24*time.Hour)
			rep := f.cleanAt(t)
			if exists(f.wt) {
				t.Fatalf("stale worktree still there: %+v", rep.Kept)
			}
			if len(rep.Removed) != 1 || rep.Removed[0].Kind != cleanAttic ||
				!strings.Contains(rep.Removed[0].Reason, "stale: task "+status+" idle 10 days (clean_stale_days 7)") {
				t.Fatalf("removed = %+v", rep.Removed)
			}
			if zzGit(t, f.repo, "rev-parse", "factory/t-0001") != f.head {
				t.Error("the branch of a stale task must stay")
			}
			if got := f.attic(t); len(got) != 1 || !strings.HasSuffix(got[0], "T-0001.bundle") {
				t.Errorf("attic = %v, want the bundle of the branch commits", got)
			}
		})
	}
	t.Run("idle less than clean_stale_days", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "blocked", 3*24*time.Hour)
		f.keptAt(t, "task is blocked, idle 3 days (clean_stale_days 7)")
	})
	t.Run("a file changed recently", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "in_review", 10*24*time.Hour)
		at := staleNow.Add(-24 * time.Hour)
		if err := os.Chtimes(filepath.Join(f.wt, "a.txt"), at, at); err != nil {
			t.Fatal(err)
		}
		f.keptAt(t, "task is in_review, idle 1 days")
	})
	t.Run("a recent run event", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "blocked", 10*24*time.Hour)
		ended := staleNow.Add(-2 * 24 * time.Hour).Format(time.RFC3339)
		if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Cancelled, Ended: ended}); err != nil {
			t.Fatal(err)
		}
		f.keptAt(t, "task is blocked")
	})
	t.Run("reserved", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "todo", 10*24*time.Hour)
		if err := f.r.Reserve("T-0001", "finished by hand"); err != nil {
			t.Fatal(err)
		}
		f.keptAt(t, "reserved for an outside owner")
	})
	for _, state := range []string{Working, Held} {
		t.Run("run "+state, func(t *testing.T) {
			t.Parallel()
			f := newCleanFix(t)
			f.idle(t, "in_review", 10*24*time.Hour)
			old := staleNow.Add(-10 * 24 * time.Hour).Format(time.RFC3339)
			if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: state, Dispatched: old}); err != nil {
				t.Fatal(err)
			}
			f.keptAt(t, "task is in_review")
		})
	}
	t.Run("off", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		if err := f.s.SetCfg("clean_stale_days", "off"); err != nil {
			t.Fatal(err)
		}
		f.idle(t, "blocked", 100*24*time.Hour)
		f.keptAt(t, "task is blocked")
	})
}

func TestCleanStaleKeepsUnpushedWork(t *testing.T) {
	t.Parallel()
	restore := func(t *testing.T, f *cleanFix, bundle string) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "restore")
		zzGit(t, f.repo, "clone", "-q", f.origin, dir)
		zzGit(t, dir, "fetch", "-q", bundle, "factory/t-0001:restored")
		return dir
	}
	t.Run("commit not on origin", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		zzWrite(t, filepath.Join(f.wt, "c.txt"), "local\n")
		zzGit(t, f.wt, "add", "c.txt")
		zzGit(t, f.wt, "commit", "-q", "-m", "local only")
		local := zzGit(t, f.wt, "rev-parse", "HEAD")
		f.idle(t, "blocked", 10*24*time.Hour)
		rep := f.cleanAt(t)
		if exists(f.wt) || len(rep.Removed) != 1 || !strings.Contains(rep.Removed[0].Reason, "not on origin") {
			t.Fatalf("removed = %+v, kept = %+v", rep.Removed, rep.Kept)
		}
		dir := restore(t, f, filepath.Join(f.r.atticDir(), "T-0001.bundle"))
		if got := zzGit(t, dir, "rev-parse", "restored"); got != local {
			t.Fatalf("bundle head = %s, want %s", got, local)
		}
	})
	t.Run("uncommitted changes", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		zzWrite(t, filepath.Join(f.wt, "a.txt"), "changed\n")
		zzWrite(t, filepath.Join(f.wt, "new.txt"), "untracked\n")
		f.idle(t, "todo", 10*24*time.Hour)
		rep := f.cleanAt(t)
		if exists(f.wt) || len(rep.Removed) != 1 || !strings.Contains(rep.Removed[0].Reason, "uncommitted changes") {
			t.Fatalf("removed = %+v, kept = %+v", rep.Removed, rep.Kept)
		}
		patch, err := os.ReadFile(filepath.Join(f.r.atticDir(), "T-0001.patch"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(patch), "+changed") || !strings.Contains(string(patch), "+untracked") {
			t.Fatalf("patch misses the work:\n%s", patch)
		}
		dir := restore(t, f, filepath.Join(f.r.atticDir(), "T-0001.bundle"))
		zzGit(t, dir, "checkout", "-q", "restored")
		zzGit(t, dir, "apply", filepath.Join(f.r.atticDir(), "T-0001.patch"))
		if b, _ := os.ReadFile(filepath.Join(dir, "new.txt")); string(b) != "untracked\n" {
			t.Fatalf("restored new.txt = %q", b)
		}
	})
	t.Run("attic fails keeps it", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		zzWrite(t, filepath.Join(f.wt, "a.txt"), "changed\n")
		f.idle(t, "blocked", 10*24*time.Hour)
		if err := os.MkdirAll(filepath.Dir(f.r.atticDir()), 0o700); err != nil {
			t.Fatal(err)
		}
		zzWrite(t, f.r.atticDir(), "not a directory")
		rep, err := f.r.Clean(context.Background(), false, staleNow)
		if err != nil {
			t.Fatal(err)
		}
		if !exists(filepath.Join(f.wt, "a.txt")) || len(rep.Kept) != 1 || !strings.HasPrefix(rep.Kept[0].Reason, "attic: ") {
			t.Fatalf("kept = %+v, removed = %+v", rep.Kept, rep.Removed)
		}
	})
}

func TestCleanNoGitLeftover(t *testing.T) {
	t.Parallel()
	leftover := func(t *testing.T, status string, age time.Duration) *cleanFix {
		t.Helper()
		f := newCleanFix(t)
		if err := os.RemoveAll(filepath.Join(f.wt, ".git")); err != nil {
			t.Fatal(err)
		}
		f.idle(t, status, age)
		return f
	}
	for _, status := range []string{"done", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			f := leftover(t, status, 48*time.Hour)
			rep := f.cleanAt(t)
			if exists(f.wt) || len(rep.Removed) != 1 || rep.Removed[0].Reason != "no .git, task ended" {
				t.Fatalf("removed = %+v, kept = %+v", rep.Removed, rep.Kept)
			}
		})
	}
	t.Run("done recently", func(t *testing.T) {
		t.Parallel()
		f := leftover(t, "done", 2*time.Hour)
		f.keptAt(t, "done less than 24 hours ago")
	})
	for _, status := range []string{"in_progress", "blocked", "todo"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			f := leftover(t, status, 30*24*time.Hour)
			f.keptAt(t, "no .git, task open")
		})
	}
}

func TestCleanStaleAtticGuards(t *testing.T) {
	t.Parallel()
	t.Run("attic of an open task does not expire", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "blocked", 10*24*time.Hour)
		zzWrite(t, filepath.Join(f.r.atticDir(), "T-0001.bundle"), "open")
		zzWrite(t, filepath.Join(f.r.atticDir(), "T-0002.bundle"), "gone task")
		old := staleNow.Add(-100 * 24 * time.Hour)
		for _, n := range []string{"T-0001.bundle", "T-0002.bundle"} {
			if err := os.Chtimes(filepath.Join(f.r.atticDir(), n), old, old); err != nil {
				t.Fatal(err)
			}
		}
		f.r.expireAttic(&CleanReport{}, staleNow)
		if !exists(filepath.Join(f.r.atticDir(), "T-0001.bundle")) || exists(filepath.Join(f.r.atticDir(), "T-0002.bundle")) {
			t.Fatal("want the open task's entry kept and the other expired")
		}
	})
	t.Run("an earlier save does not stop a new one", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "blocked", 10*24*time.Hour)
		zzWrite(t, filepath.Join(f.r.atticDir(), "T-0001.patch"), "an earlier save")
		at := staleNow.Add(-24 * time.Hour)
		if err := os.Chtimes(filepath.Join(f.r.atticDir(), "T-0001.patch"), at, at); err != nil {
			t.Fatal(err)
		}
		f.cleanAt(t)
		if exists(f.wt) {
			t.Fatal("stale worktree still there")
		}
		if got := f.attic(t); len(got) < 2 {
			t.Fatalf("attic = %v, want a new save beside the earlier one", got)
		}
	})
	t.Run("an unchanged worktree is not saved twice", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "blocked", 10*24*time.Hour)
		zzWrite(t, filepath.Join(f.r.atticDir(), "T-0001.patch"), "the earlier save")
		fp, ok := f.r.staleFingerprint(f.wt, staleNow.Add(-10*24*time.Hour))
		if !ok {
			t.Fatal("no fingerprint")
		}
		if err := f.s.SetMeta(staleSaved+"T-0001", fp); err != nil {
			t.Fatal(err)
		}
		f.cleanAt(t)
		if exists(f.wt) {
			t.Fatal("stale worktree still there")
		}
		if got := f.attic(t); len(got) != 1 {
			t.Fatalf("attic = %v, want only the earlier save", got)
		}
	})
	t.Run("the rest of a stale removal without .git is removed", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		if err := os.RemoveAll(filepath.Join(f.wt, ".git")); err != nil {
			t.Fatal(err)
		}
		f.idle(t, "blocked", 10*24*time.Hour)
		if err := f.s.SetMeta(staleRemoving+filepath.Base(f.wt), "1"); err != nil {
			t.Fatal(err)
		}
		rep := f.cleanAt(t)
		if exists(f.wt) || len(rep.Removed) != 1 || !strings.Contains(rep.Removed[0].Reason, "the rest of a stale removal") {
			t.Fatalf("removed = %+v kept = %+v", rep.Removed, rep.Kept)
		}
	})
	for _, mark := range []string{stalePartial, "1"} { // "1": the removal was killed before it could mark partial
		t.Run("the deletions of a partial removal are not saved, mark "+mark, func(t *testing.T) {
			t.Parallel()
			f := newCleanFix(t)
			zzGit(t, f.wt, "rm", "-q", "--cached", "a.txt") // stands for a file the removal deleted
			f.idle(t, "blocked", 10*24*time.Hour)
			if err := f.s.SetMeta(staleRemoving+filepath.Base(f.wt), mark); err != nil {
				t.Fatal(err)
			}
			if err := f.s.SetMeta(staleSaved+"T-0001", staleNothing); err != nil { // the first save had nothing to keep
				t.Fatal(err)
			}
			rep := f.cleanAt(t)
			if exists(f.wt) || len(rep.Removed) != 1 || len(f.attic(t)) != 0 {
				t.Fatalf("removed = %+v kept = %+v attic = %v", rep.Removed, rep.Kept, f.attic(t))
			}
		})
	}
	t.Run("a partial removal whose attic save is gone is kept", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		zzGit(t, f.wt, "rm", "-q", "--cached", "a.txt")
		f.idle(t, "blocked", 10*24*time.Hour)
		if err := f.s.SetMeta(staleRemoving+filepath.Base(f.wt), stalePartial); err != nil {
			t.Fatal(err)
		}
		if err := f.s.SetMeta(staleSaved+"T-0001", "an earlier save"); err != nil {
			t.Fatal(err)
		}
		f.keptAt(t, "half removed and its attic save is gone")
	})
	t.Run("the rest of a stale removal inside an active repository is removed", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		if err := os.RemoveAll(filepath.Join(f.wt, ".git")); err != nil {
			t.Fatal(err)
		}
		f.idle(t, "blocked", 10*24*time.Hour)
		parent := filepath.Dir(f.wt) // a repository around the worktrees with work today
		zzGit(t, parent, "init", "-q")
		zzGit(t, parent, "commit", "-q", "--allow-empty", "-m", "today")
		if err := f.s.SetMeta(staleRemoving+filepath.Base(f.wt), "1"); err != nil {
			t.Fatal(err)
		}
		rep := f.cleanAt(t)
		if exists(f.wt) || len(rep.Removed) != 1 || !strings.Contains(rep.Removed[0].Reason, "the rest of a stale removal") {
			t.Fatalf("removed = %+v kept = %+v", rep.Removed, rep.Kept)
		}
	})
	t.Run("clean_attic_after_d off keeps unsaved work", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		if err := f.s.SetCfg("clean_attic_after_d", "off"); err != nil {
			t.Fatal(err)
		}
		zzWrite(t, filepath.Join(f.wt, "notes.txt"), "not committed")
		f.idle(t, "blocked", 10*24*time.Hour)
		f.keptAt(t, "stale: task blocked idle 10 days (clean_stale_days 7), not saved: clean_attic_after_d is off")
	})
	t.Run("a fetch or an emptied directory is no activity", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		zzGit(t, f.wt, "fetch", "-q", "origin")
		if err := os.MkdirAll(filepath.Join(f.wt, "node_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		f.idle(t, "in_review", 10*24*time.Hour)
		at := staleNow.Add(-time.Hour)
		for _, p := range []string{filepath.Join(f.wt, ".git", "FETCH_HEAD"), filepath.Join(f.wt, "node_modules"), f.wt} {
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
		if rep := f.cleanAt(t); exists(f.wt) {
			t.Fatalf("kept = %+v", rep.Kept)
		}
	})
	t.Run("a new branch after the last save is activity", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		f.idle(t, "blocked", 10*24*time.Hour)
		zzGit(t, f.wt, "branch", "wip")
		f.touch(t, staleNow.Add(-10*24*time.Hour)) // the work tree and the rest of .git stay idle
		at := staleNow.Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(f.wt, ".git", "refs", "heads", "wip"), at, at); err != nil {
			t.Fatal(err)
		}
		f.keptAt(t, "task is blocked, idle 0 days")
	})
	t.Run("a held run of a cancelled task keeps nothing", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		zzGit(t, f.wt, "push", "-q", "origin", "factory/t-0001:main")
		f.idle(t, "cancelled", 10*24*time.Hour)
		if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Held}); err != nil {
			t.Fatal(err)
		}
		if rep := f.cleanAt(t); exists(f.wt) {
			t.Fatalf("kept = %+v", rep.Kept)
		}
	})
	t.Run("a commit in a linked worktree is activity", func(t *testing.T) {
		t.Parallel()
		f := newCleanFix(t)
		if err := os.RemoveAll(f.wt); err != nil {
			t.Fatal(err)
		}
		zzGit(t, f.repo, "worktree", "add", "-q", "-b", "linked", f.wt, "main")
		f.idle(t, "todo", 10*24*time.Hour)
		zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "today")
		f.touch(t, staleNow.Add(-10*24*time.Hour))
		gitDir := strings.TrimSpace(zzGit(t, f.wt, "rev-parse", "--absolute-git-dir"))
		old := staleNow.Add(-10 * 24 * time.Hour)
		if err := filepath.WalkDir(gitDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(p, old, old)
		}); err != nil {
			t.Fatal(err)
		}
		at := staleNow.Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(gitDir, "logs", "HEAD"), at, at); err != nil {
			t.Fatal(err)
		}
		f.keptAt(t, "task is todo, idle 0 days")
	})
}

// fakeCleanHC answers the `hc exec --on <machine>` of a clean: a report for the machines in up, a failure for the others.
func fakeCleanHC(f *cleanFix, up map[string]bool, asked *[]string) {
	sh := f.r.Tools.Sh
	f.r.Tools.Sh = func(dir string, timeout time.Duration, env []string, argv ...string) (int, string) {
		if len(argv) > 3 && argv[0] == "hc" && argv[1] == "exec" {
			m := argv[3]
			*asked = append(*asked, m)
			if !up[m] {
				return 1, "hc: " + m + " unreachable\n"
			}
			var b bytes.Buffer
			_ = (&CleanReport{}).WriteLine(&b)
			return 0, b.String()
		}
		return sh(dir, timeout, env, argv...)
	}
}

func TestCleanReachesEveryMachine(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	if err := f.s.SetCfg("session_machines", "zz-a,zz-gone,zz-b,local"); err != nil {
		t.Fatal(err)
	}
	f.r.Tools.HC = func(args ...string) (int, string, string) { return 1, "", "no probe" }
	var asked []string
	fakeCleanHC(f, map[string]bool{"zz-a": true, "zz-b": true}, &asked)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// a dry run reaches the machines but records nothing
	if _, err := f.r.Clean(context.Background(), true, now); err != nil {
		t.Fatal(err)
	}
	if got := f.s.Meta(cleanRunMeta); got != "" {
		t.Fatalf("dry run recorded %s", got)
	}
	asked = nil
	rep, err := f.r.Clean(context.Background(), false, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"zz-a", "zz-gone", "zz-b"} {
		if !slices.Contains(asked, m) {
			t.Errorf("clean did not reach %s (asked %v)", m, asked)
		}
	}
	if len(rep.Skipped) != 1 || !strings.HasPrefix(rep.Skipped[0], "zz-gone: ") {
		t.Errorf("skipped = %v, want only zz-gone", rep.Skipped)
	}
	runs := map[string]cleanRun{}
	if err := json.Unmarshal([]byte(f.s.Meta(cleanRunMeta)), &runs); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{f.r.Machine(), "zz-a", "zz-b"} {
		if runs[m].OK != now.Unix() || runs[m].Err != "" {
			t.Errorf("%s = %+v, want success at %d", m, runs[m], now.Unix())
		}
	}
	if g := runs["zz-gone"]; g.OK != 0 || !strings.Contains(g.Err, "unreachable") {
		t.Errorf("zz-gone = %+v, want a failure with its error", g)
	}
}

func TestHealthCleanStaleAlert(t *testing.T) {
	t.Parallel()
	r, s := testRunner(t, "")
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := s.SetCfg("clean_every_min", "60"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("session_machines", "zz-fresh,zz-old,zz-new,zz-never"); err != nil {
		t.Fatal(err)
	}
	r.recordCleanRun("zz-removed", now.Add(-9*time.Hour), errors.New("gone")) // not a session machine any more
	if a := r.cleanCheck(now); a != nil {
		t.Fatalf("alert without any record: %+v", a)
	}
	r.recordCleanRun("zz-fresh", now.Add(-2*time.Hour), nil)
	r.recordCleanRun("zz-old", now.Add(-4*time.Hour), nil)
	r.recordCleanRun("zz-old", now.Add(-time.Hour), errors.New("exit 1: hc: down\nmore"))
	r.recordCleanRun("zz-new", now.Add(-time.Minute), errors.New("boom")) // failing for under 3 intervals
	a := r.cleanCheck(now)
	if a == nil || a.Kind != "hivemill-clean" {
		t.Fatalf("alert = %+v", a)
	}
	if !strings.Contains(a.Text, "zz-old") || !strings.Contains(a.Text, "exit 1: hc: down") ||
		strings.Contains(a.Text, "zz-fresh") || strings.Contains(a.Text, "zz-new") || strings.Contains(a.Text, "zz-removed") || strings.Contains(a.Text, "more") {
		t.Errorf("text = %q", a.Text)
	}
	r.recordCleanRun("zz-never", now.Add(-5*time.Hour), errors.New("refused"))
	if a := r.cleanCheck(now); a == nil || !strings.Contains(a.Text, "zz-never: never succeeded; last error: refused") {
		t.Errorf("never-succeeded machine missing: %+v", a)
	}
	found := false
	for _, o := range r.OwnerChecks(now) {
		found = found || o.Kind == "hivemill-clean"
	}
	if !found {
		t.Error("OwnerChecks lacks the hivemill-clean alert")
	}
	for _, off := range []string{"off", "0"} {
		if err := s.SetCfg("clean_every_min", off); err != nil {
			t.Fatal(err)
		}
		if a := r.cleanCheck(now); a != nil {
			t.Errorf("clean_every_min=%s: alert %+v", off, a)
		}
	}
}

func TestHealthCleanNeverRan(t *testing.T) {
	t.Parallel()
	r, s := testRunner(t, "")
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := s.SetCfg("clean_every_min", "60"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("session_machines", "zz-never,zz-ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(cleanStartMeta, strconv.FormatInt(start.Unix(), 10)); err != nil {
		t.Fatal(err)
	}
	r.recordCleanRun("zz-ok", start.Add(3*time.Hour), nil)
	if a := r.cleanCheck(start.Add(3 * time.Hour)); a != nil {
		t.Fatalf("alert at exactly 3 intervals: %+v", a)
	}
	a := r.cleanCheck(start.Add(3*time.Hour + time.Minute))
	if a == nil || !strings.Contains(a.Text, "zz-never: never cleaned") || !strings.Contains(a.Text, r.Machine()+": never cleaned") || strings.Contains(a.Text, "zz-ok") {
		t.Fatalf("alert = %+v", a)
	}
	if err := s.SetCfg("session_machines", "zz-ok"); err != nil {
		t.Fatal(err)
	}
	if a := r.cleanCheck(start.Add(4 * time.Hour)); a == nil || strings.Contains(a.Text, "zz-never") {
		t.Errorf("removed machine still named: %+v", a)
	}
	for _, off := range []string{"off", "0"} {
		if err := s.SetCfg("clean_every_min", off); err != nil {
			t.Fatal(err)
		}
		if a := r.cleanCheck(start.Add(9 * time.Hour)); a != nil {
			t.Errorf("clean_every_min=%s: alert %+v", off, a)
		}
	}
}

func TestRaiseOwnerAlertsCleanStale(t *testing.T) {
	t.Parallel()
	r, s := testRunner(t, "")
	if _, err := s.db.Exec(`CREATE TABLE owner_alert_feed (id INTEGER PRIMARY KEY AUTOINCREMENT, org TEXT NOT NULL, kind TEXT NOT NULL,
		ref TEXT, since TEXT NOT NULL, link TEXT, first_seen TEXT NOT NULL, closed TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("clean_every_min", "60"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("session_machines", "zz-old"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	open := func() (n int) {
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM owner_alert_feed WHERE kind='hivemill-clean' AND closed IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	r.recordCleanRun("zz-old", now.Add(-4*time.Hour), errors.New("hc: down"))
	if sent, err := r.RaiseOwnerAlerts(now, r.OwnerChecks(now)); err != nil || !slices.Contains(sent, "hivemill-clean") || open() != 1 {
		t.Fatalf("sent %v (%v), open rows %d", sent, err, open())
	}
	r.recordCleanRun("zz-old", now, nil) // the clean succeeded again
	if _, err := r.RaiseOwnerAlerts(now, r.OwnerChecks(now)); err != nil || open() != 0 {
		t.Errorf("row not closed: %v, open rows %d", err, open())
	}
}

func TestCleanDryRunSizesEveryMachine(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.r.TmpRoots = []string{t.TempDir()}
	me := f.r.Machine()
	rep := f.clean(t, true) // the disk is 10% used
	u := rep.Usage[me]
	if u == nil || u.SizesMB[cleanWorktrees] < 2 || u.UsedPct != 10 || u.TotalMB != 1000<<10 {
		t.Fatalf("dry run usage: %+v", u)
	}
	var out bytes.Buffer
	rep.Print(&out)
	for _, want := range []string{"sizes on " + me + ": disk 1024000 MB total, 10% used", "  worktrees "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if b, err := json.Marshal(rep); err != nil || !strings.Contains(string(b), `"disk_total_mb"`) {
		t.Errorf("json lacks the usage: %v %s", err, b)
	}

	// a session machine answers a dry run with its sizes, a scheduled clean below the level with none
	now := time.Now()
	remote := f.r.Env
	got, err := f.r.LocalClean(context.Background(), MachineSpec{Home: remote.Home, DryRun: true}, now)
	if err != nil || got.Usage[""] == nil || got.Usage[""].SizesMB[cleanWorktrees] < 2 {
		t.Fatalf("dry run of a machine: %v %+v", err, got.Usage)
	}
	merged := &CleanReport{}
	merged.merge("zz-worker", got)
	if merged.Usage["zz-worker"] == nil || merged.Sizes["zz-worker"][cleanWorktrees] < 2 {
		t.Errorf("merge lost the sizes: %+v", merged.Usage)
	}
	got, err = f.r.LocalClean(context.Background(), MachineSpec{Home: remote.Home}, now)
	if err != nil || got.Usage != nil || got.Sizes != nil {
		t.Errorf("a scheduled clean below the level measured: %v %+v", err, got.Usage)
	}
	f.clean(t, false)
	if len(f.events(t, "clean.done")) != 1 || f.s.Meta(diskUsageMeta) == "" {
		t.Error("clean did not record")
	}
	var last diskUsage
	if err := json.Unmarshal([]byte(f.s.Meta(diskUsageMeta)), &last); err != nil || len(last.Sizes) != 0 {
		t.Errorf("a clean below the level recorded sizes: %v %+v", err, last.Sizes)
	}
}

func TestCategorySizesNewKinds(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.r.TmpRoots = []string{t.TempDir()}
	h := f.r.Env.Home
	mb := strings.Repeat("x", 2<<20)
	zzWrite(t, filepath.Join(f.wt, "node_modules", "a", "f"), mb)
	zzWrite(t, filepath.Join(f.wt, "web", "node_modules", "f"), mb)
	zzWrite(t, filepath.Join(f.r.Env.UserHome, ".local", "share", "pnpm", "store", "f"), mb)
	zzWrite(t, filepath.Join(h, "logs", "x.log"), mb)
	zzWrite(t, filepath.Join(h, "backups", "b.tgz"), mb)
	zzGit(t, f.repo, "branch", "codex/one")
	zzGit(t, f.repo, "branch", "factory/two")
	u := f.r.measureUsage([]string{f.repo, filepath.Join(h, "no-such-clone")})
	if u.SizesMB[sizeDeps] != 6 || u.SizesMB[sizeLogs] != 2 || u.SizesMB[sizeBackups] != 2 {
		t.Errorf("sizes: %+v", u.SizesMB)
	}
	if len(u.Branches) != 1 || u.Branches[f.repo] != 2 {
		t.Errorf("branches: %+v", u.Branches)
	}
}

func TestCleanDryRunOtherBigDirs(t *testing.T) {
	f := newCleanFix(t) // not parallel: it changes the limits
	tmp := t.TempDir()
	f.r.TmpRoots = []string{tmp}
	old := otherDirMin
	t.Cleanup(func() { otherDirMin = old })
	otherDirMin = 1 << 20
	h := f.r.Env.Home
	zzWrite(t, filepath.Join(h, "mystery", "big"), strings.Repeat("x", 3<<20))
	zzWrite(t, filepath.Join(h, "small", "f"), "x")
	zzWrite(t, filepath.Join(h, "logs", "x.log"), strings.Repeat("x", 3<<20)) // counted
	zzWrite(t, filepath.Join(tmp, "stray", "big"), strings.Repeat("x", 3<<20))
	zzWrite(t, filepath.Join(tmp, "hm-leftover", "big"), strings.Repeat("x", 3<<20)) // clean removes it
	zzWrite(t, filepath.Join(f.r.Env.UserHome, ".cache", "other-tool", "big"), strings.Repeat("x", 3<<20))
	me := f.r.Machine()
	rep := f.clean(t, true)
	var got []string
	for _, d := range rep.Usage[me].Other {
		got = append(got, d.Path)
	}
	want := []string{filepath.Join(h, "mystery"), filepath.Join(f.r.Env.UserHome, ".cache", "other-tool")}
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		want = append(want, filepath.Join(real, "stray"))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("other = %v, want %v", got, want)
	}
	var out bytes.Buffer
	rep.Print(&out)
	if !strings.Contains(out.String(), "other") || !strings.Contains(out.String(), "3 MB "+filepath.Join(h, "mystery")) {
		t.Errorf("output lacks the other list:\n%s", out.String())
	}

	// a tree still walking after the limit is unknown
	oldLimit := sizeWalkLimit
	t.Cleanup(func() { sizeWalkLimit = oldLimit })
	sizeWalkLimit = -time.Second
	rep = f.clean(t, true)
	u := rep.Usage[me]
	if len(u.Unknown) == 0 || len(u.Other) == 0 || !u.Other[0].Unknown {
		t.Fatalf("slow trees: %+v", u)
	}
	out.Reset()
	rep.Print(&out)
	if !strings.Contains(out.String(), "unknown "+u.Other[0].Path) {
		t.Errorf("output lacks unknown:\n%s", out.String())
	}
}

// TestCleanStaleRemovalGitFirst: a stale removal that stops after its first deletion leaves no .git, so a dispatch
// cannot reuse the half-deleted clone, and the next clean finishes it. Not parallel: it replaces staleRemove.
func TestCleanStaleRemovalGitFirst(t *testing.T) {
	f := newCleanFix(t)
	f.idle(t, "blocked", 10*24*time.Hour)
	calls := 0
	staleRemove = func(root *fsx.Root, rel string, want fsx.Identity) (int64, error) {
		if calls++; calls > 0 { // the rest after .git went
			return 0, errors.New("stopped half way")
		}
		return fsx.Remove(root, rel, want)
	}
	defer func() { staleRemove = fsx.Remove }()
	rep := f.cleanAt(t)
	if len(rep.Removed) != 0 || !exists(f.wt) || exists(filepath.Join(f.wt, ".git")) {
		t.Fatalf("after a stopped removal: removed = %+v kept = %+v, .git there: %v", rep.Removed, rep.Kept, exists(filepath.Join(f.wt, ".git")))
	}
	staleRemove = fsx.Remove
	rep = f.cleanAt(t)
	if exists(f.wt) || len(rep.Removed) != 1 || !strings.Contains(rep.Removed[0].Reason, "the rest of a stale removal") {
		t.Fatalf("the rest: removed = %+v kept = %+v", rep.Removed, rep.Kept)
	}
}
