package hm

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const gib = uint64(1) << 30

// pressed turns the worktree pressure rule on with its defaults and gives the disk total and free GiB.
func (f *cleanFix) pressed(t *testing.T, totalGB, freeGB uint64) {
	t.Helper()
	if err := f.s.SetCfg("clean_attic_pressure_h", Defaults["clean_attic_pressure_h"]); err != nil {
		t.Fatal(err)
	}
	f.r.DiskFree = func(string) (uint64, uint64, error) { return totalGB * gib, freeGB * gib, nil }
}

// endedAgo moves the end of the fixture's task d into the past.
func (f *cleanFix) endedAgo(t *testing.T, d time.Duration) {
	t.Helper()
	f.exec(t, `UPDATE tasks SET updated=?`, time.Now().Add(-d).Format("2006-01-02T15:04:05-07:00"))
}

// A done task with uncommitted work, ended 3 hours ago: under pressure (by free GB or by used share) its worktree is
// saved to the attic and removed; without pressure it stays for worktree_keep_h and clean_attic_after_d.
func TestCleanAtticUnderDiskPressure(t *testing.T) {
	for _, c := range []struct {
		name          string
		total, free   uint64
		why           string // "" = no pressure
		failed, never bool
	}{
		{name: "no pressure", total: 2000, free: 400},                                                  // 80% used, 400 GB free
		{name: "free GB", total: 100, free: 50, why: "below clean_pressure_free_gb 60 GB free"},        // 50% used
		{name: "used percent", total: 2000, free: 300, why: "at or above clean_pressure_pct 85% used"}, // 300 GB free
		{name: "failed run", total: 2000, free: 300, why: "at or above clean_pressure_pct 85% used", failed: true},
		{name: "attic off", total: 100, free: 50, never: true}, // no pressure rule while clean_attic_after_d is off
		{name: "failed, no pressure", total: 2000, free: 400, failed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanFix(t)
			f.pressed(t, c.total, c.free)
			f.endedAgo(t, 3*time.Hour)
			if c.failed {
				f.exec(t, `UPDATE tasks SET status='blocked'`)
				if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Failed, Worktree: f.wt, Base: "main",
					Ended: time.Now().Add(-3 * time.Hour).Format(time.RFC3339)}); err != nil {
					t.Fatal(err)
				}
			}
			if c.never {
				if err := f.s.SetCfg("clean_attic_after_d", "off"); err != nil {
					t.Fatal(err)
				}
			}
			zzWrite(t, filepath.Join(f.wt, "new.txt"), "work\n")
			rep := f.clean(t, false)
			if c.why == "" {
				if len(rep.Pressure) != 0 {
					t.Fatalf("pressure without pressure: %+v", rep.Pressure)
				}
			} else if len(rep.Pressure) != 1 || rep.Pressure[0].Why != c.why || rep.Pressure[0].Hours != 2 ||
				rep.Pressure[0].FreeGB != int64(c.free) || rep.Pressure[0].Machine != f.r.Machine() {
				t.Fatalf("pressure = %+v, want why %q", rep.Pressure, c.why)
			}
			saved := exists(filepath.Join(f.r.Env.StateDir(), "attic", "T-0001.patch"))
			if c.why == "" || c.never {
				if !exists(f.wt) || saved || len(rep.Kept) != 1 {
					t.Fatalf("the worktree must stay: %+v", rep)
				}
				return
			}
			if exists(f.wt) || !saved || len(removedPaths(rep, cleanAttic)) != 1 {
				t.Fatalf("the worktree must go to the attic: %+v", rep)
			}
		})
	}
}

// reserve reserves or (why "") frees the fixture's task for an outside owner.
func (f *cleanFix) reserve(t *testing.T, why string) {
	t.Helper()
	if err := f.s.SetMeta(reservePrefix+"T-0001", why); err != nil {
		t.Fatal(err)
	}
}

// A reserved task keeps its worktree whether it is done, cancelled or failed, ended long ago, under pressure, here
// and on a clone-mode machine; freed of its reservation the same worktree goes.
func TestCleanKeepsReservedWorktreeUnderPressure(t *testing.T) {
	for _, status := range []string{"done", "cancelled", "failed"} {
		t.Run("local "+status, func(t *testing.T) {
			f := newCleanFix(t)
			f.pressed(t, 100, 10)
			f.endedAgo(t, 10*24*time.Hour)
			if status == "failed" {
				f.exec(t, `UPDATE tasks SET status='blocked'`)
				if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Failed, Worktree: f.wt, Base: "main",
					Ended: time.Now().Add(-10 * 24 * time.Hour).Format(time.RFC3339)}); err != nil {
					t.Fatal(err)
				}
			} else {
				f.exec(t, `UPDATE tasks SET status=?`, status)
			}
			zzWrite(t, filepath.Join(f.wt, "new.txt"), "work\n")
			f.reserve(t, "kept for an outside reviewer")
			rep := f.clean(t, false)
			if len(rep.Pressure) != 1 || !exists(f.wt) || len(rep.Removed) != 0 || len(rep.Kept) != 1 ||
				!strings.Contains(rep.Kept[0].Reason, "reserved for an outside owner") {
				t.Fatalf("a reserved worktree must stay: %+v", rep)
			}
			f.reserve(t, "")
			if rep := f.clean(t, false); exists(f.wt) || len(removedPaths(rep, cleanAttic)) != 1 {
				t.Fatalf("freed of its reservation the worktree must go: %+v", rep)
			}
		})
		t.Run("clone "+status, func(t *testing.T) {
			f := newCleanFix(t)
			f.pressed(t, 100, 10)
			task := status
			if status == "failed" {
				task = "blocked"
			}
			f.exec(t, `UPDATE tasks SET status=?`, task)
			f.endedAgo(t, 3*time.Hour)
			zzWrite(t, filepath.Join(f.wt, "new.txt"), "work\n")
			run := &Run{Task: "T-0001", Goal: "G-001", State: Failed, Machine: "zz-worker", Mirror: "/zz/mirror",
				Worktree: f.wt, Base: "main", RemoteDone: true, Ended: time.Now().Add(-3 * time.Hour).Format(time.RFC3339)}
			if err := f.s.PutRun(run); err != nil {
				t.Fatal(err)
			}
			var specs []MachineSpec
			zzRemote(t, f, t.TempDir(), &specs)
			ended := []string{"T-0001"}
			if status == "failed" { // spec.Ended lists a failed task only after clean_attic_after_d days
				ended = nil
			}
			ask := func() *CleanReport {
				rep := &CleanReport{}
				f.r.atticMachine(context.Background(), "zz-worker", f.r.machineSpec(false, ended), []Run{*run}, rep, true, time.Now())
				return rep
			}
			f.reserve(t, "kept for an outside reviewer")
			if rep := ask(); !exists(f.wt) || len(specs) != 0 || len(rep.Removed) != 0 {
				t.Fatalf("a reserved clone worktree must stay: %+v %+v", rep, specs)
			}
			if got, err := f.s.Run("T-0001"); err != nil || got.RemoteGone {
				t.Fatalf("run: %v %+v", err, got)
			}
			f.reserve(t, "")
			if rep := ask(); exists(f.wt) || len(removedPaths(rep, cleanAttic)) != 1 {
				t.Fatalf("freed of its reservation the clone worktree must go: %+v", rep)
			}
		})
	}
}

// The dry run names each machine under pressure, here and on a clone-mode machine, with its free GB and used share.
func TestCleanPressureDryRunReport(t *testing.T) {
	f := newCleanFix(t)
	f.pressed(t, 100, 50)
	if err := f.s.SetCfg("session_machines", "zz-worker,local"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetCfg("machine_zz-worker_mode", modeClone); err != nil {
		t.Fatal(err)
	}
	probe := "home=/srv/zz\nos=Linux\ndisk=/dev/sdb 1048576000 943718400 104857600 90% /srv\n---mem\n"
	f.r.SSH = func(_, _ string, _ time.Duration, cmd string) (int, string, string) {
		switch {
		case strings.Contains(cmd, "---mem"):
			return 0, probe, ""
		case strings.Contains(cmd, `export PATH; echo "$HOME"`):
			return 0, "/srv/zz\n", ""
		}
		return 1, "", "no clean here"
	}
	f.r.Tools.HC = func(...string) (int, string, string) { return 1, "", "down" }
	me := f.r.Machine()
	dry := func() string {
		rep, err := f.r.Clean(context.Background(), true, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		rep.Print(&out)
		return out.String()
	}
	out := dry()
	for _, line := range []string{
		"disk pressure on " + me + ": 50 GB free, 50% used (below clean_pressure_free_gb 60 GB free): ended worktrees go to the attic after 2 hours",
		"disk pressure on zz-worker: 100 GB free, 90% used (at or above clean_pressure_pct 85% used): ended worktrees go to the attic after 2 hours",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("dry run lacks %q:\n%s", line, out)
		}
	}
	if !exists(f.wt) {
		t.Fatal("a dry run removed the worktree")
	}

	f.r.DiskFree = func(string) (uint64, uint64, error) { return 1000 * gib, 900 * gib, nil }
	probe = "home=/srv/zz\ndisk=/dev/sdb 1048576000 104857600 943718400 10% /srv\n---mem\n"
	if out := dry(); strings.Contains(out, "disk pressure") {
		t.Errorf("no pressure, yet:\n%s", out)
	}
	probe = "home=/srv/zz\ndisk=map auto_home 0 0 0 100% /srv\n---mem\n" // an automount map: unreadable, no pressure
	if out := dry(); strings.Contains(out, "disk pressure") {
		t.Errorf("an automount map is no pressure:\n%s", out)
	}
}

// The probe reads free KiB from df -Pk, and a filesystem of no size (an automount map) has no free space to read.
func TestProbeDiskFree(t *testing.T) {
	if p := ParseProbe("disk=/dev/sdb 1048576000 943718400 104857600 90% /srv\n---mem\n"); p.DiskFreeKB != 104857600 || p.DiskPct != 90 {
		t.Errorf("disk %+v", p)
	}
	if p := ParseProbe("disk=map auto_home 0 0 0 100% /srv\n---mem\n"); p.DiskFreeKB != -1 {
		t.Errorf("automount free = %d, want unreadable", p.DiskFreeKB)
	}
}
