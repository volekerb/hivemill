package hm

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCleanSessionMachineNoPanic runs `hivemill local clean` as a session machine does: no factory DB, no project
// config, no worktrees, no Xcode, and a Claude session temp folder with sessions in it on a disk over disk_trim_pct.
func TestCleanSessionMachineNoPanic(t *testing.T) {
	t.Parallel()
	userHome := t.TempDir()
	tmp, err := filepath.EvalSymlinks(t.TempDir()) // the temp roots are resolved (macOS: /var is /private/var)
	if err != nil {
		t.Fatal(err)
	}
	old := tmpSess(t, tmp, "sess-old", 1, 2*time.Hour)
	fresh := tmpSess(t, tmp, "sess-fresh", 1, 0)
	for _, spec := range []MachineSpec{
		{Home: filepath.Join(userHome, "factory"), DryRun: true, DiskTrimPct: 80},
		{Home: filepath.Join(userHome, "factory"), DiskTrimPct: 80},
		{Home: filepath.Join(userHome, "absent")},
	} {
		// no Store and no Log machine: the runner the local clean command builds
		r := &Runner{Env: Env{UserHome: userHome}, Tools: RealTools(Env{UserHome: userHome}), Out: &bytes.Buffer{},
			TmpRoots: []string{tmp},
			DiskFree: func(string) (uint64, uint64, error) { return 100 << 20, 10 << 20, nil }}
		rep, err := r.LocalClean(context.Background(), spec, time.Now())
		if err != nil {
			t.Fatalf("local clean %+v: %v", spec, err)
		}
		var out bytes.Buffer
		if err := rep.WriteLine(&out); err != nil {
			t.Fatal(err)
		}
		if spec.DiskTrimPct == 0 {
			continue
		}
		if spec.DryRun && len(rep.TmpSessions) != 2 {
			t.Errorf("dry run listed %d temp sessions, want 2: %+v", len(rep.TmpSessions), rep.TmpSessions)
		}
		kept := false
		for _, k := range rep.Kept {
			kept = kept || k.Path == fresh
		}
		if !kept {
			t.Errorf("the session written now is not reported as kept: %+v", rep.Kept)
		}
		if _, err := os.Stat(old); spec.DryRun != (err == nil) {
			t.Errorf("dry run %t: the idle session stat: %v", spec.DryRun, err)
		}
		for _, s := range rep.TmpSessions {
			if s.Machine != "" || !strings.HasPrefix(s.Path, tmp) {
				t.Errorf("session %+v: the coordinator names the machine", s)
			}
		}
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("the session written now was removed: %v", err)
	}
}
