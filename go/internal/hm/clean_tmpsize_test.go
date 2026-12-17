package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// tmpSess writes a session directory of the given size in MB, last written age ago.
func tmpSess(t *testing.T, tmp, name string, mb int, age time.Duration) string {
	t.Helper()
	p := filepath.Join(tmp, "claude-"+strconv.Itoa(os.Getuid()), "s", name)
	zzWrite(t, filepath.Join(p, "scratchpad", "big.bin"), strings.Repeat("x", mb<<20))
	if age > 0 {
		zzOld(t, age, p)
	}
	return p
}

// overLevel pins the disk at 81 percent used with total MB; each MB removed lowers it.
func overLevel(f *cleanFix, totalMB, freeMB uint64) {
	f.r.DiskFree = func(string) (uint64, uint64, error) { return totalMB << 20, freeMB << 20, nil }
}

func TestTmpScratchReportListsLargestSessions(t *testing.T) {
	f := newCleanFix(t)
	tmp := zzTmp(t, f, nil)
	for i := 1; i <= 12; i++ {
		name := fmt.Sprintf("sess%02d", i)
		if i == 12 {
			name = "T-2482-big"
		}
		p := tmpSess(t, tmp, name, 0, time.Hour)
		for j := 1; j <= 5; j++ {
			zzWrite(t, filepath.Join(p, fmt.Sprintf("c%d", j)), strings.Repeat("x", i*1000*j))
		}
		zzOld(t, time.Hour, p)
	}
	rep := f.clean(t, false)
	if len(rep.TmpSessions) != 10 {
		t.Fatalf("listed %d sessions, want 10: %+v", len(rep.TmpSessions), rep.TmpSessions)
	}
	first := rep.TmpSessions[0]
	if filepath.Base(first.Path) != "T-2482-big" || first.Owner != "T-2482" {
		t.Errorf("first session %s owner %q", first.Path, first.Owner)
	}
	if len(first.Top) != 3 || filepath.Base(first.Top[0].Path) != "c5" || first.Top[0].Bytes != 12*5000 || first.Top[0].Newest.IsZero() {
		t.Errorf("top children %+v", first.Top)
	}
	for i := 1; i < len(rep.TmpSessions); i++ {
		if rep.TmpSessions[i].Bytes > rep.TmpSessions[i-1].Bytes {
			t.Errorf("not largest first at %d", i)
		}
	}
	var out strings.Builder
	rep.Print(&out)
	if !strings.Contains(out.String(), "temp session") || !strings.Contains(out.String(), "T-2482-big") {
		t.Errorf("report lacks the sessions:\n%s", out.String())
	}
}

func TestTmpScratchSizeTrimLargestFirstUnderPressure(t *testing.T) {
	f := newCleanFix(t)
	knownScratchEnv(f)
	tmp := zzTmp(t, f, nil)
	a := tmpSess(t, tmp, "aaa", 3, time.Hour)
	b := tmpSess(t, tmp, "bbb", 2, time.Hour)
	c := tmpSess(t, tmp, "ccc", 1, time.Hour)
	overLevel(f, 100, 19) // 81% used; removing 3 MB brings it under 80
	rep := f.clean(t, false)
	if exists(a) || !exists(b) || !exists(c) {
		t.Fatalf("a=%v b=%v c=%v, want only the largest removed", exists(a), exists(b), exists(c))
	}
	got := removedPaths(rep, cleanTmp)
	if len(got) != 1 || got[0] != a {
		t.Fatalf("removed %v", got)
	}
	for _, x := range rep.Removed {
		if x.Path == a && (x.Bytes < 3<<20 || !strings.Contains(x.Reason, "disk_trim_pct")) {
			t.Errorf("removal lacks size or reason: %+v", x)
		}
	}
}

func TestTmpScratchSizeTrimKeepsLiveAndRecent(t *testing.T) {
	f := newCleanFix(t)
	tmp := zzTmp(t, f, nil)
	live := tmpSess(t, tmp, "live", 2, time.Hour)
	git := tmpSess(t, tmp, "git", 2, 0)
	zzWrite(t, filepath.Join(git, "repo", ".git", "HEAD"), "ref")
	zzOld(t, time.Hour, git)
	recent := tmpSess(t, tmp, "recent", 2, 0)
	old := tmpSess(t, tmp, "old", 1, time.Hour)
	_ = execSleepEnv(t, "TMPDIR="+filepath.Join(live, "scratchpad"))
	knownScratchEnv(f, filepath.Join(live, "scratchpad"))
	overLevel(f, 100, 1) // stays over the level whatever goes
	f.clean(t, false)
	for _, p := range []string{live, git, recent} {
		if !exists(p) {
			t.Errorf("%s removed", p)
		}
	}
	if exists(old) {
		t.Errorf("%s stays", old)
	}
}

func TestTmpScratchNoSizeTrimBelowLevel(t *testing.T) {
	f := newCleanFix(t)
	tmp := zzTmp(t, f, nil)
	a := tmpSess(t, tmp, "aaa", 3, time.Hour)
	b := tmpSess(t, tmp, "bbb", 1, time.Hour)
	overLevel(f, 100, 50)
	rep := f.clean(t, false)
	if !exists(a) || !exists(b) || len(removedPaths(rep, cleanTmp)) != 0 {
		t.Fatalf("removed under the level: %v", rep.Removed)
	}
}
