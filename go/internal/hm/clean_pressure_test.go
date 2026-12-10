package hm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// zzPressure puts the disk of the worktrees under pressure (10 GB free of 1000) or not (900 GB free).
func zzPressure(f *cleanFix, on bool) {
	free := uint64(900) << 30
	if on {
		free = 10 << 30
	}
	f.r.DiskFree = func(string) (uint64, uint64, error) { return 1000 << 30, free, nil }
}

func (f *cleanFix) setUpdated(t *testing.T, ago time.Duration) {
	t.Helper()
	f.exec(t, `UPDATE tasks SET updated=?`, time.Now().Add(-ago).Format("2006-01-02T15:04:05-07:00"))
}

func TestCleanPressureDefaults(t *testing.T) {
	for k, want := range map[string]string{"clean_pressure_free_gb": "60", "clean_pressure_pct": "85",
		"clean_pressure_age_h": "2", "clean_pressure_drop_deps": "on", "worktree_keep_h": "24", "clean_attic_after_d": "3"} {
		if got := Defaults[k]; got != want {
			t.Errorf("default %s = %q, want %q", k, got, want)
		}
	}
}

func TestCleanPressureDetection(t *testing.T) {
	f := newCleanFix(t)
	for _, c := range []struct {
		total, free uint64
		cfg         map[string]string
		want        bool
	}{
		{1000 << 30, 900 << 30, nil, false},
		{1000 << 30, 59 << 30, nil, true},  // below 60 GB free
		{1000 << 30, 61 << 30, nil, true},  // 94% used
		{1000 << 30, 150 << 30, nil, true}, // exactly 85% used
		{1000 << 30, 160 << 30, nil, false},
		{1000 << 30, 59 << 30, map[string]string{"clean_pressure_free_gb": "off", "clean_pressure_pct": "off"}, false},
		{1000 << 30, 59 << 30, map[string]string{"clean_pressure_free_gb": "50", "clean_pressure_pct": "0"}, false},
	} {
		for k, v := range Defaults {
			if strings.HasPrefix(k, "clean_pressure_") {
				_ = f.s.SetCfg(k, v)
			}
		}
		for k, v := range c.cfg {
			if err := f.s.SetCfg(k, v); err != nil {
				t.Fatal(err)
			}
		}
		f.r.DiskFree = func(string) (uint64, uint64, error) { return c.total, c.free, nil }
		d, err := f.r.measureDisk()
		if err != nil || d.Pressure != c.want {
			t.Errorf("%d GB free of %d, %v: pressure %v (%v), want %v", c.free>>30, c.total>>30, c.cfg, d.Pressure, err, c.want)
		}
	}
}

// Under pressure an ended task keeps its worktree clean_pressure_age_h, not worktree_keep_h; the report and the
// clean.done event say so.
func TestCleanPressureAge(t *testing.T) {
	f := newCleanFix(t)
	f.setUpdated(t, 5*time.Hour)
	f.wantKept(t, "done less than 24 hours ago")
	zzPressure(f, true)
	f.setUpdated(t, time.Hour)
	f.wantKept(t, "done less than 2 hours ago (disk pressure)")
	f.setUpdated(t, 3*time.Hour)
	rep := f.clean(t, false)
	if !rep.DiskPressure || rep.FreeGB != 10 || exists(f.wt) {
		t.Fatalf("pressure %v free %d, worktree stays %v: %+v", rep.DiskPressure, rep.FreeGB, exists(f.wt), rep.Kept)
	}
	ev := f.events(t, "clean.done")
	if len(ev) == 0 || ev[len(ev)-1].Data["disk_pressure"] != true {
		t.Fatalf("clean.done lacks disk_pressure: %+v", ev)
	}
}

// Under pressure a failed run's unmerged worktree goes to the attic after clean_pressure_age_h, not
// clean_attic_after_d days.
func TestCleanPressureAtticAge(t *testing.T) {
	f := newCleanFix(t)
	f.exec(t, `UPDATE tasks SET status='blocked'`)
	zzWrite(t, filepath.Join(f.wt, "a.txt"), "dirty\n")
	run := &Run{Task: "T-0001", Goal: "G-001", State: Failed, Worktree: f.wt, Base: "main",
		Ended: time.Now().Add(-5 * time.Hour).Format(time.RFC3339)}
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	f.wantKept(t, "run failed less than clean_attic_after_d days ago")
	zzPressure(f, true)
	rep := f.clean(t, false)
	if exists(f.wt) || len(removedPaths(rep, cleanAttic)) != 1 || !exists(filepath.Join(f.r.atticDir(), "T-0001.patch")) {
		t.Fatalf("not saved and removed under pressure: %+v kept %+v", rep.Removed, rep.Kept)
	}
}

// A reserved task keeps its worktree under pressure whether it is done or failed; so does a live run.
func TestCleanPressureKeepsReservedAndLive(t *testing.T) {
	for _, c := range []struct{ name, status, run, reserve, want string }{
		{"reserved done", "done", "", "an outside owner finishes it", "reserved for an outside owner"},
		{"reserved failed", "blocked", Failed, "an outside owner finishes it", "reserved for an outside owner"},
		{"live", "done", Working, "", "a run of the task is working"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanFix(t)
			zzPressure(f, true)
			f.exec(t, `UPDATE tasks SET status=?`, c.status)
			f.setUpdated(t, 30*24*time.Hour)
			if c.run != "" {
				if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: c.run, Worktree: f.wt, Base: "main",
					Ended: time.Now().Add(-30 * 24 * time.Hour).Format(time.RFC3339)}); err != nil {
					t.Fatal(err)
				}
			}
			if c.reserve != "" {
				if err := f.s.SetMeta(reservePrefix+"T-0001", c.reserve); err != nil {
					t.Fatal(err)
				}
			}
			rep := f.clean(t, false)
			if !exists(filepath.Join(f.wt, "a.txt")) || !slices.ContainsFunc(rep.Kept, func(x CleanItem) bool {
				return x.Kind == cleanWorktrees && strings.Contains(x.Reason, c.want)
			}) {
				t.Fatalf("kept = %+v, want reason %q", rep.Kept, c.want)
			}
		})
	}
}

// depsFix is the fixture worktree of an idle task with build directories: node_modules and apps/web/.next are
// ignored, build is ignored but holds a tracked file, dist is not ignored, and apps/link/node_modules is a symlink.
func depsFix(t *testing.T) (*cleanFix, map[string]string) {
	t.Helper()
	f := newCleanFix(t)
	zzWrite(t, filepath.Join(f.wt, ".gitignore"), "node_modules/\n.next/\nbuild/\n")
	zzWrite(t, filepath.Join(f.wt, "build", "tracked.txt"), "kept\n")
	zzGit(t, f.wt, "add", ".gitignore")
	zzGit(t, f.wt, "add", "-f", "build/tracked.txt")
	zzGit(t, f.wt, "commit", "-q", "-m", "ignores")
	outside := t.TempDir()
	zzWrite(t, filepath.Join(outside, "x.js"), "outside\n")
	if err := os.MkdirAll(filepath.Join(f.wt, "apps", "link"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.wt, "apps", "link", "node_modules")); err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{
		"node_modules": filepath.Join(f.wt, "node_modules", "pkg", "index.js"),
		"next":         filepath.Join(f.wt, "apps", "web", ".next", "cache", "x"),
		"build":        filepath.Join(f.wt, "build", "out.bin"),
		"dist":         filepath.Join(f.wt, "dist", "out.js"),
		"outside":      filepath.Join(outside, "x.js"),
	}
	for k, p := range paths {
		if k != "outside" {
			zzWrite(t, p, strings.Repeat("x", 1<<20))
		}
	}
	f.exec(t, `UPDATE tasks SET status='todo'`)
	zzPressure(f, true)
	return f, paths
}

func TestCleanPressureDropsIgnoredDeps(t *testing.T) {
	f, paths := depsFix(t)
	dry := f.clean(t, true)
	want := []string{filepath.Join(f.wt, "apps", "web", ".next"), filepath.Join(f.wt, "node_modules")}
	for i, p := range want {
		var err error
		want[i], err = filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(want)
	if got := removedPaths(dry, cleanDeps); !slices.Equal(got, want) || !exists(paths["node_modules"]) {
		t.Fatalf("dry run: %v, want %v", got, want)
	}
	rep := f.clean(t, false)
	if got := removedPaths(rep, cleanDeps); !slices.Equal(got, want) {
		t.Fatalf("removed %v, want %v (kept %+v)", got, want, rep.Kept)
	}
	for _, k := range []string{"node_modules", "next"} {
		if exists(paths[k]) {
			t.Errorf("%s stays", k)
		}
	}
	for _, k := range []string{"build", "dist", "outside"} {
		if !exists(paths[k]) {
			t.Errorf("%s removed", k)
		}
	}
	if !exists(filepath.Join(f.wt, "build", "tracked.txt")) || !exists(filepath.Join(f.wt, "apps", "link", "node_modules")) {
		t.Error("a tracked file or a symlink removed")
	}
	reasons := map[string]string{}
	for _, x := range rep.Kept {
		if x.Kind == cleanDeps {
			reasons[filepath.Base(x.Path)] = x.Reason
		}
	}
	// git itself reports an ignored directory with a tracked file as not ignored; ls-files is the second check
	if (reasons["build"] != "git tracks files inside" && reasons["build"] != "not ignored by git") || reasons["dist"] != "not ignored by git" {
		t.Errorf("kept reasons: %v", reasons)
	}
	if rep.MB(cleanDeps) < 2 {
		t.Errorf("deps freed %d MB", rep.MB(cleanDeps))
	}
}

// Build directories stay without pressure, when the step is off, for a reserved or live task, and for a done task
// (the first step's).
func TestCleanPressureDepsKept(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*testing.T, *cleanFix)
	}{
		{"no pressure", func(_ *testing.T, f *cleanFix) { zzPressure(f, false) }},
		{"step off", func(t *testing.T, f *cleanFix) {
			if err := f.s.SetCfg("clean_pressure_drop_deps", "off"); err != nil {
				t.Fatal(err)
			}
		}},
		{"reserved", func(t *testing.T, f *cleanFix) {
			if err := f.s.SetMeta(reservePrefix+"T-0001", "an outside owner finishes it"); err != nil {
				t.Fatal(err)
			}
		}},
		{"live", func(t *testing.T, f *cleanFix) {
			f.exec(t, `UPDATE tasks SET status='blocked'`)
			if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Working}); err != nil {
				t.Fatal(err)
			}
		}},
		{"held", func(t *testing.T, f *cleanFix) {
			f.exec(t, `UPDATE tasks SET status='blocked'`)
			if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Held}); err != nil {
				t.Fatal(err)
			}
		}},
		{"in progress", func(t *testing.T, f *cleanFix) { f.exec(t, `UPDATE tasks SET status='in_progress'`) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, paths := depsFix(t)
			c.setup(t, f)
			rep := f.clean(t, false)
			if got := removedPaths(rep, cleanDeps); len(got) != 0 || !exists(paths["node_modules"]) || !exists(paths["next"]) {
				t.Fatalf("removed %v", got)
			}
		})
	}
}

// One alert per pressure episode: a second clean under pressure stays quiet, a clean without pressure ends the episode.
func TestCleanPressureAlertOnce(t *testing.T) {
	f := newCleanFix(t)
	alerts := func() int {
		b, _ := os.ReadFile(f.r.Env.AlertLog())
		return strings.Count(string(b), pressureTitle+":")
	}
	zzPressure(f, true)
	f.clean(t, true)
	if n := alerts(); n != 0 {
		t.Fatalf("a dry run alerted %d times", n)
	}
	f.exec(t, `UPDATE tasks SET status='doing'`)
	f.clean(t, false)
	b, _ := os.ReadFile(f.r.Env.AlertLog())
	if alerts() != 1 || !strings.Contains(string(b), "10 GB free") || !strings.Contains(string(b), "1 worktrees: task is doing") {
		t.Fatalf("alert log:\n%s", b)
	}
	f.clean(t, false)
	if n := alerts(); n != 1 {
		t.Fatalf("alerted %d times in one episode", n)
	}
	zzPressure(f, false)
	f.clean(t, false)
	zzPressure(f, true)
	f.clean(t, false)
	if n := alerts(); n != 2 {
		t.Fatalf("a new episode alerted %d times in all, want 2", n)
	}
}

// A build directory stays when git cannot answer or tracks a file inside it, even when it says the path is ignored.
func TestCleanPressureDepRegenerableFailsClosed(t *testing.T) {
	r := &Runner{}
	for _, c := range []struct {
		ignoreRC, lsRC int
		ls, want       string
	}{
		{0, 0, "", ""},
		{1, 0, "", "not ignored by git"},
		{128, 0, "", "git check-ignore failed"},
		{0, 0, "build/x\x00", "git tracks files inside"},
		{0, 128, "", "git ls-files failed"},
	} {
		r.Tools.Git = func(_ string, args ...string) (int, string, string) {
			if args[0] == "check-ignore" {
				return c.ignoreRC, "", "fatal"
			}
			return c.lsRC, c.ls, "fatal"
		}
		if got := r.depRegenerable("/zz", "build"); !strings.HasPrefix(got, c.want) || (c.want == "") != (got == "") {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// earlyDisk pins the disk of the worktrees to the used percent that used() returns on each reading.
func earlyDisk(f *cleanFix, used func() int) {
	f.r.DiskFree = func(string) (uint64, uint64, error) { return 1000 << 30, uint64(100-used()) * 10 << 30, nil }
}

// earlyIdle makes the task todo and idle for ago: the task, and every file of its worktree.
func earlyIdle(t *testing.T, f *cleanFix, ago time.Duration) {
	t.Helper()
	f.exec(t, `UPDATE tasks SET status='todo'`)
	f.setUpdated(t, ago)
	f.touch(t, time.Now().Add(-ago))
}

// earlyXcodeFix adds a DerivedData folder (3 MB) and a simulator clone (2 MB) of T-0001 to the idle fixture, on a
// pretend macOS; a fake simctl lists and deletes the clone.
func earlyXcodeFix(t *testing.T, f *cleanFix, age time.Duration) (dd, simData string) {
	t.Helper()
	zzDarwin(t)
	dd = filepath.Join(f.r.Env.UserHome, "Library", "Developer", "Xcode", "DerivedData", "App-abc")
	zzWrite(t, filepath.Join(dd, "info.plist"), "<key>WorkspacePath</key><string>"+f.wt+"/App.xcworkspace</string>")
	zzWrite(t, filepath.Join(dd, "Build", "x"), strings.Repeat("d", 3<<20))
	simData = filepath.Join(f.r.Env.UserHome, "Library", "Developer", "CoreSimulator", "Devices", "AAA", "data")
	zzWrite(t, filepath.Join(simData, "x"), strings.Repeat("s", 2<<20))
	at := time.Now().Add(-age)
	for _, root := range []string{dd, simData} {
		_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, at, at) })
	}
	sh := f.r.Tools.Sh
	f.r.Tools.Sh = func(dir string, timeout time.Duration, env []string, argv ...string) (int, string) {
		if len(argv) > 0 && argv[0] == "lsof" {
			return 0, ""
		}
		if len(argv) < 3 || argv[0] != "xcrun" {
			return sh(dir, timeout, env, argv...)
		}
		switch argv[2] {
		case "list":
			if !exists(simData) {
				return 0, `{"devices":{}}`
			}
			return 0, `{"devices":{"r":[{"name":"clone T-0001","udid":"AAA","state":"Shutdown","dataPath":"` + simData + `"}]}}`
		case "delete":
			if argv[3] == "AAA" {
				_ = os.RemoveAll(simData)
			}
		}
		return 0, ""
	}
	return dd, simData
}

func TestEarlyPressureReclaimsDerivedAndSimulatorsFirst(t *testing.T) {
	f := newCleanFix(t)
	earlyIdle(t, f, 2*time.Hour)
	dd, sim := earlyXcodeFix(t, f, 2*time.Hour)
	earlyDisk(f, func() int { // under disk_trim_pct 80 only once both are gone
		switch {
		case exists(dd):
			return 84
		case exists(sim):
			return 82
		}
		return 70
	})
	rep := f.clean(t, false)
	if exists(dd) || exists(sim) || !exists(filepath.Join(f.wt, "a.txt")) {
		t.Fatalf("derived %v, simulator %v, worktree kept %v; removed %+v kept %+v", exists(dd), exists(sim),
			exists(filepath.Join(f.wt, "a.txt")), rep.Removed, rep.Kept)
	}
	var kinds []string
	for _, x := range rep.Removed {
		kinds = append(kinds, x.Kind)
		if !strings.Contains(x.Reason, "disk pressure") || x.Bytes < 2<<20 {
			t.Errorf("removed %+v: want the reason disk pressure and its size", x)
		}
	}
	if !slices.Equal(kinds, []string{cleanDerived, cleanSim}) { // the larger first
		t.Fatalf("removed kinds %v, want derived data then simulators", kinds)
	}
	var out strings.Builder
	rep.Print(&out)
	if !strings.Contains(out.String(), "early disk pressure") {
		t.Errorf("report: %s", out.String())
	}
}

func TestEarlyPressureAtticsIdleWorktreeUnderADay(t *testing.T) {
	f := newCleanFix(t)
	earlyIdle(t, f, 2*time.Hour)
	earlyDisk(f, func() int {
		if exists(f.wt) {
			return 83
		}
		return 70
	})
	rep := f.clean(t, false)
	if exists(f.wt) || len(f.attic(t)) == 0 {
		t.Fatalf("worktree there %v, attic %v; removed %+v kept %+v", exists(f.wt), f.attic(t), rep.Removed, rep.Kept)
	}
	if len(rep.Removed) != 1 || rep.Removed[0].Kind != cleanAttic || !strings.Contains(rep.Removed[0].Reason, "disk pressure") ||
		rep.Removed[0].Bytes <= 0 {
		t.Fatalf("removed %+v", rep.Removed)
	}
}

func TestEarlyPressureKeepsActiveReservedAndRecent(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"active run", "a run of the task is working"},
		{"reserved", "reserved for an outside owner"},
		{"recent", "written in the last 30 minutes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanFix(t)
			earlyIdle(t, f, 2*time.Hour)
			dd, sim := earlyXcodeFix(t, f, 2*time.Hour)
			earlyDisk(f, func() int { return 83 })
			switch c.name {
			case "active run":
				if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Working, Worktree: f.wt, Base: "main"}); err != nil {
					t.Fatal(err)
				}
			case "reserved":
				if err := f.s.SetMeta(reservePrefix+"T-0001", "an outside owner finishes it"); err != nil {
					t.Fatal(err)
				}
			case "recent":
				f.touch(t, time.Now().Add(-5*time.Minute))
				at := time.Now().Add(-5 * time.Minute)
				for _, p := range []string{dd, sim} {
					_ = filepath.WalkDir(p, func(q string, _ os.DirEntry, _ error) error { return os.Chtimes(q, at, at) })
				}
			}
			rep := f.clean(t, false)
			if !exists(filepath.Join(f.wt, "a.txt")) || !exists(dd) || !exists(sim) || len(rep.Removed) != 0 {
				t.Fatalf("removed %+v", rep.Removed)
			}
			if !slices.ContainsFunc(rep.Kept, func(x CleanItem) bool { return strings.Contains(x.Reason, c.want) }) {
				t.Fatalf("kept %+v, want reason %q", rep.Kept, c.want)
			}
		})
	}
}

func TestEarlyPressureNothingBelowLevel(t *testing.T) {
	f := newCleanFix(t)
	earlyIdle(t, f, 2*time.Hour)
	dd, sim := earlyXcodeFix(t, f, 2*time.Hour)
	earlyDisk(f, func() int { return 79 })
	rep := f.clean(t, false)
	if !exists(filepath.Join(f.wt, "a.txt")) || !exists(dd) || !exists(sim) || len(rep.Removed) != 0 {
		t.Fatalf("removed %+v", rep.Removed)
	}
}
