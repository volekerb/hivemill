package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCleanUnknownWorktreeEntries(t *testing.T) {
	f := newCleanFix(t)
	wts, err := filepath.EvalSymlinks(filepath.Join(f.r.Env.Home, "worktrees"))
	if err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	put := func(name string, age time.Duration, dir bool) string {
		p := filepath.Join(wts, name)
		if dir {
			zzWrite(t, filepath.Join(p, "sub", "f"), "x")
		} else {
			zzWrite(t, p, "x")
		}
		zzOld(t, age, p)
		return p
	}
	oldFile := put("notes.md", 20*day, false)
	oldDir := put("orgs-x", 20*day, true)
	newFile := put("recent.log", 2*day, false)
	newDir := put("orgs-new", 2*day, true)
	busyDir := put("orgs-busy", 20*day, true)
	zzSleepIn(t, filepath.Join(busyDir, "sub"))

	dry := f.clean(t, true)
	if !exists(oldFile) || !exists(oldDir) {
		t.Fatal("a dry run removed something")
	}
	if !slices.Contains(removedPaths(dry, cleanWorktrees), oldFile) || !slices.Contains(removedPaths(dry, cleanAttic), oldDir) {
		t.Fatalf("dry run does not list them: %+v", dry.Removed)
	}
	rep := f.clean(t, false)
	if exists(oldFile) || exists(oldDir) {
		t.Fatal("old entries stay")
	}
	for _, p := range []string{newFile, newDir, busyDir} {
		if !exists(p) {
			t.Errorf("%s removed", p)
		}
	}
	if !exists(filepath.Join(f.r.atticDir(), "unknown-orgs-x", "sub", "f")) {
		t.Error("the directory is not in the attic")
	}
	reported := func(path string) bool {
		for _, x := range append(slices.Clone(rep.Removed), rep.Kept...) {
			if x.Path == path && strings.Contains(x.Reason, "unknown entry") && strings.Contains(x.Reason, "days old") {
				return true
			}
		}
		return false
	}
	for _, p := range []string{oldFile, oldDir, newFile, newDir, busyDir} {
		if !reported(p) {
			t.Errorf("%s not reported as unknown: %+v", p, rep)
		}
	}
}

// Exercise the real /proc scanner on Linux and the same removal policy
// with known fixture paths on platforms that cannot read environments.
func knownScratchEnv(f *cleanFix, paths ...string) {
	if runtime.GOOS != "linux" {
		f.r.scratchEnv = func() ([]string, string) { return paths, "" }
	}
}

func TestCleanTmpUnknownSessionEnv(t *testing.T) {
	f := newCleanFix(t)
	tmp := zzTmp(t, f, nil)
	if runtime.GOOS == "linux" {
		f.r.scratchEnv = func() ([]string, string) { return nil, scratchEnvUnknown }
	}
	live := tmpSess(t, tmp, "live", 1, 30*time.Hour)
	execSleepEnv(t, "TMPDIR="+filepath.Join(live, "scratchpad"))
	mid := tmpSess(t, tmp, "pressure", 1, 5*time.Hour)
	large := tmpSess(t, tmp, "largest", 3, time.Hour)
	scratch := filepath.Join(tmp, "hivemill-quiet")
	build := filepath.Join(tmp, "go-build-old")
	for _, path := range []string{scratch, build} {
		zzWrite(t, filepath.Join(path, "f"), "x")
		zzOld(t, 30*time.Hour, path)
	}
	overLevel(f, 100, 1)
	for _, dry := range []bool{true, false} {
		rep := f.clean(t, dry)
		for _, path := range []string{live, mid, large, scratch} {
			if !exists(path) || slices.Contains(removedPaths(rep, cleanTmp), path) {
				t.Errorf("dry=%v: unverified scratch removed: %s", dry, path)
			}
		}
		for _, path := range []string{live, mid, scratch, tmpSessionsDir(tmp)} {
			if !slices.ContainsFunc(rep.Kept, func(x CleanItem) bool {
				return x.Path == path && strings.Contains(x.Reason, scratchEnvUnknown)
			}) {
				t.Errorf("dry=%v: missing keep reason for %s: %+v", dry, path, rep.Kept)
			}
		}
		if exists(build) != dry || !slices.Contains(removedPaths(rep, cleanTmp), build) || len(rep.TmpSessions) != 3 {
			t.Errorf("dry=%v: build cleanup or session reporting affected", dry)
		}
	}
}

func TestCleanTmpSessionScratch(t *testing.T) {
	f := newCleanFix(t)
	tmp := zzTmp(t, f, nil)
	uid := "claude-" + strconv.Itoa(os.Getuid())
	mk := func(rel string, age time.Duration) string {
		p := filepath.Join(tmp, rel)
		zzWrite(t, filepath.Join(p, "scratchpad", "f"), "x")
		zzOld(t, age, p)
		return p
	}
	oldHm := mk("hivemill-old", 30*time.Hour)
	midHm := mk("hivemill-mid", 5*time.Hour)
	youngHm := mk("hivemill-young", time.Hour)
	busyHm := mk("hivemill-busy", 30*time.Hour)
	oldSess := mk(filepath.Join(uid, "s", "aaa"), 30*time.Hour)
	midSess := mk(filepath.Join(uid, "s", "bbb"), 5*time.Hour)
	liveSess := mk(filepath.Join(uid, "s", "live"), 30*time.Hour)
	other := mk("someone-else", 30*time.Hour)
	zzSleepIn(t, filepath.Join(busyHm, "scratchpad"))
	// a session whose scratchpad is only in the environment of a running process
	execSleepEnv(t, "TMPDIR="+filepath.Join(liveSess, "scratchpad"))
	knownScratchEnv(f, filepath.Join(liveSess, "scratchpad"))

	rep := f.clean(t, false)
	for _, p := range []string{oldHm, oldSess} {
		if exists(p) {
			t.Errorf("%s stays", p)
		}
	}
	for _, p := range []string{midHm, youngHm, busyHm, midSess, liveSess, other} {
		if !exists(p) {
			t.Errorf("%s removed", p)
		}
	}
	if len(removedPaths(rep, cleanTmp)) != 2 {
		t.Errorf("removed %v", removedPaths(rep, cleanTmp))
	}

	// under pressure the limit is 2 hours
	f.r.DiskFree = func(string) (uint64, uint64, error) { return 100, 5, nil }
	f.clean(t, false)
	for _, p := range []string{midHm, midSess} {
		if exists(p) {
			t.Errorf("%s stays under pressure", p)
		}
	}
	for _, p := range []string{youngHm, busyHm, liveSess, other} {
		if !exists(p) {
			t.Errorf("%s removed under pressure", p)
		}
	}
}

func TestCleanTmpSizeCountsScratch(t *testing.T) {
	f := newCleanFix(t)
	tmp := zzTmp(t, f, nil)
	big := strings.Repeat("x", 3<<20)
	zzWrite(t, filepath.Join(tmp, "hivemill-big", "f"), big)
	zzWrite(t, filepath.Join(tmp, "claude-"+strconv.Itoa(os.Getuid()), "s", "sess", "scratchpad", "f"), big)
	if got := f.r.measureUsage(nil).SizesMB[cleanTmp]; got < 6 {
		t.Fatalf("tmp category is %d MB, want at least 6", got)
	}
}

func execSleepEnv(t *testing.T, env string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	cmd.Env = append(os.Environ(), env)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}
