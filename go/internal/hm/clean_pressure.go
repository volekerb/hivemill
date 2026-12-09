package hm

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/kit/clean/fsx"
	"factory/go/internal/shlex"
)

// Disk pressure: when the filesystem that holds the task worktrees has less than clean_pressure_free_gb free or is at
// clean_pressure_pct used or more, ended tasks keep their worktrees only clean_pressure_age_h (instead of
// worktree_keep_h and clean_attic_after_d), and, while the disk is still under pressure after that, the regenerable
// build directories of idle (todo or blocked) tasks are dropped (clean_pressure_drop_deps). The owner gets one alert
// per pressure episode. Every check fails closed: a disk that cannot be measured is no pressure.

const (
	cleanDeps        = "deps"                   // a gitignored build directory of an idle task's worktree
	pressureAlertKey = "clean_pressure_alert"   // set while a pressure episode has been alerted
	pressureTitle    = "hivemill disk pressure" // the alert title
	depsMaxDepth     = 5                        // how deep under a worktree build directories are looked for
)

// depDirNames are the build directories a package manager or build rebuilds: dropped only when git ignores them and
// tracks nothing inside.
var depDirNames = map[string]bool{"node_modules": true, ".next": true, "DerivedData": true, "dist": true, "build": true}

// diskState is the disk that holds the worktrees, as one clean saw it.
type diskState struct {
	Path     string
	FreeGB   int // -1 = unknown
	UsedPct  int // -1 = unknown
	Pressure bool
	Why      string // which threshold put it under pressure
}

// DiskPressure is one machine whose disk was under pressure when clean weighed its ended worktrees: this machine's
// disk of the worktrees, or the user home of a clone-mode machine.
type DiskPressure struct {
	Machine string `json:"machine"`
	FreeGB  int    `json:"free_gb"`  // -1 = unknown
	UsedPct int    `json:"used_pct"` // -1 = unknown
	Why     string `json:"why"`
	Hours   int    `json:"age_h"` // ended worktrees go after this many hours
}

func (p DiskPressure) String() string {
	free, used := "unknown", "unknown"
	if p.FreeGB >= 0 {
		free = strconv.Itoa(p.FreeGB)
	}
	if p.UsedPct >= 0 {
		used = strconv.Itoa(p.UsedPct) + "%"
	}
	return fmt.Sprintf("disk pressure on %s: %s GB free, %s used (%s): ended worktrees go after %d hours",
		p.Machine, free, used, p.Why, p.Hours)
}

// pressureWhy names the thresholds a disk with free bytes and pct used crosses; empty when none does.
func (r *Runner) pressureWhy(free uint64, pct int) string {
	var why []string
	if gb, ok := r.pressureLimit("clean_pressure_free_gb"); ok && free < uint64(gb)<<30 {
		why = append(why, fmt.Sprintf("below clean_pressure_free_gb %d GB free", gb))
	}
	if limit, ok := r.pressureLimit("clean_pressure_pct"); ok && pct >= limit {
		why = append(why, fmt.Sprintf("at or above clean_pressure_pct %d%% used", limit))
	}
	return strings.Join(why, "; ")
}

// machinePressure is the report entry of a disk under pressure.
func (r *Runner) machinePressure(machine string, d diskState) DiskPressure {
	return DiskPressure{Machine: machine, FreeGB: d.FreeGB, UsedPct: d.UsedPct, Why: d.Why,
		Hours: max(0, cfgInt(r.Store, "clean_pressure_age_h"))}
}

// probeDisk reads the disk of a clone-mode machine's user home with placement's probe over ssh, with a marker that
// never matches, so it writes nothing there. An unreachable machine, or a disk of no size, is no pressure.
func (r *Runner) probeDisk(machine string) diskState {
	d := diskState{FreeGB: -1, UsedPct: -1}
	rc, out, _ := r.rsh(machine, "", 30*time.Second, "sh -c "+shlex.Quote(probeScript)+" sh /nonexistent -")
	if rc != 0 {
		return d
	}
	p := ParseProbe(out)
	if p.DiskFreeKB < 0 || p.DiskPct < 0 {
		return d
	}
	d.FreeGB, d.UsedPct = int(p.DiskFreeKB>>20), p.DiskPct
	d.Why = r.pressureWhy(uint64(p.DiskFreeKB)<<10, p.DiskPct)
	d.Pressure = d.Why != ""
	return d
}

// worktreeFS is the directory whose filesystem holds the task worktrees: <home>/worktrees, else the home.
func (r *Runner) worktreeFS() string {
	dir := filepath.Join(r.Env.Home, "worktrees")
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return r.Env.Home
}

// pressureLimit is a pressure threshold from config; off or 0 turns that threshold off.
func (r *Runner) pressureLimit(key string) (int, bool) {
	if v := strings.TrimSpace(r.Store.Cfg(key)); v == "off" || v == "0" {
		return 0, false
	}
	n := cfgInt(r.Store, key)
	return n, n > 0
}

// pressureAge is how long an ended task keeps its worktree under disk pressure.
func (r *Runner) pressureAge() time.Duration {
	return time.Duration(max(0, cfgInt(r.Store, "clean_pressure_age_h"))) * time.Hour
}

// measureDisk reads the disk of the worktrees. An unreadable disk is reported and is no pressure.
func (r *Runner) measureDisk() (diskState, error) {
	d := diskState{Path: r.worktreeFS(), FreeGB: -1, UsedPct: -1}
	total, free, err := r.diskUse(d.Path)
	if err != nil {
		return d, err
	}
	if total == 0 {
		return d, fmt.Errorf("disk of %s reports no size", d.Path)
	}
	d.FreeGB, d.UsedPct = int(free>>30), usedPct(total, free)
	d.Why = r.pressureWhy(free, d.UsedPct)
	d.Pressure = d.Why != ""
	return d, nil
}

// keepAge is how long an ended task keeps its worktree, and how the kept reason names that limit.
func (r *Runner) keepAge(pressure bool) (time.Duration, string) {
	hours := cfgInt(r.Store, "worktree_keep_h")
	keep, why := time.Duration(hours)*time.Hour, fmt.Sprintf("less than %d hours ago", hours)
	if p := r.pressureAge(); pressure && p < keep {
		keep, why = p, fmt.Sprintf("less than %d hours ago (disk pressure)", cfgInt(r.Store, "clean_pressure_age_h"))
	}
	return keep, why
}

// dropDeps is the second step under pressure: while the disk is still under pressure, the gitignored build
// directories of worktrees whose task is todo or blocked, has no active run, is not reserved and has no process inside.
func (r *Runner) dropDeps(ctx context.Context, rep *CleanReport) {
	if !rep.DiskPressure || strings.TrimSpace(r.Store.Cfg("clean_pressure_drop_deps")) == "off" {
		return
	}
	if d, err := r.measureDisk(); err != nil || !d.Pressure {
		return // relieved, or unknown: nothing more goes
	}
	dir := r.worktreeFS()
	if dir == r.Env.Home {
		return // no worktrees directory
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		rep.Errors = append(rep.Errors, "deps: "+err.Error())
		return
	}
	for _, e := range ents {
		m := worktreeName.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if r.dropWorktreeDeps(filepath.Join(dir, e.Name()), m[1], m[2], rep) && !rep.DryRun {
			if d, err := r.measureDisk(); err != nil || !d.Pressure {
				return
			}
		}
	}
}

// dropWorktreeDeps drops the build directories of one idle task's worktree with the task lock held, so no run of the
// task starts meanwhile. It reports whether anything was removed.
func (r *Runner) dropWorktreeDeps(wt, goal, id string, rep *CleanReport) bool {
	keep := func(why string) { rep.Kept = append(rep.Kept, CleanItem{Kind: cleanDeps, Path: wt, Reason: why}) }
	idle := func(status string) bool { return status == "todo" || status == "blocked" }
	if status, _, err := r.Store.TaskState(id); err != nil || !idle(status) {
		return false // ended tasks are the first step's; the others work in it
	}
	l := r.lock(id, false)
	if l == nil {
		keep("the task is locked by another hivemill process")
		return false
	}
	defer l.Close()
	t, err := r.Store.Task(id)
	if err != nil || t.Goal != goal {
		keep("no task " + id + " of " + goal + " in the factory DB")
		return false
	}
	status, _, err := r.Store.TaskState(id)
	if err != nil || !idle(status) {
		return false
	}
	run, err := r.Store.Run(id)
	if err != nil {
		keep("run: " + err.Error())
		return false
	}
	if run != nil && !slices.Contains([]string{Merged, Failed, Reverted, Cancelled, Evaluated}, run.State) {
		keep("a run of the task is " + run.State) // only an ended run leaves the worktree idle
		return false
	}
	if why := r.reservedWork(id); why != "" {
		keep(why)
		return false
	}
	if fi, err := os.Lstat(filepath.Join(wt, ".git")); err != nil || fi.Mode()&fs.ModeSymlink != 0 {
		keep("not a git worktree: no .git")
		return false
	}
	if why := r.cwdBusy(wt); why != "" {
		keep(why)
		return false
	}
	root, err := fsx.OpenRoot(wt)
	if err != nil {
		keep("cannot open: " + err.Error())
		return false
	}
	defer root.Close()
	var dirs []string
	err = fsx.Walk(root, ".", func(e fsx.Entry) error {
		if e.Rel == "." {
			return nil
		}
		if e.Skipped != "" || e.IsSymlink || !e.Info.IsDir() {
			return nil
		}
		name := filepath.Base(e.Rel)
		switch {
		case name == ".git":
			return fs.SkipDir
		case depDirNames[name]:
			dirs = append(dirs, e.Rel)
			return fs.SkipDir
		case strings.Count(e.Rel, "/")+1 >= depsMaxDepth:
			return fs.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(wt, e.Rel, ".git")); err == nil {
			return fs.SkipDir // a nested repository answers to its own git
		}
		return nil
	})
	if err != nil {
		keep("cannot list: " + err.Error())
		return false
	}
	removed := false
	for _, rel := range dirs {
		path := filepath.Join(wt, rel)
		if why := r.depRegenerable(wt, rel); why != "" {
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanDeps, Path: path, Reason: why})
			continue
		}
		size, err := fsx.Size(root, rel)
		if err != nil {
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanDeps, Path: path, Reason: "cannot measure: " + err.Error()})
			continue
		}
		item := CleanItem{Kind: cleanDeps, Path: path, Bytes: size.Bytes, Reason: "gitignored build directory of a " + status + " task (disk pressure)"}
		if rep.DryRun {
			rep.Removed = append(rep.Removed, item)
			continue
		}
		ident, err := root.Identity(rel)
		if err == nil {
			makeWritable(path)
			_, err = fsx.Remove(root, rel, ident)
		}
		if err != nil {
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanDeps, Path: path, Reason: "remove: " + err.Error()})
			continue
		}
		rep.Removed = append(rep.Removed, item)
		removed = true
	}
	return removed
}

// depRegenerable says why the build directory rel of worktree wt must stay ("" = git ignores it and tracks nothing
// inside it). Any git error keeps it.
func (r *Runner) depRegenerable(wt, rel string) string {
	switch rc, _, errs := r.Tools.Git(wt, "check-ignore", "-q", "--", rel+"/"); rc {
	case 0:
	case 1:
		return "not ignored by git"
	default:
		return "git check-ignore failed: " + firstLine(errs)
	}
	rc, out, errs := r.Tools.Git(wt, "ls-files", "-z", "--", rel)
	if rc != 0 {
		return "git ls-files failed: " + firstLine(errs)
	}
	if out != "" {
		return "git tracks files inside"
	}
	return ""
}

// pressureAlert tells the owner once per pressure episode: the free space before and after, what was freed and what
// was kept and why. A clean that sees no pressure ends the episode.
func (r *Runner) pressureAlert(rep *CleanReport, before diskState) {
	if rep.DryRun || before.FreeGB < 0 {
		return
	}
	if !before.Pressure {
		if r.Store.Meta(pressureAlertKey) != "" {
			_ = r.Store.SetMeta(pressureAlertKey, "")
		}
		return
	}
	if r.Store.Meta(pressureAlertKey) != "" {
		return
	}
	after, err := r.measureDisk()
	now := "unknown"
	if err == nil {
		now = fmt.Sprintf("%d GB", after.FreeGB)
	}
	var freed []string
	for _, k := range cleanKinds {
		if mb := rep.MB(k); mb > 0 {
			freed = append(freed, fmt.Sprintf("%s %d MB (%d)", k, mb, rep.count(k)))
		}
	}
	if len(freed) == 0 {
		freed = []string{"nothing"}
	}
	counts := map[string]int{}
	for _, x := range rep.Kept {
		if x.Kind == cleanWorktrees || x.Kind == cleanDeps || x.Kind == cleanAttic {
			counts[x.Kind+": "+x.Reason]++
		}
	}
	reasons := make([]string, 0, len(counts))
	for why := range counts {
		reasons = append(reasons, why)
	}
	slices.SortFunc(reasons, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	var kept []string
	for i, why := range reasons {
		if i == 8 {
			kept = append(kept, fmt.Sprintf("%d more reasons", len(reasons)-i))
			break
		}
		kept = append(kept, fmt.Sprintf("%d %s", counts[why], why))
	}
	if len(kept) == 0 {
		kept = []string{"nothing"}
	}
	text := fmt.Sprintf("%s: %d GB free, %d%% used on the disk of %s; ended worktrees now go after %d h. Freed: %s. Now %s free. Kept: %s. See `hivemill clean --dry-run`.",
		r.Machine(), before.FreeGB, before.UsedPct, before.Path, cfgInt(r.Store, "clean_pressure_age_h"),
		strings.Join(freed, ", "), now, strings.Join(kept, "; "))
	if _, err := r.Alert(pressureTitle, text); err != nil {
		r.printf("clean: pressure alert: %v\n", err) // not marked: the next clean tries again
		return
	}
	_ = r.Store.SetMeta(pressureAlertKey, time.Now().UTC().Format(time.RFC3339))
}
