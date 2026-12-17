package hm

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"factory/go/internal/kit/clean/fsx"
	"factory/go/internal/shlex"
)

// `hivemill clean` (and the daemon, every clean_every_min) frees disk space without an agent: task worktrees of
// finished tasks (dirty or unmerged ones are saved to the attic first) and of blocked, in_review or todo tasks idle for
// clean_stale_days (always saved to the attic first, branch kept), Go build caches over go_cache_max_gb or idle on
// a full disk, temp leftovers (and, on a temp filesystem over clean_tmp_pressure_pct, known idle build/test leftovers), Xcode DerivedData and simulator
// clones of removed worktrees, old Maestro output, and old session transcripts (gzipped, never deleted). The other session machines get the same through the DB-free `hivemill local clean`.
// Every check fails closed: what cannot be read is kept, with the reason.

const (
	cleanWorktrees   = "worktrees"
	cleanGoCache     = "gocache"
	cleanTranscripts = "transcripts"
	cleanAttic       = "attic" // a worktree saved to the attic and removed, or an expired attic entry
	cleanTmp         = "tmp"
	cleanDerived     = "deriveddata"
	cleanSim         = "simulators"
	cleanMaestro     = "maestro"
	// cleanDeps (clean_pressure.go): gitignored build directories of idle tasks under disk pressure

	goCacheIdle = 7 * 24 * time.Hour
	// goCacheTrimKeep: the age trim never removes a build cache entry used more recently. Go refreshes the mtime of an
	// entry it uses at most once an hour, so a running build only misses entries it has not used for a day.
	goCacheTrimKeep = 24 * time.Hour
	atticKeep       = 60 * 24 * time.Hour
	tmpIdle         = 3 * time.Hour
	tmpPressIdle    = 2 * time.Hour       // on a temp filesystem under pressure
	tmpScratchIdle  = 24 * time.Hour      // hivemill-* dirs and session scratch dirs
	unknownWtIdle   = 14 * 24 * time.Hour // an entry of worktrees/ that is no task worktree
	tmpWarnPct      = 90
	userCacheIdle   = 7 * 24 * time.Hour
	maestroKeep     = 7 * 24 * time.Hour
	diskWarnPct     = 85
	diskUsageMeta   = "disk_usage"         // what the last clean saw, for `hivemill health`
	cleanStartMeta  = "clean_daemon_start" // unix seconds the daemon's clean loop started, for the never-cleaned alert
	cleanRunMeta    = "clean_runs"         // per machine: when its clean last succeeded and its last error, for `hivemill health`
	cleanStaleN     = 3                    // intervals without a successful clean before health alerts
	// the spec for a session machine is one command argument (128 KiB at most), so its lists are bounded
	specTasks = 2000
	specAttic = 200
)

var cleanKinds = []string{cleanWorktrees, cleanGoCache, cleanTranscripts, cleanAttic, cleanTmp, cleanDerived, cleanSim, cleanMaestro,
	cleanDeps}

// CleanItem is one thing clean removed (or would remove), or kept for Reason.
type CleanItem struct {
	Kind, Path, Reason string
	Bytes              int64 // freed; for a transcript in a dry run, its whole size
}

// CleanReport is the outcome of one clean.
type CleanReport struct {
	DryRun  bool
	early   string // early disk pressure (clean_pressure.go): the reason an early reclaim names; "" = the ordinary pass
	noLock  bool   // branches audit: a dry run that only probes the task lock, so a run or a pass does not find its task busy
	Removed []CleanItem
	Kept    []CleanItem
	Errors  []string
	Skipped []string // session machines that could not be cleaned, and why
	Absent  []string // attic call: worktree names that are not on the machine
	Disks   []MachineDisk
	Tmp     []TmpUse // the temp filesystems
	// TmpSessions are the largest session directories of the Claude session temp folder, with their largest children.
	TmpSessions []TmpSession `json:",omitempty"`
	// Sizes is the size in MB per category of each machine whose disk is above diskWarnPct.
	Sizes map[string]map[string]int64
	// Usage is the full measure of each machine: in a dry run of every machine, otherwise of those above diskWarnPct.
	Usage map[string]*MachineUsage `json:",omitempty"`
	// DiskPressure: the disk of the worktrees was under pressure when the clean started (clean_pressure.go).
	DiskPressure bool
	FreeGB       int // free GB on that disk when the clean started; -1 = unknown
	// Pressure lists each machine whose disk was under pressure when its ended worktrees were weighed, and why.
	Pressure []DiskPressure `json:",omitempty"`
}

// MachineDisk is the disk use of one machine: of the factory home on this one, of the user home on a session machine.
type MachineDisk struct {
	Machine string `json:"machine"`
	UsedPct int    `json:"disk_used_pct"` // -1 = unreadable
}

// TmpUse is the use of the filesystem of one temp directory.
type TmpUse struct {
	Machine string `json:"machine"`
	Path    string `json:"path"`
	UsedPct int    `json:"used_pct"` // -1 = unreadable
}

func (u TmpUse) String() string {
	pct := "unknown"
	if u.UsedPct >= 0 {
		pct = strconv.Itoa(u.UsedPct) + "%"
	}
	return fmt.Sprintf("temp used on %s %s: %s", u.Machine, u.Path, pct)
}

// MB is the megabytes freed in one category.
func (c *CleanReport) MB(kind string) int64 {
	var n int64
	for _, x := range c.Removed {
		if x.Kind == kind {
			n += x.Bytes
		}
	}
	return n >> 20
}

func (c *CleanReport) count(kind string) (n int) {
	for _, x := range c.Removed {
		if x.Kind == kind {
			n++
		}
	}
	return n
}

// Print writes the report for the terminal.
func (c *CleanReport) Print(w io.Writer) {
	verb := "removed"
	if c.DryRun {
		verb = "would remove"
	}
	for _, x := range c.Removed {
		v := verb
		if x.Kind == cleanTranscripts {
			v = "gzipped"
			if c.DryRun {
				v = "would gzip"
			}
		}
		why := ""
		if x.Reason != "" {
			why = ": " + x.Reason
		}
		fmt.Fprintf(w, "%s %s %s (%d MB)%s\n", v, x.Kind, x.Path, x.Bytes>>20, why)
	}
	for _, x := range c.Kept {
		fmt.Fprintf(w, "kept %s %s: %s\n", x.Kind, x.Path, x.Reason)
	}
	for _, e := range c.Errors {
		fmt.Fprintf(w, "error: %s\n", e)
	}
	for _, s := range c.Skipped {
		fmt.Fprintf(w, "not cleaned: %s\n", s)
	}
	for _, d := range c.Disks {
		if d.UsedPct < 0 {
			fmt.Fprintf(w, "disk used on %s: unknown\n", d.Machine)
		} else {
			fmt.Fprintf(w, "disk used on %s: %d%%\n", d.Machine, d.UsedPct)
		}
	}
	for _, u := range c.Tmp {
		fmt.Fprintln(w, u)
	}
	for _, s := range c.TmpSessions {
		s.lines(w)
	}
	if c.FreeGB >= 0 {
		fmt.Fprintf(w, "disk pressure: %t (%d GB free at the start)\n", c.DiskPressure, c.FreeGB)
	} else {
		fmt.Fprintln(w, "disk pressure: unknown")
	}
	for _, p := range c.Pressure {
		fmt.Fprintln(w, p)
	}
	c.printUsage(w)
	freed := "freed"
	if c.DryRun {
		freed = "to free"
	}
	totals := make([]string, len(cleanKinds))
	for i, k := range cleanKinds {
		totals[i] = fmt.Sprintf("%s %d", k, c.MB(k))
	}
	fmt.Fprintf(w, "MB %s: %s\n", freed, strings.Join(totals, ", "))
}

// Clean runs every category once. A dry run changes nothing and writes no event. Only one clean runs at a time.
func (r *Runner) Clean(ctx context.Context, dryRun bool, now time.Time) (*CleanReport, error) {
	l := r.lock("clean", false)
	if l == nil {
		return nil, fmt.Errorf("%w: another clean is running", ErrRefused)
	}
	defer l.Close()
	rep := &CleanReport{DryRun: dryRun}
	disk, err := r.measureDisk()
	if err != nil {
		rep.Errors = append(rep.Errors, "disk of the worktrees: "+err.Error())
	}
	rep.DiskPressure, rep.FreeGB = disk.Pressure, disk.FreeGB
	if disk.Pressure {
		rep.Pressure = append(rep.Pressure, r.machinePressure(r.Machine(), disk))
	}
	if err := r.cleanWorktreeDirs(ctx, rep, now); err != nil {
		rep.Errors = append(rep.Errors, "worktrees: "+err.Error())
	}
	r.expireAttic(rep, now)
	ended, err := r.endedTasks(now)
	if err != nil {
		rep.Errors = append(rep.Errors, "ended tasks: "+err.Error())
	}
	spec := r.machineSpec(dryRun, ended)
	if dryRun { // the worktrees a clean would remove count as gone
		for _, x := range rep.Removed {
			if x.Kind == cleanWorktrees || x.Kind == cleanAttic {
				spec.Gone = append(spec.Gone, filepath.Base(x.Path))
			}
		}
	}
	r.cleanHere(ctx, spec, r.gateHere, rep, now)
	if !dryRun && ctx.Err() == nil {
		var lerr error
		if len(rep.Errors) > 0 {
			lerr = errors.New(rep.Errors[0])
		}
		r.recordCleanRun(r.Machine(), now, lerr)
	}
	for i := range rep.Tmp {
		rep.Tmp[i].Machine = r.Machine()
	}
	for i := range rep.TmpSessions {
		rep.TmpSessions[i].Machine = r.Machine()
	}
	if err := r.cleanOldTranscripts(ctx, rep, now); err != nil {
		rep.Errors = append(rep.Errors, "transcripts: "+err.Error())
	}
	r.earlyReclaim(ctx, rep, now)
	r.dropDeps(ctx, rep)
	if !dryRun && ctx.Err() != nil { // a clean cut short is not done: the next one is due at once
		return rep, ctx.Err()
	}
	r.cleanMachines(ctx, dryRun, ended, rep, now)
	if !dryRun && ctx.Err() != nil {
		return rep, ctx.Err()
	}
	rep.Disks = r.diskPerMachine() // after the removals
	if dryRun {
		rep.usage(r.Machine(), r.measureUsage(r.repoPaths()))
		return rep, nil
	}
	r.recordDiskUsage(rep)
	r.pressureAlert(rep, disk)
	_ = r.Store.SetMeta("cleaned", strconv.FormatInt(now.Unix(), 10))
	data := map[string]any{"gocaches": rep.count(cleanGoCache), "kept": len(rep.Kept), "errors": rep.Errors,
		"not_cleaned": rep.Skipped, "disks": rep.Disks, "tmp_used": rep.Tmp, "disk_pressure": rep.DiskPressure,
		"free_gb": rep.FreeGB, "pressure": rep.Pressure}
	for _, k := range cleanKinds {
		data[k+"_mb"] = rep.MB(k)
		if k != cleanGoCache {
			data[k] = rep.count(k)
		}
	}
	return rep, r.Log.Emit("clean.done", nil, Event{Data: data})
}

// CleanDue reports whether clean_every_min has passed since the last clean (0 or off: never).
func (r *Runner) CleanDue(now time.Time) bool {
	if v := strings.TrimSpace(r.Store.Cfg("clean_every_min")); v == "off" || v == "0" {
		return false
	}
	last, err := strconv.ParseInt(r.Store.Meta("cleaned"), 10, 64)
	return err != nil || now.Sub(time.Unix(last, 0)) >= time.Duration(cfgInt(r.Store, "clean_every_min"))*time.Minute
}

// keepClean runs the daemon's clean beside the passes: removing many worktrees must not stall the pass loop.
func (r *Runner) keepClean(ctx context.Context) {
	for first := true; ; first = false {
		now := time.Now()
		if v := strings.TrimSpace(r.Store.Cfg("clean_every_min")); first || v == "off" || v == "0" {
			// the never-cleaned clock runs from the daemon start, or from when clean was switched on
			_ = r.Store.SetMeta(cleanStartMeta, strconv.FormatInt(now.Unix(), 10))
		}
		if r.CleanDue(now) {
			if _, err := r.Clean(ctx, false, now); err != nil && !errors.Is(err, ErrRefused) && ctx.Err() == nil {
				r.printf("clean: %v\n", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

var worktreeName = regexp.MustCompile(`^(G-\d+)-(T-\d+)$`)

func (r *Runner) cleanWorktreeDirs(ctx context.Context, rep *CleanReport, now time.Time) error {
	dir, err := filepath.EvalSymlinks(filepath.Join(r.Env.Home, "worktrees"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var inUsePaths []string
	inUseWhy, scanned := "", false
	busy := func() ([]string, string) { // the processes are scanned once, when the first old unknown entry needs it
		if !scanned {
			scanned = true
			inUsePaths, inUseWhy = r.inUse()
		}
		return inUsePaths, inUseWhy
	}
	for _, e := range ents {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m := worktreeName.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			r.cleanUnknownEntry(ctx, root, dir, e, busy, rep, now)
			continue
		}
		r.cleanWorktree(root, filepath.Join(dir, e.Name()), m[1], m[2], rep, now)
	}
	return nil
}

// cleanUnknownEntry reports one entry of worktrees/ that is no task worktree; busy gives the paths processes use.
func (r *Runner) cleanUnknownEntry(ctx context.Context, root *fsx.Root, dir string, e fs.DirEntry, busy func() ([]string, string), rep *CleanReport, now time.Time) {
	path := filepath.Join(dir, e.Name())
	if strings.HasPrefix(e.Name(), "release-") { // release worktrees and checks of the runner: git registers them
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: path, Reason: "release worktree of the runner"})
		return
	}
	fi, err := os.Lstat(path)
	if err != nil || !(e.IsDir() || e.Type().IsRegular()) {
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: path, Reason: "unknown entry of worktrees/, not a file or directory"})
		return
	}
	if now.Sub(fi.ModTime()) < unknownWtIdle && e.Type().IsRegular() {
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: path,
			Reason: fmt.Sprintf("unknown entry of worktrees/ (%d MB, %d days old), kept: newer than 14 days", fi.Size()>>20, int(now.Sub(fi.ModTime())/(24*time.Hour)))})
		return
	}
	size, err := fsx.Size(root, e.Name())
	if err != nil {
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: path, Reason: "unknown entry of worktrees/, cannot be measured: " + err.Error()})
		return
	}
	newest := fi.ModTime()
	if size.Newest.After(newest) {
		newest = size.Newest
	}
	age := now.Sub(newest)
	desc := fmt.Sprintf("unknown entry of worktrees/ (%d MB, %d days old)", size.Bytes>>20, int(age/(24*time.Hour)))
	keep := func(why string) {
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: path, Reason: desc + ", kept: " + why})
	}
	if age < unknownWtIdle {
		keep("newer than 14 days")
		return
	}
	paths, why := busy()
	if why != "" {
		keep(why)
		return
	}
	if inside(paths, path) {
		keep("a process uses it")
		return
	}
	if ctx.Err() != nil {
		return
	}
	item := CleanItem{Kind: cleanWorktrees, Path: path, Bytes: size.Bytes, Reason: desc + ", removed"}
	if e.IsDir() {
		item.Kind, item.Reason = cleanAttic, desc+", moved to the attic"
		if !rep.DryRun {
			if err := r.atticMove(path, e.Name()); err != nil {
				rep.Errors = append(rep.Errors, "attic "+path+": "+err.Error())
				return
			}
		}
	} else if !rep.DryRun {
		ident, err := root.Identity(e.Name())
		if err == nil {
			_, err = fsx.Remove(root, e.Name(), ident)
		}
		if err != nil {
			rep.Errors = append(rep.Errors, "remove "+path+": "+err.Error())
			return
		}
	}
	rep.Removed = append(rep.Removed, item)
}

// atticMove moves an unknown directory of worktrees/ into the attic as unknown-<name>, never over an earlier entry.
func (r *Runner) atticMove(path, name string) error {
	dir := r.atticDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	dst := filepath.Join(dir, "unknown-"+name)
	for i := 2; exists1(dst); i++ {
		dst = filepath.Join(dir, fmt.Sprintf("unknown-%s-%d", name, i))
	}
	if err := os.Rename(path, dst); err != nil {
		return err
	}
	now := time.Now() // the attic ages an entry from its move, not from the old time of the directory
	return os.Chtimes(dst, now, now)
}

// cleanWorktree decides about one worktree with the task lock held, so no run of the task can start meanwhile.
func (r *Runner) cleanWorktree(root *fsx.Root, wt, goal, id string, rep *CleanReport, now time.Time) {
	keep := func(why string) { r.keepWorktree(rep, wt, why) }
	// the lock of an unfinished task is never taken: its passes must not find it busy (a failed task, or one idle for
	// clean_stale_days, is not in its passes); the walk for the last activity runs before the lock, so a dispatch
	// meanwhile finds the task free
	walked := time.Time{}
	if status, updated, err := r.Store.TaskState(id); err == nil && status != "done" && status != "cancelled" {
		noGit := !exists1(filepath.Join(wt, ".git"))
		if noGit && r.Store.Meta(staleRemoving+filepath.Base(wt)) == "" {
			keep("no .git, task open")
			return
		}
		run, err := r.Store.Run(id)
		if err != nil {
			keep("task is " + status)
			return
		}
		// the rest of a stale removal has no .git to walk: it is finished under the lock, unless a run of the task
		// is on (a dispatch must not find the task busy)
		if noGit && run != nil && (Active(run.State) || run.State == Held) {
			keep("no .git, a run of the task is " + run.State)
			return
		}
		if !noGit && !failedTask(status, run) && rep.early != "" {
			if why, ok := r.earlyCandidate(status, run); !ok {
				keep(why)
				return
			}
		} else if !noGit && !failedTask(status, run) {
			why, ok := r.staleCandidate(status, updated, run, now)
			if !ok {
				r.endStaleRemoval(wt) // the task went on: a later loss of its .git is not a stale removal's rest
				keep(why)
				return
			}
			if walked, err = r.idleSince(wt, updated, run); err != nil {
				keep("task is " + status + ", last activity unknown: " + err.Error())
				return
			}
			if days, limit := idleDays(now, walked), r.staleDays(); days < limit {
				r.endStaleRemoval(wt)
				keep(fmt.Sprintf("task is %s, idle %d days (clean_stale_days %d)", status, days, limit))
				return
			}
		}
	}
	l := r.lock(id, false)
	if l == nil { // passing, so no event
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: wt, Reason: "the task is locked by another hivemill process"})
		return
	}
	if rep.noLock && rep.DryRun {
		l.Close() // only a probe: a run or a pass of the task must not find it busy while the audit reads on
	} else {
		defer l.Close()
	}
	if why := r.reservedWork(id); why != "" {
		keep(why)
		return
	}
	t, err := r.Store.Task(id)
	if err != nil || t.Goal != goal {
		keep("no task " + id + " of " + goal + " in the factory DB")
		return
	}
	status, updated, err := r.Store.TaskState(id)
	if err != nil {
		keep("task state: " + err.Error())
		return
	}
	run, err := r.Store.Run(id)
	if err != nil {
		keep("run: " + err.Error())
		return
	}
	failed := failedTask(status, run)
	open := status != "done" && status != "cancelled"
	if run != nil && (Active(run.State) || open && run.State == Held) {
		keep("a run of the task is " + run.State)
		return
	}
	if r.Store.Meta(staleRemoving+filepath.Base(wt)) != "" && !exists1(filepath.Join(wt, ".git")) {
		r.removeLeftover(root, wt, t.RepoPath, rep, "no .git, the rest of a stale removal (saved to the attic)")
		return
	}
	stale, idle := "", time.Time{} // the stale rule's reason (an open task idle for clean_stale_days) and its last activity
	if rep.early != "" {
		if why, ok := r.earlyCandidate(status, run); !ok {
			keep(why)
			return
		}
		if exists1(filepath.Join(wt, ".git")) {
			var err error
			if idle, err = r.idleSince(wt, updated, run); err != nil {
				keep("task is " + status + ", last activity unknown: " + err.Error())
				return
			}
			if now.Sub(idle) < earlyRecent {
				keep("written in the last 30 minutes")
				return
			}
			stale = fmt.Sprintf("%s: task %s idle %d minutes", rep.early, status, int(now.Sub(idle)/time.Minute))
		}
	} else if open && !failed {
		if why, ok := r.staleCandidate(status, updated, run, now); !ok {
			r.endStaleRemoval(wt)
			keep(why)
			return
		}
		if idle = lastChange(updated, run); walked.IsZero() { // the task changed state since the first look: walk now
			var err error
			if idle, err = r.idleSince(wt, updated, run); err != nil {
				keep("task is " + status + ", last activity unknown: " + err.Error())
				return
			}
		} else if walked.After(idle) {
			idle = walked
		}
		days, limit := idleDays(now, idle), r.staleDays()
		if days < limit {
			r.endStaleRemoval(wt)
			keep(fmt.Sprintf("task is %s, idle %d days (clean_stale_days %d)", status, days, limit))
			return
		}
		stale = fmt.Sprintf("stale: task %s idle %d days (clean_stale_days %d)", status, days, limit)
	}
	aged := stale != ""
	if stale == "" {
		keepFor, keepWhy := r.keepAge(rep.DiskPressure)
		since := parseTS(updated)
		if since.IsZero() {
			keep("unknown time of the last task change: " + updated)
			return
		}
		if now.Sub(since) < keepFor {
			keep(status + " " + keepWhy)
			return
		}
		aged = r.atticAgedUnder(run, updated, now, rep.DiskPressure)
		if failed && !aged {
			if rep.DiskPressure {
				keep("the run failed less than clean_pressure_age_h hours ago (disk pressure)")
			} else {
				keep("the run failed less than clean_attic_after_d days ago")
			}
			return
		}
	}
	fi, err := os.Lstat(filepath.Join(wt, ".git"))
	if errors.Is(err, fs.ErrNotExist) && !open {
		r.removeLeftover(root, wt, t.RepoPath, rep, "no .git, task ended")
		return
	}
	if err != nil {
		keep("not a git worktree: no .git")
		return
	}
	linked := !fi.IsDir() // a `git worktree add` tree; the runner's own are clones with a .git directory
	rc, out, errs := r.Tools.Git(wt, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
	if rc != 0 {
		keep("git status failed: " + firstLine(errs))
		return
	}
	mergedHead, unsaved := "", "uncommitted changes"
	if strings.TrimSpace(out) == "" {
		mergedHead, unsaved = r.worktreeSaved(wt, t, run, linked)
	}
	if unsaved != "" && !aged {
		keep(unsaved)
		return
	}
	if why := r.cwdBusy(wt); why != "" {
		keep(why)
		return
	}
	rel := filepath.Base(wt)
	size, err := fsx.Size(root, rel)
	if err != nil {
		keep("cannot measure: " + err.Error())
		return
	}
	item := CleanItem{Kind: cleanWorktrees, Path: wt, Bytes: size.Bytes}
	if stale != "" && unsaved != "" && strings.TrimSpace(r.Store.Cfg("clean_attic_after_d")) == "off" {
		keep(stale + ", not saved: clean_attic_after_d is off and " + unsaved)
		return
	}
	switch {
	case stale != "" && unsaved != "":
		item.Kind, item.Reason = cleanAttic, stale+", saved to the attic first: "+unsaved
	case stale != "": // the task may still go on: its branch and commits stay
		item.Kind, item.Reason = cleanAttic, stale+", saved to the attic first"
		unsaved = stale
	case unsaved != "":
		item.Kind, item.Reason = cleanAttic, "saved to the attic first: "+unsaved
	}
	if rep.DryRun {
		rep.Removed = append(rep.Removed, item)
		return
	}
	// asked while the clone is still there: it sees the objects of both
	branch := ""
	if mergedHead != "" && strings.HasPrefix(t.Branch, "factory/") && t.Branch != t.Base {
		if rc, tip, _ := r.Tools.Git(t.RepoPath, "rev-parse", "--verify", "-q", "refs/heads/"+t.Branch); rc == 0 {
			if r.contains(wt, mergedHead, strings.TrimSpace(tip)) {
				branch = t.Branch
			}
		}
	}
	// a stale worktree whose removal failed is saved again on the next try only when its work changed: its HEAD,
	// status, diff, refs or newest mtime; a removal that stopped half way changed it by its own deletions, so its
	// tree (marked partial when the failed removal changed it) is not saved over the first save
	fp, fpOK := "", false
	if stale != "" {
		fp, fpOK = r.staleFingerprint(wt, idle)
	}
	// a mark left by a removal that was killed (no failure path cleared it) counts as partial too
	mark := r.Store.Meta(staleRemoving + rel)
	halfRemoved := stale != "" && mark != ""
	if halfRemoved && unsaved != "" && r.Store.Meta(staleSaved+id) != staleNothing && !r.atticHas(id) {
		keep(stale + ", half removed and its attic save is gone")
		return
	}
	if unsaved != "" && !halfRemoved && (!fpOK || fp != r.Store.Meta(staleSaved+id) || !r.atticHas(id)) {
		if err := r.atticSave(wt, id, t.Base, linked); err != nil {
			keep("attic: " + err.Error())
			return
		}
		fp, fpOK = r.staleFingerprint(wt, idle) // the save changes the index (intent-to-add)
		if fpOK {
			_ = r.Store.SetMeta(staleSaved+id, fp)
		}
	}
	if stale != "" && !halfRemoved && !r.atticHas(id) { // nothing to save: a half-done removal needs no attic entry
		_ = r.Store.SetMeta(staleSaved+id, staleNothing)
	}
	if stale != "" && mark != stalePartial { // a removal that stops half way, after .git went, is finished by the next clean
		_ = r.Store.SetMeta(staleRemoving+rel, "1")
	}
	removeFailed := func(why string) {
		if stale != "" && mark != stalePartial && exists1(filepath.Join(wt, ".git")) {
			mark := "" // nothing went: the next try saves again when the work changed
			if now, ok := r.staleFingerprint(wt, idle); halfRemoved || !fpOK || !ok || now != fp {
				mark = stalePartial // the removal's own deletions are no work to save
			}
			_ = r.Store.SetMeta(staleRemoving+rel, mark)
		}
		keep(why)
	}
	if unsaved != "" {
		branch = "" // saved work, and a stale task's branch, stay: the task may go on from it
	}
	// Resolve the exact trust key while the verified directory still exists.
	trustKey, trustErr := cloneTrustPath(r.Env, wt)
	makeWritable(wt) // a read-only directory (a module cache) would stop the removal half way
	if stale != "" {
		// .git goes first, renamed in one step: a removal that stops half way leaves no clone a dispatch would reuse
		// (Clone refuses a directory without .git), nor a half-deleted .git, and the next clean finishes it through
		// the staleRemoving mark
		err := os.Rename(filepath.Join(wt, ".git"), filepath.Join(wt, ".git-stale-removing"))
		var ident fsx.Identity
		if err == nil {
			ident, err = root.Identity(rel)
		}
		if err == nil {
			_, err = staleRemove(root, rel, ident)
		}
		if err != nil {
			removeFailed("remove: " + err.Error())
			return
		}
	} else if linked {
		args := []string{"worktree", "remove", wt}
		if unsaved != "" {
			args = []string{"worktree", "remove", "--force", wt}
		}
		if rc, _, errs := r.Tools.Git(t.RepoPath, args...); rc != 0 {
			removeFailed("git worktree remove: " + firstLine(errs))
			return
		}
	} else {
		ident, err := root.Identity(rel)
		if err == nil {
			_, err = fsx.Remove(root, rel, ident)
		}
		if err != nil {
			removeFailed("remove: " + err.Error())
			return
		}
	}
	rep.Removed = append(rep.Removed, item)
	if trustErr == nil {
		trustErr = updateTrustJSON(filepath.Join(r.Env.UserHome, ".claude.json"), trustKey, false, os.Lstat)
	}
	if trustErr != nil && !errors.Is(trustErr, os.ErrNotExist) {
		rep.Errors = append(rep.Errors, "remove clone trust: "+trustErr.Error())
	}
	_ = r.Store.SetMeta("kept:"+rel, "")
	_ = r.Store.SetMeta(staleRemoving+rel, "")
	_ = r.Store.SetMeta(staleSaved+id, "")
	if t.RepoPath != "" {
		if rc, _, errs := r.Tools.Git(t.RepoPath, "worktree", "prune"); rc != 0 {
			rep.Errors = append(rep.Errors, "git worktree prune in "+t.RepoPath+": "+firstLine(errs))
		}
		if branch != "" { // a checked-out branch is refused by git and stays
			if rc, _, errs := r.Tools.Git(t.RepoPath, "branch", "-D", branch); rc != 0 {
				rep.Errors = append(rep.Errors, "delete branch "+branch+": "+firstLine(errs))
			}
		}
	}
}

// staleStatuses are the open task states whose worktree goes to the attic after clean_stale_days without activity.
var staleStatuses = []string{"blocked", "in_review", "todo"}

// staleDays is clean_stale_days; 0 (or off) turns the stale rule off.
func (r *Runner) staleDays() int {
	if strings.TrimSpace(r.Store.Cfg("clean_stale_days")) == "off" {
		return 0
	}
	return max(0, cfgInt(r.Store, "clean_stale_days"))
}

// staleCandidate says whether an open task may fall under the stale rule, from the DB alone (no lock, no walk): its
// state is one of staleStatuses, no run of it is active or held, and neither the task nor its run changed for
// clean_stale_days. A reserved task is checked after the lock, as for every worktree. When it may not, why is the keep
// line.
func (r *Runner) staleCandidate(status, updated string, run *Run, now time.Time) (why string, ok bool) {
	why = "task is " + status
	days := r.staleDays()
	if days == 0 || !slices.Contains(staleStatuses, status) || run != nil && (Active(run.State) || run.State == Held) {
		return why, false
	}
	if run.cloned() { // the coordinator's mirror of a clone-mode run: its gate and rejudge fetch into it
		return why + ", the mirror of a clone-mode run", false
	}
	last := lastChange(updated, run)
	if last.IsZero() {
		return why, false
	}
	if idle := int(now.Sub(last) / (24 * time.Hour)); idle < days {
		return fmt.Sprintf("%s, idle %d days (clean_stale_days %d)", why, idle, days), false
	}
	return "", true
}

// lastChange is the newest of the task's last change and the times its run records (zero when the task's is unknown).
func lastChange(updated string, run *Run) time.Time {
	last := parseTS(updated)
	if last.IsZero() || run == nil {
		return last
	}
	for _, s := range []string{run.Dispatched, run.Gated, run.Merged, run.Ended, run.IdleSince, run.RoundStart, run.HeldAt} {
		if t := parseTS(s); t.After(last) {
			last = t
		}
	}
	return last
}

// idleSince is the last activity of a task's worktree: the newest of lastChange, the mtime of every file (not
// directory: clean's own removal of build output changes those) in wt, and in its git dir the local refs and their
// logs (a commit, a checkout, a new branch or tag, a stash). A fetch (FETCH_HEAD, remote refs) or an index refresh by
// a reader is no work. Symlinks are not followed; anything unreadable is an error, so the worktree stays.
func (r *Runner) idleSince(wt, updated string, run *Run) (time.Time, error) {
	last := lastChange(updated, run)
	if last.IsZero() {
		return last, errors.New("unknown time of the last task change: " + updated)
	}
	// a linked worktree's git dir is its own part of the repository, whose refs stay when the worktree goes
	gitDir := filepath.Join(wt, ".git")
	// without .git, git would find an enclosing repository and count its activity
	if !exists1(gitDir) {
		return time.Time{}, errors.New("no .git in " + wt)
	}
	if rc, p, _ := r.Tools.Git(wt, "rev-parse", "--absolute-git-dir"); rc == 0 && strings.TrimSpace(p) != "" {
		gitDir = strings.TrimSpace(p)
	}
	newest := func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.ModTime().After(last) {
			last = fi.ModTime()
		}
		return nil
	}
	for _, sub := range []string{"HEAD", "logs/HEAD", "refs/heads", "refs/tags", "refs/stash", "logs/refs/heads",
		"logs/refs/tags", "logs/refs/stash"} {
		if err := filepath.WalkDir(filepath.Join(gitDir, filepath.FromSlash(sub)), newest); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return last, err
		}
	}
	err := filepath.WalkDir(wt, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" && filepath.Dir(p) == wt {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.ModTime().After(last) {
			last = fi.ModTime()
		}
		return nil
	})
	return last, err
}

// idleDays counts whole days from last to now; activity stamped after now (a clock ahead) is 0 days.
func idleDays(now, last time.Time) int {
	return max(0, int(now.Sub(last)/(24*time.Hour)))
}

// atticName matches an attic entry and names its task.
var atticName = regexp.MustCompile(`^(T-\d+)(?:-\d+)?\.(?:staged\.)?(?:patch|bundle)$`)

// meta keys of the stale rule: the fingerprint of a task's last stale save, and a worktree whose removal began
const (
	staleSaved    = "stale-saved:"
	staleRemoving = "stale-removing:"
	staleNothing  = "nothing" // the value of staleSaved when the worktree held no work to save
	stalePartial  = "partial" // the value of staleRemoving after a removal that deleted part of a tree with .git
)

// staleFingerprint sums what a stale save holds: HEAD, the status with untracked files, the diff, the local refs and
// the newest activity. ok is false when git cannot tell, and the worktree is saved again.
func (r *Runner) staleFingerprint(wt string, idle time.Time) (string, bool) {
	h := sha256.New()
	for _, args := range [][]string{
		{"rev-parse", "HEAD"},
		{"status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignore-submodules=none"},
		{"diff", "HEAD", "--binary"},
		{"for-each-ref", "refs/heads", "refs/tags", "refs/stash"},
	} {
		rc, out, _ := r.Tools.Git(wt, args...)
		if rc != 0 {
			return "", false
		}
		fmt.Fprintf(h, "%d\x00%s\x00", len(out), out)
	}
	fmt.Fprintf(h, "%d", idle.UnixNano())
	return fmt.Sprintf("%x", h.Sum(nil)), true
}

// endStaleRemoval forgets that a stale removal of wt began.
func (r *Runner) endStaleRemoval(wt string) {
	if key := staleRemoving + filepath.Base(wt); r.Store.Meta(key) != "" {
		_ = r.Store.SetMeta(key, "")
	}
}

// atticHas says whether the attic holds an entry of task.
func (r *Runner) atticHas(task string) bool {
	ents, err := os.ReadDir(r.atticDir())
	if err != nil {
		return false
	}
	for _, e := range ents {
		if m := atticName.FindStringSubmatch(e.Name()); m != nil && m[1] == task {
			return true
		}
	}
	return false
}

// atticOpen says whether the attic entry name belongs to a task that is still open and not failed: a stale worktree's
// save is the only copy of its unpushed work until the task goes on or ends, so it does not expire.
func (r *Runner) atticOpen(name string) bool {
	m := atticName.FindStringSubmatch(name)
	if m == nil || r.Store == nil { // a session machine's local clean has no factory DB and no stale saves: entries expire by age
		return false
	}
	status, _, err := r.Store.TaskState(m[1])
	if err != nil {
		return !errors.Is(err, sql.ErrNoRows) // a failed read keeps the entry: it may be the only copy
	}
	if status == "" || status == "done" || status == "cancelled" {
		return false
	}
	run, err := r.Store.Run(m[1])
	return err != nil || !failedTask(status, run)
}

// removeLeftover removes a worktree directory without .git of a done or cancelled task, aged like any other (the
// caller checked that); a process with its cwd inside keeps it.
func (r *Runner) removeLeftover(root *fsx.Root, wt, repo string, rep *CleanReport, reason string) {
	keep := func(why string) { r.keepWorktree(rep, wt, why) }
	if why := r.cwdBusy(wt); why != "" {
		keep(why)
		return
	}
	rel := filepath.Base(wt)
	size, err := fsx.Size(root, rel)
	if err != nil {
		keep("cannot measure: " + err.Error())
		return
	}
	item := CleanItem{Kind: cleanWorktrees, Path: wt, Bytes: size.Bytes, Reason: reason}
	if rep.DryRun {
		rep.Removed = append(rep.Removed, item)
		return
	}
	trustKey, trustErr := cloneTrustPath(r.Env, wt)
	makeWritable(wt)
	ident, err := root.Identity(rel)
	if err == nil {
		_, err = fsx.Remove(root, rel, ident)
	}
	if err != nil {
		keep("remove: " + err.Error())
		return
	}
	rep.Removed = append(rep.Removed, item)
	if trustErr == nil {
		trustErr = updateTrustJSON(filepath.Join(r.Env.UserHome, ".claude.json"), trustKey, false, os.Lstat)
	}
	if trustErr != nil && !errors.Is(trustErr, os.ErrNotExist) {
		rep.Errors = append(rep.Errors, "remove clone trust: "+trustErr.Error())
	}
	_ = r.Store.SetMeta("kept:"+rel, "")
	_ = r.Store.SetMeta(staleRemoving+rel, "")
	if repo != "" { // a linked worktree's entry in the repository goes too, so the branch can be checked out again
		if rc, _, errs := r.Tools.Git(repo, "worktree", "prune"); rc != 0 {
			rep.Errors = append(rep.Errors, "git worktree prune in "+repo+": "+firstLine(errs))
		}
	}
}

// staleRemove is fsx.Remove; a test replaces it to stop a stale removal half way.
var staleRemove = fsx.Remove

// makeWritable gives the owner write access to every directory under dir; symlinks are not followed.
func makeWritable(dir string) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			if fi, err := d.Info(); err == nil && fi.Mode().Perm()&0o700 != 0o700 {
				_ = os.Chmod(path, fi.Mode().Perm()|0o700)
			}
		}
		return nil
	})
}

// keepWorktree records why a worktree stays; the event is written when the reason changes, not every hour.
func (r *Runner) keepWorktree(rep *CleanReport, wt, why string) {
	rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: wt, Reason: why})
	key := "kept:" + filepath.Base(wt)
	if rep.DryRun || r.Store.Meta(key) == why {
		return
	}
	if err := r.Log.Emit("clean.kept", nil, Event{Data: map[string]any{"path": wt, "reason": why}}); err == nil {
		_ = r.Store.SetMeta(key, why)
	}
}

// contains reports whether commit tip is head or one of its ancestors.
func (r *Runner) contains(dir, head, tip string) bool {
	if head == "" || tip == "" {
		return false
	}
	if head == tip {
		return true
	}
	rc, _, _ := r.Tools.Git(dir, "merge-base", "--is-ancestor", tip, head)
	return rc == 0
}

// worktreeSaved says why removing wt would lose work ("" = it would not): HEAD must be merged, part of a closed PR
// or on origin, and a clone must hold no stash and no other local commit. mergedHead is the head of the merged PR
// ("" = no merged PR is known). The local record and git are asked first; the GitHub API only when they do not answer.
// Remote-tracking refs are not proof: they can be stale or changed locally, so origin is asked.
func (r *Runner) worktreeSaved(wt string, t *Task, run *Run, linked bool) (mergedHead, why string) {
	rc, head, errs := r.Tools.Git(wt, "rev-parse", "HEAD")
	if rc != 0 {
		return "", "cannot read HEAD: " + firstLine(errs)
	}
	head = strings.TrimSpace(head)
	_, branch, _ := r.Tools.Git(wt, "symbolic-ref", "-q", "--short", "HEAD")
	branch = strings.TrimSpace(branch)
	url := t.PRURL
	if run != nil {
		if run.PRURL != "" {
			url = run.PRURL
		}
		if run.State == Merged {
			mergedHead = run.Head
		}
	}
	// Resolve the base on origin once, rather than trusting the clone's writable tracking ref.
	baseHead, baseAsked := "", false
	onBase := func(tip string) bool {
		if !baseAsked {
			baseAsked = true
			if t.Base != "" {
				ref := "refs/heads/" + t.Base
				rc, out, _ := r.Tools.Git(wt, "ls-remote", "origin", ref)
				if rc == 0 {
					for _, line := range strings.Split(out, "\n") {
						fields := strings.Fields(line)
						if len(fields) == 2 && fields[1] == ref {
							baseHead = fields[0]
							break
						}
					}
				}
			}
		}
		return r.contains(wt, baseHead, tip)
	}
	saved := r.contains(wt, mergedHead, head) || onBase(head)
	if !saved {
		for _, b := range []string{branch, t.Branch} {
			if b == "" {
				continue
			}
			rc, out, _ := r.Tools.Git(wt, "ls-remote", "origin", "refs/heads/"+b)
			if f := strings.Fields(out); rc == 0 && len(f) > 0 && r.contains(wt, f[0], head) {
				saved = true
				break
			}
		}
	}
	closedHead := "" // GitHub keeps the commits of a closed PR
	if url != "" && mergedHead == "" {
		if pr, err := PRView(r.Tools, url); err == nil {
			switch pr.State {
			case "MERGED":
				mergedHead = pr.HeadRefOid
				saved = saved || r.contains(wt, mergedHead, head)
			case "CLOSED":
				closedHead = pr.HeadRefOid
				saved = saved || r.contains(wt, closedHead, head)
			}
		}
	}
	if !saved {
		return "", "HEAD is not merged, not part of a closed PR and not on origin"
	}
	if linked { // the branches and stashes of a linked worktree stay in the repository
		return mergedHead, ""
	}
	if rc, _, _ := r.Tools.Git(wt, "rev-parse", "--verify", "-q", "refs/stash"); rc == 0 {
		return "", "the clone holds a stash"
	}
	rc, out, errs := r.Tools.Git(wt, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads")
	if rc != 0 {
		return "", "cannot list branches: " + firstLine(errs)
	}
	var onOrigin []string // the heads origin has now, asked once and only when needed
	asked := false
	for _, line := range strings.Split(out, "\n") {
		name, tip, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || tip == head || r.contains(wt, mergedHead, tip) || r.contains(wt, closedHead, tip) ||
			onBase(tip) {
			continue
		}
		if !asked {
			asked = true
			rc, heads, errs := r.Tools.Git(wt, "ls-remote", "--heads", "origin")
			if rc != 0 {
				return "", "cannot list the branches of origin: " + firstLine(errs)
			}
			for _, h := range strings.Split(heads, "\n") {
				if f := strings.Fields(h); len(f) > 0 {
					onOrigin = append(onOrigin, f[0])
				}
			}
		}
		if !slices.ContainsFunc(onOrigin, func(h string) bool { return r.contains(wt, h, tip) }) {
			return "", "branch " + name + " has commits that are not on origin"
		}
	}
	return mergedHead, ""
}

// cwdScript prints the cwd of every process of a machine, "unread <name>" for an own process whose cwd cannot be read,
// and "done" at the end. A scan without "done" counts as failed.
const cwdScript = `if [ -e /proc/self/cwd ]; then
  for p in /proc/[0-9]*; do
    if c=$(readlink "$p/cwd" 2>/dev/null); then printf 'cwd %s\n' "$c"; continue; fi
    [ -O "$p" ] || continue
    s=$(sed -n 's/^State:[[:space:]]*\(.\).*/\1/p' "$p/status" 2>/dev/null)
    case "$s" in ''|Z|X) continue ;; esac
    printf 'unread %s\n' "$(cat "$p/comm" 2>/dev/null)"
  done
  echo done
else
  out=$(lsof -n -P -w -a -d cwd -u "$(id -u)" -Fn 2>/dev/null)
  if [ -n "$out" ]; then printf '%s\n' "$out" | sed -n 's/^n/cwd /p'; echo done; fi
fi`

// hiddenCwd lists the system daemons that hide their cwd from their own user (they are not dumpable). None of them
// works in a task worktree; any other unreadable process keeps the worktree.
var hiddenCwd = map[string]bool{"systemd": true, "(sd-pam)": true, "sshd": true, "sshd-session": true,
	"ssh-agent": true, "gpg-agent": true, "fusermount3": true}

// otherMachines are the session machines that are not this one.
func (r *Runner) otherMachines() (out []string) {
	entries := csv(r.Store.Cfg("session_machines"))
	if len(entries) == 0 {
		return nil
	}
	me, core := r.Machine(), r.coreName()
	for _, m := range entries {
		if m != localMachine && m != me && m != core {
			out = append(out, m)
		}
	}
	return out
}

// cwdBusy says why a process may be working in wt ("" = none does): this machine and every session machine that
// shares the home are scanned. It scans for each worktree, right before the removal.
func (r *Runner) cwdBusy(wt string) string {
	machines := []string{""}
	for _, m := range r.otherMachines() {
		if !r.cloneMode(m) {
			machines = append(machines, m)
		}
	}
	for _, m := range machines {
		cwds, why := r.processCwds(m)
		if why != "" {
			return why
		}
		if inside(cwds, wt) {
			return "a process on " + machineLabel(m) + " has its cwd inside"
		}
	}
	return ""
}

// inside reports whether one of cwds is dir or below it.
func inside(cwds []string, dir string) bool {
	return slices.ContainsFunc(cwds, func(v string) bool { return v == dir || strings.HasPrefix(v, dir+"/") })
}

// processCwds lists the cwd of every process of machine ("" = this one); why is set when the list is not complete.
func (r *Runner) processCwds(m string) (cwds []string, why string) {
	var rc int
	var out string
	if m == "" {
		rc, out = r.Tools.Sh("/", 2*time.Minute, nil, "sh", "-c", cwdScript)
	} else if validMachine(m) {
		rc, out, _ = r.Tools.HC("exec", "--on", m, "sh", "-c", cwdScript)
	} else {
		rc = 127
	}
	label := machineLabel(m)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if rc != 0 || lines[len(lines)-1] != "done" {
		return nil, "cannot check the processes on " + label
	}
	for _, line := range lines {
		k, v, _ := strings.Cut(line, " ")
		switch k {
		case "cwd":
			cwds = append(cwds, strings.TrimSuffix(v, " (deleted)"))
		case "unread":
			if !hiddenCwd[v] {
				return nil, "cannot read the cwd of process " + v + " on " + label
			}
		}
	}
	return cwds, ""
}

// openPaths lists the executables and open files of this machine's processes that this user may see.
// Numeric network output avoids DNS/service lookups; only filesystem paths are consumed.
func (r *Runner) openPaths() (paths []string, why string) {
	if GOOS == "darwin" {
		rc, out := r.Tools.Sh("/", 2*time.Minute, nil, "lsof", "-n", "-P", "-w", "-Fn", "-u", strconv.Itoa(os.Getuid()))
		for _, line := range strings.Split(out, "\n") {
			if p, ok := strings.CutPrefix(line, "n/"); ok {
				paths = append(paths, "/"+p)
			}
		}
		if rc != 0 && len(paths) == 0 { // lsof also exits 1 after a complete list
			return nil, "cannot check the open files"
		}
		return paths, ""
	}
	for _, pattern := range []string{"/proc/[0-9]*/exe", "/proc/[0-9]*/fd/*"} {
		links, _ := filepath.Glob(pattern)
		for _, l := range links {
			if p, err := os.Readlink(l); err == nil {
				paths = append(paths, strings.TrimSuffix(p, " (deleted)"))
			}
		}
	}
	return paths, ""
}

// diskUse is (total, available) bytes of the filesystem of path, as df counts them: total leaves out the blocks only
// root may use.
func (r *Runner) diskUse(path string) (uint64, uint64, error) {
	if r.DiskFree != nil {
		return r.DiskFree(path)
	}
	return LocalDiskUse(path)
}

// LocalDiskUse reads the filesystem of path; a variable so tests can pin it.
var LocalDiskUse = func(path string) (uint64, uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bs := uint64(st.Bsize) //nolint:unconvert // width differs per OS
	avail := uint64(st.Bavail)
	return (uint64(st.Blocks) - uint64(st.Bfree) + avail) * bs, avail * bs, nil //nolint:unconvert
}

// diskPerMachine is the disk use of this machine and of every other session machine, from placement's probe with a
// marker that never matches, so it writes nothing there.
func (r *Runner) diskPerMachine() []MachineDisk {
	me := r.Machine()
	local := MachineDisk{Machine: me, UsedPct: -1}
	if total, free, err := r.diskUse(r.Env.Home); err == nil && total > 0 {
		local.UsedPct = usedPct(total, free)
	}
	disks := []MachineDisk{local}
	for _, m := range r.otherMachines() {
		d := MachineDisk{Machine: m, UsedPct: -1}
		if validMachine(m) {
			if rc, out, _ := r.Tools.HC("exec", "--on", m, "sh", "-c", probeScript, "sh", "/nonexistent", "-"); rc == 0 {
				d.UsedPct = ParseProbe(out).DiskPct
			}
		}
		disks = append(disks, d)
	}
	return disks
}

// usedPct is the used share of a disk in percent, rounded up like df.
func usedPct(total, free uint64) int {
	if total == 0 || free > total {
		return 0
	}
	return int(((total-free)*100 + total - 1) / total)
}

// goCacheDirs are the build caches of this user: Go's default and the ones the factory sets for its sessions and
// workers. The module cache is never one of them.
func (r *Runner) goCacheDirs() []string {
	h := r.Env.UserHome
	dirs := []string{filepath.Join(h, ".cache", "go-build"), filepath.Join(h, ".cache", "go", "build"),
		filepath.Join(h, ".cache", "go", "worker-build"), filepath.Join(h, ".cache", "hivemill", "go", "build"),
		filepath.Join(h, ".cache", "factory-gate", "go-build")}
	if GOOS == "darwin" {
		dirs = append(dirs, filepath.Join(h, "Library", "Caches", "go-build"))
	}
	return dirs
}

// goCacheUsed is when a build cache was last used (false: dir is no Go build cache). Go writes trim.txt at most a day
// after a use and adds entries to the subdirectories.
func goCacheUsed(dir string) (time.Time, bool) {
	var last time.Time
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return last, false
	}
	trim, trimErr := os.Stat(filepath.Join(dir, "trim.txt"))
	readme, _ := os.ReadFile(filepath.Join(dir, "README"))
	if trimErr != nil && !strings.Contains(string(readme), "Go build system") {
		return last, false
	}
	if trimErr == nil {
		last = trim.ModTime()
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return last, false
	}
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && fi.ModTime().After(last) {
			last = fi.ModTime()
		}
	}
	return last, true
}

func dirSize(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// goCacheEntry is one entry file of a build cache.
type goCacheEntry struct {
	path string
	size int64
	mod  time.Time
}

// goCacheEntries are the entry files of a build cache: the files in its two-hex-digit subdirectories, never README,
// trim.txt or another top-level file.
func goCacheEntries(dir string) (out []goCacheEntry) {
	subs, _ := os.ReadDir(dir)
	for _, sub := range subs {
		if !sub.IsDir() || !hexPair(sub.Name()) {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(dir, sub.Name()))
		for _, f := range files {
			if !f.Type().IsRegular() {
				continue
			}
			if fi, err := f.Info(); err == nil {
				out = append(out, goCacheEntry{filepath.Join(dir, sub.Name(), f.Name()), fi.Size(), fi.ModTime()})
			}
		}
	}
	return out
}

func hexPair(name string) bool {
	return len(name) == 2 && strings.Trim(name, "0123456789abcdef") == ""
}

// goCacheTrim removes the entries of a build cache of size bytes older than goCacheTrimKeep, oldest first, until the
// cache is at or under target. It returns the bytes freed (a dry run only counts them) and the first remove error.
func goCacheTrim(ctx context.Context, dir string, size, target int64, now time.Time, dry bool) (freed int64, err error) {
	ents := goCacheEntries(dir)
	slices.SortFunc(ents, func(a, b goCacheEntry) int { return a.mod.Compare(b.mod) })
	for _, e := range ents {
		if size-freed <= target || now.Sub(e.mod) < goCacheTrimKeep {
			break
		}
		if ctx.Err() != nil {
			break
		}
		if !dry {
			// a build may have used the entry since the listing
			if fi, statErr := os.Lstat(e.path); statErr != nil || now.Sub(fi.ModTime()) < goCacheTrimKeep {
				continue
			}
			if rmErr := os.Remove(e.path); rmErr != nil {
				if !errors.Is(rmErr, fs.ErrNotExist) && err == nil {
					err = rmErr
				}
				continue
			}
		}
		freed += e.size
	}
	return freed, err
}

// cleanGoCaches trims each build cache over spec.GoCacheMaxGB by entry age (goCacheTrim, down to 80 percent of the
// cap), also while a CI job or gate runs (gate says which one does), and empties the ones idle for goCacheIdle while
// the disk of the home is above spec.DiskTrimPct.
func (r *Runner) cleanGoCaches(ctx context.Context, spec MachineSpec, gate func() string, rep *CleanReport, now time.Time) {
	home := r.Env.Home
	if _, err := os.Stat(home); errors.Is(err, fs.ErrNotExist) {
		home = r.Env.UserHome
	}
	full := false
	if total, free, err := r.diskUse(home); err != nil {
		rep.Errors = append(rep.Errors, "disk use of "+home+": "+err.Error())
	} else {
		full = usedPct(total, free) > spec.DiskTrimPct
	}
	limit := int64(spec.GoCacheMaxGB) << 30
	for _, dir := range r.goCacheDirs() {
		used, ok := goCacheUsed(dir)
		if !ok || ctx.Err() != nil {
			continue
		}
		idle := full && now.Sub(used) >= goCacheIdle
		var before int64
		over := false
		if spec.GoCacheMaxGB > 0 {
			before = dirSize(dir)
			over = before > limit
		}
		if !idle && over {
			freed, err := goCacheTrim(ctx, dir, before, limit*8/10, now, rep.DryRun)
			if err != nil { // one entry that cannot go keeps the rest of the clean a success
				rep.Kept = append(rep.Kept, CleanItem{Kind: cleanGoCache, Path: dir, Reason: "an entry cannot be removed: " +
					err.Error()})
			}
			if freed > 0 {
				rep.Removed = append(rep.Removed, CleanItem{Kind: cleanGoCache, Path: dir, Bytes: freed})
			}
			if left := before - freed; left > limit {
				why := fmt.Sprintf("over %d GB after trim, %.1f GB used in the last 24 hours", spec.GoCacheMaxGB,
					float64(left)/(1<<30))
				if g := gate(); g != "" {
					why += " (" + g + ")"
				}
				rep.Kept = append(rep.Kept, CleanItem{Kind: cleanGoCache, Path: dir, Reason: why})
			}
			continue
		}
		if !idle {
			if full {
				rep.Kept = append(rep.Kept, CleanItem{Kind: cleanGoCache, Path: dir, Reason: "used in the last 7 days"})
			}
			continue
		}
		if before == 0 {
			before = dirSize(dir)
		}
		if rep.DryRun {
			rep.Removed = append(rep.Removed, CleanItem{Kind: cleanGoCache, Path: dir, Bytes: before})
			continue
		}
		goBin := "go"
		if _, err := os.Stat("/usr/local/go/bin/go"); err == nil {
			goBin = "/usr/local/go/bin/go" // a service PATH may not have it
		}
		if rc, out := r.Tools.Sh("/", 10*time.Minute, append(os.Environ(), "GOCACHE="+dir), goBin, "clean", "-cache"); rc != 0 {
			rep.Errors = append(rep.Errors, "go clean -cache of "+dir+": "+firstLine(out))
			continue
		}
		rep.Removed = append(rep.Removed, CleanItem{Kind: cleanGoCache, Path: dir, Bytes: max(0, before-dirSize(dir))})
	}
}

var projectChar = regexp.MustCompile(`[^A-Za-z0-9]`)

// transcriptDirs are the Claude project directories of a worktree of this home (and of directories inside it). Claude
// names them after the whole path, so the same task id of another factory home does not match.
func (r *Runner) transcriptDirs(names []string, goal, task string) (out []string) {
	homes := []string{r.Env.Home}
	if real, err := filepath.EvalSymlinks(r.Env.Home); err == nil && real != r.Env.Home {
		homes = append(homes, real)
	}
	for _, n := range names {
		for _, h := range homes {
			key := projectChar.ReplaceAllString(filepath.Join(h, "worktrees", goal+"-"+task), "-")
			if n == key || strings.HasPrefix(n, key+"-") {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

// cleanOldTranscripts gzips the transcripts of runs that ended more than transcript_keep_d days ago. A transcript
// written since then stays plain, and nothing is deleted.
func (r *Runner) cleanOldTranscripts(ctx context.Context, rep *CleanReport, now time.Time) error {
	projects := filepath.Join(r.Env.UserHome, ".claude", "projects")
	ents, err := os.ReadDir(projects)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return err
	}
	cutoff := now.Add(-time.Duration(cfgInt(r.Store, "transcript_keep_d")) * 24 * time.Hour)
	for _, x := range runs {
		ended := parseTS(x.Ended)
		if Active(x.State) || ended.IsZero() || !ended.Before(cutoff) {
			continue
		}
		dirs := r.transcriptDirs(names, x.Goal, x.Task)
		if len(dirs) == 0 {
			continue
		}
		l := r.lock(x.Task, false)
		if l == nil {
			continue
		}
		if run, err := r.Store.Run(x.Task); err == nil && run != nil && !Active(run.State) {
			gzipTranscripts(ctx, projects, dirs, cutoff, rep)
		}
		l.Close()
	}
	return nil
}

// gzipTranscripts gzips the transcripts in dirs (of projects) that were not written since cutoff.
func gzipTranscripts(ctx context.Context, projects string, dirs []string, cutoff time.Time, rep *CleanReport) {
	for _, d := range dirs {
		_ = filepath.WalkDir(filepath.Join(projects, d), func(path string, e fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || !e.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") {
				return nil
			}
			fi, err := e.Info()
			if err != nil || !fi.ModTime().Before(cutoff) {
				return nil
			}
			freed := fi.Size()
			if _, err := os.Lstat(path + ".gz"); err == nil {
				// never overwrite an earlier archive; a clean cut short left the plain copy of the same content
				if !sameAsArchive(path, path+".gz") {
					return nil
				}
				if !rep.DryRun {
					if err := os.Remove(path); err != nil {
						rep.Errors = append(rep.Errors, "remove "+path+": "+err.Error())
						return nil
					}
				}
				rep.Removed = append(rep.Removed, CleanItem{Kind: cleanTranscripts, Path: path, Bytes: freed})
				return nil
			}
			if !rep.DryRun {
				if freed, err = gzipFile(path, fi); err != nil {
					rep.Errors = append(rep.Errors, "gzip "+path+": "+err.Error())
					return nil
				}
			}
			rep.Removed = append(rep.Removed, CleanItem{Kind: cleanTranscripts, Path: path, Bytes: freed})
			return nil
		})
	}
}

// sameAsArchive reports whether the gzip file gz holds exactly the content of path.
func sameAsArchive(path, gz string) bool {
	sum := func(name string, zipped bool) (string, error) {
		f, err := os.Open(name)
		if err != nil {
			return "", err
		}
		defer f.Close()
		var in io.Reader = f
		if zipped {
			if in, err = gzip.NewReader(f); err != nil {
				return "", err
			}
		}
		h := sha256.New()
		_, err = io.Copy(h, in)
		return string(h.Sum(nil)), err
	}
	plain, err1 := sum(path, false)
	packed, err2 := sum(gz, true)
	return err1 == nil && err2 == nil && plain == packed
}

// gzipFile replaces path with path.gz (same mode and mtime) and returns the bytes saved. The plain file is removed
// only after the archive is complete and if the file did not change meanwhile.
func gzipFile(path string, fi fs.FileInfo) (int64, error) {
	in, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gzip-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name()) // gone after the rename
	defer tmp.Close()
	zw := gzip.NewWriter(tmp)
	if _, err := io.Copy(zw, in); err != nil {
		return 0, err
	}
	if err := errors.Join(zw.Close(), tmp.Chmod(fi.Mode().Perm()), tmp.Sync()); err != nil {
		return 0, err
	}
	st, err := tmp.Stat()
	if err != nil {
		return 0, err
	}
	if err := os.Chtimes(tmp.Name(), fi.ModTime(), fi.ModTime()); err != nil { // reports skip files by mtime
		return 0, err
	}
	now, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if now.Size() != fi.Size() || !now.ModTime().Equal(fi.ModTime()) {
		return 0, errors.New("the file changed while it was compressed")
	}
	if err := os.Rename(tmp.Name(), path+".gz"); err != nil {
		return 0, err
	}
	if err := os.Remove(path); err != nil {
		return 0, err
	}
	return max(0, fi.Size()-st.Size()), nil
}

// failedTask: the task's run failed and nobody queued it again (it waits for the owner as blocked).
func failedTask(status string, run *Run) bool {
	return status == "blocked" && run != nil && run.State == Failed
}

// atticAged reports whether a finished task ended more than clean_attic_after_d days ago ("off" = never). A task
// without a run ended at its last change.
func (r *Runner) atticAged(run *Run, updated string, now time.Time) bool {
	return r.atticAgedUnder(run, updated, now, false)
}

// atticAgedUnder is atticAged with disk pressure: then clean_pressure_age_h when that is shorter. "off" stays never.
func (r *Runner) atticAgedUnder(run *Run, updated string, now time.Time, pressure bool) bool {
	if strings.TrimSpace(r.Store.Cfg("clean_attic_after_d")) == "off" {
		return false
	}
	ended := parseTS(updated)
	if run != nil && run.Ended != "" {
		ended = parseTS(run.Ended)
	}
	after := time.Duration(cfgInt(r.Store, "clean_attic_after_d")) * 24 * time.Hour
	if p := r.pressureAge(); pressure && p < after {
		after = p
	}
	return !ended.IsZero() && now.Sub(ended) > after
}

// failedEnded says whether a task's status and last run make it a failed task aged past the pressure window, read
// before its lock is taken so a task that failed a moment ago is never locked.
func (r *Runner) failedEnded(task string, now time.Time) bool {
	run, err := r.Store.Run(task)
	status, updated, serr := r.Store.TaskState(task)
	return err == nil && serr == nil && run != nil && !Active(run.State) && r.reservedWork(task) == "" &&
		failedTask(status, run) && r.atticAgedUnder(run, updated, now, true)
}

func (r *Runner) atticDir() string { return filepath.Join(r.Env.StateDir(), "attic") }

// atticSave writes what removing wt would lose: <task>.patch (`git diff HEAD` with the untracked files), <task>.bundle
// (the local commits not on origin/<base>; of a clone also its other branches and stashes) and, when the index differs
// from both HEAD and the files, <task>.staged.patch. Ignored files are not saved. Any error means the worktree stays,
// with its index as it was. An earlier entry of the task is never overwritten.
func (r *Runner) atticSave(wt, task, base string, linked bool) (err error) {
	git := func(args ...string) (string, error) {
		rc, out, errs := r.Tools.Git(wt, args...)
		if rc != 0 {
			return "", fmt.Errorf("git %s: %s", args[0], firstLine(errs))
		}
		return strings.TrimSpace(out), nil
	}
	dir := r.atticDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := task
	for i := 2; exists1(filepath.Join(dir, name+".patch")) || exists1(filepath.Join(dir, name+".bundle")); i++ {
		name = fmt.Sprintf("%s-%d", task, i)
	}
	patch, bundle := filepath.Join(dir, name+".patch"), filepath.Join(dir, name+".bundle")
	staged := filepath.Join(dir, name+".staged.patch")
	defer func() {
		if err != nil {
			_ = os.Remove(patch)
			_ = os.Remove(bundle)
			_ = os.Remove(staged)
		}
	}()
	// a submodule's own changes and commits are in neither the diff nor the bundle
	status, err := git("status", "--porcelain=v2", "-z", "--untracked-files=no", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(status, "\x00") {
		if f := strings.Fields(line); len(f) > 2 && (f[0] == "1" || f[0] == "2" || f[0] == "u") && strings.HasPrefix(f[2], "S") {
			return errors.New("a changed submodule inside")
		}
	}
	diff := func(file string, args ...string) error {
		args = append([]string{"diff", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--src-prefix=a/",
			"--dst-prefix=b/", "--output=" + file}, args...)
		_, err := git(args...)
		return err
	}
	unstaged, _, _ := r.Tools.Git(wt, "diff", "--quiet")
	cached, _, _ := r.Tools.Git(wt, "diff", "--cached", "--quiet", "HEAD")
	if unstaged != 0 && cached != 0 { // the index may hold content that no file has
		if err := diff(staged, "--cached", "HEAD"); err != nil {
			return err
		}
	}
	untracked, err := git("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	for _, p := range strings.Split(untracked, "\x00") {
		if strings.HasSuffix(p, "/") {
			return errors.New("an untracked git repository inside: " + p)
		}
	}
	if untracked != "" { // the diff then holds their content
		index, err := git("rev-parse", "--git-path", "index")
		if err != nil {
			return err
		}
		if !filepath.IsAbs(index) {
			index = filepath.Join(wt, index)
		}
		before, err := os.ReadFile(index)
		if err != nil {
			return err
		}
		if _, err := git("add", "--intent-to-add", "--", "."); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				_ = os.WriteFile(index, before, 0o600)
			}
		}()
	}
	if err := diff(patch, "HEAD"); err != nil {
		return err
	}
	if fi, err := os.Stat(patch); err != nil {
		return err
	} else if fi.Size() == 0 {
		if err := os.Remove(patch); err != nil {
			return err
		}
	}
	refs := []string{"HEAD"}
	if linked { // its branch by name, so `git fetch <bundle> <branch>` finds it
		if rc, branch, _ := r.Tools.Git(wt, "symbolic-ref", "-q", "HEAD"); rc == 0 {
			refs = append(refs, strings.TrimSpace(branch))
		}
	} else { // the branches and stashes of a linked worktree stay in the repository
		if rc, _, _ := r.Tools.Git(wt, "rev-parse", "--verify", "-q", "refs/stash"); rc == 0 {
			stashes, err := git("stash", "list", "--format=%H")
			if err != nil {
				return err
			}
			for i, sha := range strings.Fields(stashes) {
				if _, err := git("update-ref", fmt.Sprintf("refs/attic/stash-%d", i), sha); err != nil {
					return err
				}
			}
		}
		refs = append(refs, "--branches", "--glob=refs/attic/*")
	}
	if rc, _, _ := r.Tools.Git(wt, "rev-parse", "--verify", "-q", "refs/remotes/origin/"+base); rc == 0 {
		refs = append(refs, "--not", "refs/remotes/origin/"+base)
	}
	n, err := git(append([]string{"rev-list", "--count"}, refs...)...)
	if err != nil {
		return err
	}
	if n == "0" {
		return nil
	}
	if _, err := git(append([]string{"bundle", "create", bundle}, refs...)...); err != nil {
		return err
	}
	_, err = git("bundle", "verify", bundle)
	return err
}

func exists1(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// expireAttic deletes attic entries older than atticKeep, except those of a task still open (atticOpen).
func (r *Runner) expireAttic(rep *CleanReport, now time.Time) {
	ents, err := os.ReadDir(r.atticDir())
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			rep.Errors = append(rep.Errors, "attic: "+err.Error())
		}
		return
	}
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil || !(fi.Mode().IsRegular() || fi.IsDir() && strings.HasPrefix(e.Name(), "unknown-")) || now.Sub(fi.ModTime()) < atticKeep || r.atticOpen(e.Name()) {
			continue
		}
		path := filepath.Join(r.atticDir(), e.Name())
		if !rep.DryRun {
			if fi.IsDir() {
				makeWritable(path)
				err = os.RemoveAll(path)
			} else {
				err = os.Remove(path)
			}
			if err != nil {
				rep.Errors = append(rep.Errors, "attic: "+err.Error())
				continue
			}
		}
		rep.Removed = append(rep.Removed, CleanItem{Kind: cleanAttic, Path: path, Bytes: fi.Size(), Reason: "older than 60 days"})
	}
}

// MachineSpec is what the coordinator tells a machine to clean: everything the factory DB knows, so the machine never
// opens it.
type MachineSpec struct {
	Home         string // the factory home on that machine
	DryRun       bool
	GoCacheMaxGB int // 0 = no cap
	DiskTrimPct  int
	TmpPressure  int             // percent used; 0 = no pressure step on the temp filesystems
	Gate         string          // the CI job or gate that runs there ("" = none)
	Ended        []string        // task ids that ended: done, cancelled, or failed long ago
	Gone         []string        // worktree names a dry run counts as removed
	Attic        []AtticWorktree // clone mode: ended worktrees to save and remove
	Transcripts  []string        // worktree names whose old transcripts are gzipped
	TranscriptD  int
	Repos        []string // project clones whose task branches are counted
}

// AtticWorktree is one ended worktree of a clone-mode machine.
type AtticWorktree struct{ Name, Base string }

func (r *Runner) machineSpec(dryRun bool, ended []string) MachineSpec {
	maxGB := cfgInt(r.Store, "go_cache_max_gb")
	if strings.TrimSpace(r.Store.Cfg("go_cache_max_gb")) == "off" {
		maxGB = 0
	}
	pressure := cfgInt(r.Store, "clean_tmp_pressure_pct")
	if strings.TrimSpace(r.Store.Cfg("clean_tmp_pressure_pct")) == "off" {
		pressure = 0
	}
	return MachineSpec{TmpPressure: pressure, Home: r.Env.Home, DryRun: dryRun, GoCacheMaxGB: maxGB, DiskTrimPct: cfgInt(r.Store, "disk_trim_pct"),
		Ended: ended, TranscriptD: cfgInt(r.Store, "transcript_keep_d"), Repos: r.repoPaths()}
}

// endedTasks lists the ids of the tasks that are done or cancelled, or whose run failed long enough ago.
func (r *Runner) endedTasks(now time.Time) ([]string, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id, status, updated FROM tasks WHERE status IN ('done','cancelled','blocked')`)
	if err != nil {
		return nil, err
	}
	var all [][3]string
	for rows.Next() {
		var x [3]string
		if err := rows.Scan(&x[0], &x[1], &x[2]); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var out []string
	for _, x := range all {
		run, err := r.Store.Run(x[0])
		if err != nil || (run != nil && Active(run.State)) || r.reservedWork(x[0]) != "" {
			continue
		}
		if x[1] != "blocked" || (failedTask(x[1], run) && r.atticAged(run, x[2], now)) {
			out = append(out, x[0])
		}
	}
	return out, nil
}

// sameMachine maps every name of this machine to "".
func (r *Runner) sameMachine(m string) string {
	if m == "" || m == localMachine || m == r.Machine() || m == r.coreName() {
		return ""
	}
	return m
}

// gateMark is the lock file that every running gate and proof rerun of machine ("" = this one) holds shared.
func (r *Runner) gateMark(machine string) string {
	return filepath.Join(r.Env.StateDir(), "locks", "gate-"+cmp.Or(machine, "here")+".lock")
}

// holdGate marks a gate or proof rerun of run as running until the returned func is called.
func (r *Runner) holdGate(run *Run) (release func()) {
	on := ""
	if run.cloned() {
		on = r.sameMachine(run.Machine)
	}
	if on != "" && !validMachine(on) {
		return func() {}
	}
	_ = os.MkdirAll(filepath.Dir(r.gateMark(on)), 0o700)
	f, err := os.OpenFile(r.gateMark(on), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		r.printf("%s: gate mark: %v\n", run.Task, err)
		return func() {}
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		r.printf("%s: gate mark: %v\n", run.Task, err)
	}
	return func() { _ = f.Close() }
}

// gateRunning says which CI job or gate runs on machine ("" = this one) right now ("" = none).
func (r *Runner) gateRunning(machine string) string {
	if (machine == "" || validMachine(machine)) && lockHeld(r.gateMark(machine)) {
		return "a gate or a proof rerun runs"
	}
	for _, j := range r.ciJobs() {
		if r.sameMachine(j.Machine) != machine {
			continue
		}
		if j.unresolvedStart() {
			return "the CI job of " + j.Task + " may be running"
		}
		if j.Started.IsZero() || j.Failed != "" {
			continue
		}
		if state, _, err := r.ciJobState(j); err != nil || state == jobRunning {
			return "the CI job of " + j.Task + " may be running"
		}
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return "the runs cannot be read"
	}
	for _, x := range runs {
		on := ""
		if x.cloned() {
			on = r.sameMachine(x.Machine)
		}
		// HookStarted outlives a killed hook; the task lock does not
		if on == machine && Active(x.State) && x.HookStarted != "" &&
			lockHeld(filepath.Join(r.Env.StateDir(), "locks", x.Task+".lock")) {
			return "the gate of " + x.Task + " runs"
		}
	}
	return ""
}

// gateHere says which CI job or gate uses the caches of this machine: its own, or one of a machine sharing the home.
func (r *Runner) gateHere() string {
	why := r.gateRunning("")
	for _, m := range r.otherMachines() {
		if why == "" && !r.cloneMode(m) {
			why = r.gateRunning(m)
		}
	}
	return why
}

// cleanHere runs the categories that belong to a machine rather than to the factory DB.
func (r *Runner) cleanHere(ctx context.Context, spec MachineSpec, gate func() string, rep *CleanReport, now time.Time) {
	r.cleanGoCaches(ctx, spec, gate, rep, now)
	r.cleanTmpLeftovers(ctx, rep, now)
	r.cleanTmpPressure(ctx, spec.TmpPressure, rep, now)
	r.cleanTmpSizeTrim(ctx, spec, rep, now)
	r.reportTmpSessions(ctx, rep)
	rep.Tmp = append(rep.Tmp, r.tmpUse()...)
	if GOOS == "darwin" {
		r.cleanDerivedData(ctx, spec, rep)
		r.cleanSimulators(ctx, spec, rep)
		r.cleanMaestroOutput(ctx, rep, now)
	}
}

var tmpPatterns = []string{"wg-bin-*", "ci-tool-test-*", "docker-prune-bin-*", "zz-test-factory-*", "lg-*", "go-build*",
	"hm-*"}

// tmpKeep starts the names that pressure never removes: live sessions, caches and the sockets of the desktop.
var tmpKeep = []string{"claude-", "factorytest-cache-", "systemd-", "tmux-", "ssh-", ".X", ".ICE", "keyring", "pulse-"}

// tmpRoots are the temp directories of this machine, links resolved, each once. A TMPDIR that holds a home is none.
func (r *Runner) tmpRoots() (out []string) {
	dirs := r.TmpRoots
	if dirs == nil {
		dirs = slices.Clone(r.sysTmp())
		if d := filepath.Clean(os.TempDir()); filepath.IsAbs(d) && !r.holdsHome(d) {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		if real, err := filepath.EvalSymlinks(d); err == nil && !slices.Contains(out, real) {
			out = append(out, real)
		}
	}
	return out
}

// homes are the user's and the factory's home, as given and with links resolved.
func (r *Runner) homes() (out []string) {
	for _, h := range []string{r.Env.UserHome, r.Env.Home} {
		if h == "" {
			continue
		}
		out = append(out, filepath.Clean(h))
		if real, err := filepath.EvalSymlinks(h); err == nil {
			out = append(out, real)
		}
	}
	return out
}

// holdsHome reports whether dir is, or has below it, one of the homes.
func (r *Runner) holdsHome(dir string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return dir == "/" || inside(r.homes(), dir)
}

// systemTmp are the directories that are temporary by definition.
var systemTmp = []string{"/tmp", "/var/tmp", "/private/tmp", "/private/var/tmp"}

func (r *Runner) sysTmp() []string {
	if r.SysTmp != nil {
		return r.SysTmp
	}
	return systemTmp
}

// pressureRoots are the temp directories eligible for the shorter idle threshold: system directories, never one
// below them. Inside a protected entry (a TMPDIR under claude-*, say) the tmpKeep names no longer guard anything, and a
// TMPDIR elsewhere may hold work or the state of system services. A directory inside a home is none either.
func (r *Runner) pressureRoots() []string {
	var system []string
	for _, d := range r.sysTmp() {
		if real, err := filepath.EvalSymlinks(d); err == nil {
			system = append(system, real)
		}
	}
	return slices.DeleteFunc(r.tmpRoots(), func(dir string) bool {
		if r.TmpRoots == nil && !slices.Contains(system, dir) {
			return true
		}
		return slices.ContainsFunc(r.homes(), func(h string) bool { return inside([]string{dir}, h) })
	})
}

// tmpUse is the use of each filesystem that holds a temp directory of this machine, under the first such directory.
func (r *Runner) tmpUse() (out []TmpUse) {
	var seen []uint64
	for _, dir := range r.tmpRoots() {
		if fi, err := os.Stat(dir); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				dev := uint64(st.Dev) //nolint:unconvert // int32 on darwin
				if slices.Contains(seen, dev) {
					continue
				}
				seen = append(seen, dev)
			}
		}
		u := TmpUse{Path: dir, UsedPct: -1}
		if total, free, err := r.diskUse(dir); err == nil && total > 0 {
			u.UsedPct = usedPct(total, free)
		}
		out = append(out, u)
	}
	return out
}

// inUse scans this machine's processes once: their cwds, executables and open files. why is set when the cwds are not
// all known.
func (r *Runner) inUse() (paths []string, why string) {
	paths, why = r.processCwds("")
	if why != "" {
		return nil, why
	}
	open, why := r.openPaths() // a running binary and an open file count too
	return append(paths, open...), why
}

// cleanTmpLeftovers removes this user's build and test leftovers in the temp directories after tmpIdle, and entries of
// the factory's cache directories after userCacheIdle. Go build caches are left to cleanGoCaches.
func (r *Runner) cleanTmpLeftovers(ctx context.Context, rep *CleanReport, now time.Time) {
	var paths []string
	why, scanned := "", false
	busy := func(path string) string {
		if !scanned {
			scanned = true
			paths, why = r.inUse()
		}
		if why != "" {
			return why
		}
		if inside(paths, path) {
			return "a process uses it"
		}
		return ""
	}
	for _, dir := range r.tmpRoots() {
		removeStale(ctx, rep, cleanTmp, now, dir, tmpIdle, busy, func(name string) bool {
			return slices.ContainsFunc(tmpPatterns, func(p string) bool { ok, _ := filepath.Match(p, name); return ok })
		})
	}
	r.cleanTmpScratch(ctx, r.tmpRoots(), tmpScratchIdle, busy, nil, rep, now)
	// the containers themselves stay: sessions point TMPDIR and GOTMPDIR into them
	keep := []string{"tmp", "go", "build", "go-build", "mod"}
	other := func(name string) bool { return !slices.Contains(keep, name) }
	cache := filepath.Join(r.Env.UserHome, ".cache")
	for _, dir := range []string{"hivemill", "hivemill/tmp", "hivemill/go", "hivemill/go/tmp", "factory-gate"} {
		removeStale(ctx, rep, cleanTmp, now, filepath.Join(cache, dir), userCacheIdle, busy, other)
	}
}

// cleanTmpPressure shortens the idle threshold for known build/test leftovers.
// Pressure does not establish that arbitrary user files are disposable.
// Without the process cwds nothing goes.
func (r *Runner) cleanTmpPressure(ctx context.Context, pct int, rep *CleanReport, now time.Time) {
	if pct <= 0 {
		return
	}
	for _, dir := range r.pressureRoots() {
		total, free, err := r.diskUse(dir)
		if err != nil || total == 0 || usedPct(total, free) <= pct {
			continue
		}
		full := fmt.Sprintf("temp filesystem over %d%% used", pct)
		paths, why := r.inUse() // scanned here, right before the removals
		if why != "" {
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanTmp, Path: dir, Reason: full + ", pressure cleanup skipped: " + why})
			continue
		}
		paths = append(paths, r.homes()...)
		listed := map[string]bool{} // what the leftovers step already reported (a dry run leaves it there)
		for _, list := range [][]CleanItem{rep.Removed, rep.Kept} {
			for _, x := range list {
				listed[x.Path] = true
			}
		}
		from := len(rep.Removed)
		removeStale(ctx, rep, cleanTmp, now, dir, tmpPressIdle, func(path string) string {
			if inside(paths, path) {
				return "a process uses it"
			}
			return ""
		}, func(name string) bool {
			return slices.ContainsFunc(tmpPatterns, func(p string) bool { ok, _ := filepath.Match(p, name); return ok }) &&
				!listed[filepath.Join(dir, name)] &&
				!slices.ContainsFunc(tmpKeep, func(p string) bool { return strings.HasPrefix(name, p) })
		})
		r.cleanTmpScratch(ctx, []string{dir}, tmpPressIdle, func(path string) string {
			if inside(paths, path) {
				return "a process uses it"
			}
			return ""
		}, listed, rep, now)
		for i := from; i < len(rep.Removed); i++ {
			rep.Removed[i].Reason = full
		}
	}
}

// cleanTmpScratch removes the hivemill-* directories of each temp root and the per-session scratch directories of
// agent sessions (<root>/claude-<uid>/s/*) that nothing wrote for idle and no live process uses. skip are paths an
// earlier step already reported.
func (r *Runner) cleanTmpScratch(ctx context.Context, roots []string, idle time.Duration, busy func(string) string,
	skip map[string]bool, rep *CleanReport, now time.Time) {
	env, why := r.processEnvPaths()
	scratchBusy := func(path string) string {
		if why != "" {
			return why
		}
		if inside(env, path) {
			return "a running session uses it"
		}
		return busy(path)
	}
	for _, dir := range roots {
		removeStale(ctx, rep, cleanTmp, now, dir, idle, scratchBusy, func(name string) bool {
			ok, _ := filepath.Match("hivemill-*", name)
			return ok && !skip[filepath.Join(dir, name)]
		})
		sessions := filepath.Join(dir, "claude-"+strconv.Itoa(os.Getuid()), "s")
		removeStale(ctx, rep, cleanTmp, now, sessions, idle, scratchBusy, func(name string) bool {
			return !skip[filepath.Join(sessions, name)]
		})
	}
}

const scratchEnvUnknown = "cannot verify live session environment paths"

// A session may reference its scratchpad only through TMPDIR. Without procfs
// (notably on macOS), even a very old directory could still be in use.
func (r *Runner) processEnvPaths() (out []string, why string) {
	if r.scratchEnv != nil {
		return r.scratchEnv()
	}
	if _, err := os.ReadFile("/proc/self/environ"); err != nil {
		return nil, scratchEnvUnknown
	}
	files, _ := filepath.Glob("/proc/[0-9]*/environ")
	if len(files) == 0 {
		return nil, scratchEnvUnknown
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, kv := range strings.Split(string(b), "\x00") {
			if _, v, ok := strings.Cut(kv, "="); ok {
				for _, p := range strings.Split(v, ":") {
					if strings.HasPrefix(p, "/") {
						out = append(out, filepath.Clean(p))
					}
				}
			}
		}
	}
	return out, ""
}

// tmpTreeProtected preserves Git work, recent directory changes, and unreadable trees.
func tmpTreeProtected(ctx context.Context, root string, t time.Time) (found bool) {
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || err != nil || d.Name() == ".git" {
			found = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if fi, err := d.Info(); err != nil || fi.ModTime().After(t) {
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found
}

// removeStale removes the matching files and directories of dir that this user owns and nothing wrote for idle.
func removeStale(ctx context.Context, rep *CleanReport, kind string, now time.Time, dir string, idle time.Duration,
	busy func(string) string, match func(string) bool) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return
	}
	root, err := fsx.OpenRoot(real)
	if err != nil {
		rep.Errors = append(rep.Errors, kind+": "+err.Error())
		return
	}
	defer root.Close()
	ents, err := os.ReadDir(real)
	if err != nil {
		rep.Errors = append(rep.Errors, kind+": "+err.Error())
		return
	}
	for _, e := range ents {
		if ctx.Err() != nil {
			return
		}
		if !match(e.Name()) || !(e.IsDir() || e.Type().IsRegular()) {
			continue
		}
		path := filepath.Join(real, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || now.Sub(fi.ModTime()) < idle {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		size, err := fsx.Size(root, e.Name())
		if err != nil {
			rep.Kept = append(rep.Kept, CleanItem{Kind: kind, Path: path, Reason: "cannot be measured: " + err.Error()})
			continue
		}
		if !size.Newest.IsZero() && now.Sub(size.Newest) < idle {
			continue
		}
		// a new directory, a rename or an unpacked archive with old file times shows only in directory times
		if kind == cleanTmp && e.IsDir() && tmpTreeProtected(ctx, path, now.Add(-idle)) {
			continue
		}
		item := CleanItem{Kind: kind, Path: path, Bytes: size.Bytes}
		if why := busy(path); why != "" {
			rep.Kept = append(rep.Kept, CleanItem{Kind: kind, Path: path, Reason: why})
			continue
		}
		if !rep.DryRun {
			if e.IsDir() {
				makeWritable(path)
			}
			ident, err := root.Identity(e.Name())
			if err == nil {
				_, err = fsx.Remove(root, e.Name(), ident)
			}
			if err != nil {
				rep.Errors = append(rep.Errors, "remove "+path+": "+err.Error())
				continue
			}
		}
		rep.Removed = append(rep.Removed, item)
	}
}

// maestroDirs hold the output of Maestro UI test runs.
func (r *Runner) maestroDirs() []string {
	m := filepath.Join(r.Env.UserHome, ".maestro")
	return []string{filepath.Join(m, "tests"), filepath.Join(m, "screenshots"), filepath.Join(m, "recordings")}
}

// cleanMaestroOutput removes the Maestro output that nothing wrote for maestroKeep.
func (r *Runner) cleanMaestroOutput(ctx context.Context, rep *CleanReport, now time.Time) {
	home, err := filepath.EvalSymlinks(r.Env.UserHome)
	if err != nil {
		return
	}
	for _, dir := range r.maestroDirs() {
		real, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		// every entry goes here, so a link must not lead the clean into some other folder of the user's
		if rel, relErr := filepath.Rel(r.Env.UserHome, dir); err != nil || relErr != nil || real != filepath.Join(home, rel) {
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanMaestro, Path: dir, Reason: "reached through a link"})
			continue
		}
		removeStale(ctx, rep, cleanMaestro, now, dir, maestroKeep,
			func(string) string { return "" }, func(string) bool { return true })
	}
}

var (
	workspacePath = regexp.MustCompile(`<key>WorkspacePath</key>\s*<string>([^<]*)</string>`)
	worktreePath  = regexp.MustCompile(`^(.*/worktrees)/(G-\d+-T-\d+)(/|$)`)
	taskInName    = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(T-\d+)(?:$|[^0-9])`)
)

// cleanDerivedData removes the Xcode DerivedData of a task worktree that no longer exists (info.plist WorkspacePath).
func (r *Runner) cleanDerivedData(ctx context.Context, spec MachineSpec, rep *CleanReport) {
	dir, err := filepath.EvalSymlinks(filepath.Join(r.Env.UserHome, "Library", "Developer", "Xcode", "DerivedData"))
	if err != nil {
		return
	}
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		rep.Errors = append(rep.Errors, "deriveddata: "+err.Error())
		return
	}
	defer root.Close()
	ents, err := os.ReadDir(dir)
	if err != nil {
		rep.Errors = append(rep.Errors, "deriveddata: "+err.Error())
		return
	}
	for _, e := range ents {
		if ctx.Err() != nil || !e.IsDir() {
			continue
		}
		plist, err := os.ReadFile(filepath.Join(dir, e.Name(), "info.plist"))
		if err != nil {
			continue
		}
		m := workspacePath.FindSubmatch(plist)
		if m == nil {
			continue
		}
		w := worktreePath.FindStringSubmatch(html.UnescapeString(string(m[1])))
		if w == nil {
			continue
		}
		// the worktrees directory must be there: an unmounted volume says nothing about a worktree
		if _, err := os.Stat(w[1]); err != nil {
			continue
		}
		if _, err := os.Lstat(filepath.Join(w[1], w[2])); !errors.Is(err, fs.ErrNotExist) && !slices.Contains(spec.Gone, w[2]) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		size, err := fsx.Size(root, e.Name())
		if err != nil {
			continue
		}
		if !rep.DryRun {
			makeWritable(path)
			ident, err := root.Identity(e.Name())
			if err == nil {
				_, err = fsx.Remove(root, e.Name(), ident)
			}
			if err != nil {
				rep.Errors = append(rep.Errors, "remove "+path+": "+err.Error())
				continue
			}
		}
		rep.Removed = append(rep.Removed, CleanItem{Kind: cleanDerived, Path: path, Bytes: size.Bytes})
	}
}

// cleanSimulators deletes the simulator devices cloned for an ended task whose worktree is gone (the device name holds
// the task id) and then the unavailable ones. A booted device stays.
func (r *Runner) cleanSimulators(ctx context.Context, spec MachineSpec, rep *CleanReport) {
	if _, err := os.Stat(filepath.Join(r.Env.UserHome, "Library", "Developer", "CoreSimulator")); err != nil {
		return
	}
	simctl := func(args ...string) (int, string) {
		return r.Tools.Sh("/", 5*time.Minute, nil, append([]string{"xcrun", "simctl"}, args...)...)
	}
	rc, out := simctl("list", "-j")
	var list struct {
		Devices map[string][]struct{ Name, UDID, State, DataPath string }
	}
	if i := strings.Index(out, "{"); rc != 0 || i < 0 || json.NewDecoder(strings.NewReader(out[i:])).Decode(&list) != nil {
		rep.Errors = append(rep.Errors, "simctl list: "+firstLine(out))
		return
	}
	worktrees := filepath.Join(r.Env.Home, "worktrees")
	ents, err := os.ReadDir(worktrees)
	if err != nil {
		return // without the worktrees directory nothing says which worktrees are gone
	}
	present := map[string]bool{}
	for _, e := range ents {
		if m := worktreeName.FindStringSubmatch(e.Name()); m != nil && !slices.Contains(spec.Gone, e.Name()) {
			present[m[2]] = true
		}
	}
	for _, devices := range list.Devices {
		for _, d := range devices {
			m := taskInName.FindStringSubmatch(d.Name)
			if ctx.Err() != nil || m == nil || !slices.Contains(spec.Ended, m[1]) || present[m[1]] || d.UDID == "" {
				continue
			}
			path := d.Name + " " + d.UDID
			if d.State == "Booted" {
				rep.Kept = append(rep.Kept, CleanItem{Kind: cleanSim, Path: path, Reason: "booted"})
				continue
			}
			var size int64
			if d.DataPath != "" {
				size = dirSize(d.DataPath)
			}
			if !rep.DryRun {
				if rc, out := simctl("delete", d.UDID); rc != 0 {
					rep.Errors = append(rep.Errors, "simctl delete "+path+": "+firstLine(out))
					continue
				}
			}
			rep.Removed = append(rep.Removed, CleanItem{Kind: cleanSim, Path: path, Bytes: size})
		}
	}
	if !rep.DryRun {
		if rc, out := simctl("delete", "unavailable"); rc != 0 {
			rep.Errors = append(rep.Errors, "simctl delete unavailable: "+firstLine(out))
		}
	}
}

// Sizes of the categories that clean only measures: no category of their own removes them.
const (
	sizeDeps    = "deps"    // pnpm stores and node_modules under the factory worktrees
	sizeLogs    = "logs"    // the factory home logs dir
	sizeBackups = "backups" // the factory home backups dir
)

var (
	// sizeWalkLimit bounds the walk of one tree; a tree still walking after it is reported as unknown.
	sizeWalkLimit = 30 * time.Second
	// sizeTotalLimit bounds all walks of one machine together; what is left unwalked is unknown.
	sizeTotalLimit = 5 * time.Minute
	// otherDirMin is the size from which a directory that no category counts is listed under other.
	otherDirMin int64 = 1 << 30
)

// BigDir is a directory over otherDirMin that no category counts; Unknown is set when it could not be walked in time.
type BigDir struct {
	Path    string `json:"path"`
	MB      int64  `json:"mb"`
	Unknown bool   `json:"unknown,omitempty"`
}

// MachineUsage is what one machine's disk holds, as a dry run or a clean above diskWarnPct measured it.
type MachineUsage struct {
	TotalMB  int64            `json:"disk_total_mb"`
	UsedPct  int              `json:"disk_used_pct"` // -1 = unreadable
	SizesMB  map[string]int64 `json:"sizes_mb"`
	Unknown  []string         `json:"unknown,omitempty"`       // categories whose walk hit the time limit
	Branches map[string]int   `json:"task_branches,omitempty"` // local factory/ and codex/ branches per project clone
	Other    []BigDir         `json:"other,omitempty"`
}

// timedSize is the size of the regular files below dir; ok is false when the walk passed the time limit.
func timedSize(dir string, overall time.Time) (n int64, ok bool) {
	deadline := time.Now().Add(sizeWalkLimit)
	if overall.Before(deadline) {
		deadline = overall
	}
	ok = true
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if !time.Now().Before(deadline) {
			ok = false
			return fs.SkipAll
		}
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n, ok
}

// depDirs are the dependency stores: pnpm stores, and the node_modules at the top of each worktree or one level below.
func (r *Runner) depDirs() []string {
	h := r.Env.UserHome
	dirs := []string{filepath.Join(h, ".local", "share", "pnpm"), filepath.Join(h, ".pnpm-store"),
		filepath.Join(h, "Library", "pnpm"), filepath.Join(r.Env.Home, ".pnpm-store")}
	wts, _ := os.ReadDir(filepath.Join(r.Env.Home, "worktrees"))
	for _, w := range wts {
		wt := filepath.Join(r.Env.Home, "worktrees", w.Name())
		dirs = append(dirs, filepath.Join(wt, "node_modules"), filepath.Join(wt, ".pnpm-store"))
		subs, _ := os.ReadDir(wt)
		for _, s := range subs {
			if s.IsDir() && s.Name() != "node_modules" && !strings.HasPrefix(s.Name(), ".") {
				dirs = append(dirs, filepath.Join(wt, s.Name(), "node_modules"))
			}
		}
	}
	return dirs
}

// taskBranches counts the local factory/ and codex/ branches of each clone.
func (r *Runner) taskBranches(repos []string) map[string]int {
	out := map[string]int{}
	for _, repo := range repos {
		if fi, err := os.Stat(repo); err != nil || !fi.IsDir() {
			continue
		}
		if rc, list, _ := r.Tools.Git(repo, "for-each-ref", "--format=%(refname)", "refs/heads/factory/", "refs/heads/codex/"); rc == 0 {
			out[repo] = len(strings.Fields(list))
		}
	}
	return out
}

// repoPaths are the project clones the coordinator knows.
func (r *Runner) repoPaths() (out []string) {
	if r.Store == nil {
		return nil
	}
	sq, err := r.sq()
	if err != nil {
		return nil
	}
	ps, err := sq.Projects()
	if err != nil {
		return nil
	}
	for _, p := range ps {
		if p.RepoPath != "" && !slices.Contains(out, p.RepoPath) {
			out = append(out, p.RepoPath)
		}
	}
	return out
}

// measureUsage walks every category once, each tree within sizeWalkLimit, and lists the big directories no category counts.
func (r *Runner) measureUsage(repos []string) *MachineUsage {
	h := r.Env.UserHome
	dirs := map[string][]string{
		cleanWorktrees:   {filepath.Join(r.Env.Home, "worktrees")},
		cleanGoCache:     r.goCacheDirs(),
		cleanTranscripts: {filepath.Join(h, ".claude", "projects")},
		cleanAttic:       {r.atticDir()},
		cleanTmp:         {filepath.Join(h, ".cache", "hivemill", "tmp"), filepath.Join(h, ".cache", "hivemill", "go", "tmp")},
		cleanDerived:     {filepath.Join(h, "Library", "Developer", "Xcode", "DerivedData")},
		cleanSim:         {filepath.Join(h, "Library", "Developer", "CoreSimulator")},
		sizeDeps:         r.depDirs(),
		sizeLogs:         {filepath.Join(r.Env.Home, "logs")},
		sizeBackups:      {filepath.Join(r.Env.Home, "backups")},
	}
	if GOOS == "darwin" { // only cleaned there
		dirs[cleanMaestro] = r.maestroDirs()
	}
	roots := r.tmpRoots()
	for _, root := range roots {
		// a TMPDIR inside one of the cache directories is already counted
		if !slices.ContainsFunc(dirs[cleanTmp], func(d string) bool { return inside([]string{root}, d) }) {
			dirs[cleanTmp] = append(dirs[cleanTmp], root)
		}
	}
	overall := time.Now().Add(sizeTotalLimit) // all walks of one measure share it
	u := &MachineUsage{SizesMB: map[string]int64{}, UsedPct: -1}
	disk := r.Env.Home
	if _, err := os.Stat(disk); err != nil {
		disk = h
	}
	if total, free, err := r.diskUse(disk); err == nil && total > 0 {
		u.TotalMB, u.UsedPct = int64(total>>20), usedPct(total, free)
	}
	counted := map[string]int64{} // every counted directory, with its size
	for kind, list := range dirs {
		var n int64
		slow := false
		for _, d := range list {
			sz, ok := timedSize(d, overall)
			n += sz
			counted[filepath.Clean(d)] = sz
			slow = slow || !ok
		}
		if slow {
			u.Unknown = append(u.Unknown, kind)
		} else if n >= 1<<20 {
			u.SizesMB[kind] = n >> 20
		}
	}
	slices.Sort(u.Unknown)
	u.Branches = r.taskBranches(repos)

	// Of a temp root only the names clean removes count; the rest of it is looked at like any other directory.
	for _, root := range roots {
		delete(counted, filepath.Clean(root))
	}
	parents := []string{r.Env.Home, filepath.Join(h, ".cache")}
	if GOOS == "darwin" {
		parents = append(parents, filepath.Join(h, "Library", "Caches"))
	}
	parents = append(parents, roots...)
	seen := map[string]bool{}
	for _, p := range parents {
		ents, err := os.ReadDir(p)
		if err != nil {
			continue
		}
		for _, e := range ents {
			child := filepath.Join(p, e.Name())
			if !e.IsDir() || seen[child] || tmpNamed(e.Name()) && slices.Contains(roots, p) {
				continue
			}
			seen[child] = true
			if _, whole := counted[child]; whole || insideCounted(counted, child) {
				continue
			}
			n, ok := timedSize(child, overall)
			if !ok {
				u.Other = append(u.Other, BigDir{Path: child, Unknown: true})
				continue
			}
			for d, sz := range counted { // counted directories below the child are not other
				if strings.HasPrefix(d, child+"/") && !insideCounted(counted, d) {
					n -= sz
				}
			}
			if n >= otherDirMin {
				u.Other = append(u.Other, BigDir{Path: child, MB: n >> 20})
			}
		}
	}
	slices.SortFunc(u.Other, func(a, b BigDir) int { return cmp.Compare(b.MB, a.MB) })
	return u
}

// tmpNamed reports whether clean's temp step removes entries of this name.
func tmpNamed(name string) bool {
	for _, p := range tmpPatterns {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

// insideCounted reports whether dir is below one of the counted directories.
func insideCounted(counted map[string]int64, dir string) bool {
	for d := range counted {
		if strings.HasPrefix(dir, d+"/") {
			return true
		}
	}
	return false
}

func (c *CleanReport) usage(machine string, u *MachineUsage) {
	if c.Usage == nil {
		c.Usage = map[string]*MachineUsage{}
	}
	c.Usage[machine] = u
	c.sizes(machine, u.SizesMB)
}

// printUsage writes one table per machine: disk, then each category in MB, largest first.
func (c *CleanReport) printUsage(w io.Writer) {
	names := make([]string, 0, len(c.Usage))
	for m := range c.Usage {
		names = append(names, m)
	}
	slices.Sort(names)
	for _, m := range names {
		u := c.Usage[m]
		pct := "unknown"
		if u.UsedPct >= 0 {
			pct = strconv.Itoa(u.UsedPct) + "%"
		}
		fmt.Fprintf(w, "sizes on %s: disk %d MB total, %s used\n", m, u.TotalMB, pct)
		kinds := make([]string, 0, len(u.SizesMB))
		for k := range u.SizesMB {
			kinds = append(kinds, k)
		}
		slices.SortFunc(kinds, func(a, b string) int {
			return cmp.Or(cmp.Compare(u.SizesMB[b], u.SizesMB[a]), cmp.Compare(a, b))
		})
		for _, k := range kinds {
			fmt.Fprintf(w, "  %-12s %8d MB\n", k, u.SizesMB[k])
		}
		for _, k := range u.Unknown {
			fmt.Fprintf(w, "  %-12s %8s\n", k, "unknown")
		}
		repos := make([]string, 0, len(u.Branches))
		for p := range u.Branches {
			repos = append(repos, p)
		}
		slices.Sort(repos)
		for _, p := range repos {
			fmt.Fprintf(w, "  task branches %d in %s\n", u.Branches[p], p)
		}
		for _, d := range u.Other {
			if d.Unknown {
				fmt.Fprintf(w, "  other        %8s %s\n", "unknown", d.Path)
			} else {
				fmt.Fprintf(w, "  other        %8d MB %s\n", d.MB, d.Path)
			}
		}
	}
}

func (r *Runner) fullDisk(path string) bool {
	total, free, err := r.diskUse(path)
	return err == nil && total > 0 && usedPct(total, free) > diskWarnPct
}

// LocalClean is `hivemill local clean`: it cleans this machine as the coordinator's spec says and opens no DB.
func (r *Runner) LocalClean(ctx context.Context, spec MachineSpec, now time.Time) (*CleanReport, error) {
	if !filepath.IsAbs(spec.Home) || filepath.Clean(spec.Home) == "/" {
		return nil, fmt.Errorf("%w: not a factory home: %q", ErrRefused, spec.Home)
	}
	r.Env.Home = filepath.Clean(spec.Home)
	rep := &CleanReport{DryRun: spec.DryRun}
	if len(spec.Attic) > 0 { // a call of its own: the coordinator holds the task locks for it
		for _, a := range spec.Attic {
			r.atticRemote(a, rep)
		}
		return rep, nil
	}
	r.expireAttic(rep, now)
	r.cleanHere(ctx, spec, func() string { return spec.Gate }, rep, now)
	projects := filepath.Join(r.Env.UserHome, ".claude", "projects")
	if ents, err := os.ReadDir(projects); err == nil {
		var names []string
		for _, e := range ents {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		cutoff := now.Add(-time.Duration(spec.TranscriptD) * 24 * time.Hour)
		for _, wt := range spec.Transcripts {
			if m := worktreeName.FindStringSubmatch(wt); m != nil && spec.TranscriptD > 0 {
				gzipTranscripts(ctx, projects, r.transcriptDirs(names, m[1], m[2]), cutoff, rep)
			}
		}
	}
	disk := r.Env.Home
	if _, err := os.Stat(disk); err != nil {
		disk = r.Env.UserHome
	}
	if spec.DryRun || r.fullDisk(disk) { // a scheduled clean below the level measures nothing
		rep.usage("", r.measureUsage(spec.Repos))
	}
	return rep, ctx.Err()
}

// atticRemote saves and removes one ended worktree of a clone-mode machine. Its Path in the report is the name.
func (r *Runner) atticRemote(a AtticWorktree, rep *CleanReport) {
	m := worktreeName.FindStringSubmatch(a.Name)
	if m == nil {
		return
	}
	wt := filepath.Join(r.Env.Home, "worktrees", a.Name)
	keep := func(why string) {
		rep.Kept = append(rep.Kept, CleanItem{Kind: cleanWorktrees, Path: a.Name, Reason: why})
	}
	if _, err := os.Lstat(wt); errors.Is(err, fs.ErrNotExist) {
		rep.Absent = append(rep.Absent, a.Name)
		return
	}
	if fi, err := os.Lstat(filepath.Join(wt, ".git")); err != nil || !fi.IsDir() {
		keep("not a task clone")
		return
	}
	cwds, why := r.processCwds("")
	if why == "" && inside(cwds, wt) {
		why = "a process has its cwd inside"
	}
	if why != "" {
		keep(why)
		return
	}
	root, err := fsx.OpenRoot(filepath.Dir(wt))
	if err != nil {
		keep(err.Error())
		return
	}
	defer root.Close()
	size, err := fsx.Size(root, a.Name)
	if err != nil {
		keep("cannot measure: " + err.Error())
		return
	}
	if !rep.DryRun {
		if err := r.atticSave(wt, m[2], a.Base, false); err != nil {
			keep("attic: " + err.Error())
			return
		}
		makeWritable(wt)
		ident, err := root.Identity(a.Name)
		if err == nil {
			_, err = fsx.Remove(root, a.Name, ident)
		}
		if err != nil {
			keep("remove: " + err.Error())
			return
		}
	}
	rep.Removed = append(rep.Removed, CleanItem{Kind: cleanAttic, Path: a.Name, Bytes: size.Bytes, Reason: "saved to the attic first"})
}

// askMachine runs `hivemill local clean` on a session machine over its runner command.
// A stopped daemon does not wait for it: the call itself ends with its own timeout.
func (r *Runner) askMachine(ctx context.Context, machine string, spec MachineSpec) (*CleanReport, error) {
	if !validMachine(machine) {
		return nil, errors.New("not a machine name")
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	clone := r.cloneMode(machine)
	type answer struct {
		rc  int
		out string
	}
	done := make(chan answer, 1)
	go func() {
		if clone {
			home := path.Dir(spec.Home)
			// hc refuses a timeout over 600 s (2026-11-27: every remote clean failed with invalid_params)
			rc, out, errs := r.rsh(machine, "", 10*time.Minute, "exec "+shlex.Quote(remoteBin(home))+" local clean "+shlex.Quote(string(b)))
			if rc != 0 {
				out += errs
			}
			done <- answer{rc, out}
			return
		}
		// hc exec accepts at most 600 s (2026-11-27: every shared-home machine clean failed with invalid_params)
		rc, out := r.Tools.Sh("/", 11*time.Minute, nil, "hc", "exec", "--on", machine, "--timeout", "600",
			"sh", "-c", `PATH="`+remotePATH+`"; export PATH; exec hivemill local clean "$1"`, "sh", string(b))
		done <- answer{rc, out}
	}()
	var rc int
	var out string
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case a := <-done:
		rc, out = a.rc, a.out
	}
	for _, line := range strings.Split(out, "\n") {
		var rep CleanReport
		if rest, ok := strings.CutPrefix(line, cleanReportLine); ok && rc == 0 && json.Unmarshal([]byte(rest), &rep) == nil {
			return &rep, nil
		}
	}
	return nil, fmt.Errorf("exit %d: %s", rc, firstLine(out))
}

// cleanReportLine marks the report in the output of `hivemill local clean`.
const cleanReportLine = "clean-report "

// WriteLine writes the report for the coordinator that asked.
func (c *CleanReport) WriteLine(w io.Writer) error {
	b, err := json.Marshal(c)
	if err == nil {
		_, err = fmt.Fprintf(w, "%s%s\n", cleanReportLine, b)
	}
	return err
}

// cleanMachines has every other session machine clean itself.
func (r *Runner) cleanMachines(ctx context.Context, dryRun bool, ended []string, rep *CleanReport, now time.Time) {
	machines := r.otherMachines()
	if len(machines) == 0 {
		return
	}
	runs, err := r.Store.Runs()
	if err != nil {
		rep.Errors = append(rep.Errors, "machines: "+err.Error())
		return
	}
	cutoff := now.Add(-time.Duration(cfgInt(r.Store, "transcript_keep_d")) * 24 * time.Hour)
	for _, m := range machines {
		if ctx.Err() != nil {
			return
		}
		on := map[string]bool{} // the tasks that ran there: the machine hears of no others
		for _, x := range runs {
			if x.Machine == m {
				on[x.Task] = true
			}
		}
		spec := r.machineSpec(dryRun, slices.DeleteFunc(slices.Clone(ended), func(t string) bool { return !on[t] }))
		clone := r.cloneMode(m)
		if clone {
			home, err := r.remoteHomeOf(m)
			if err != nil {
				rep.Skipped = append(rep.Skipped, m+": "+err.Error())
				if !dryRun && ctx.Err() == nil {
					r.recordCleanRun(m, now, err)
				}
				continue
			}
			spec.Home = remoteBase(home)
			disk := r.probeDisk(m)
			if disk.Pressure {
				rep.Pressure = append(rep.Pressure, r.machinePressure(m, disk))
			}
			r.atticMachine(ctx, m, spec, runs, rep, disk.Pressure, now)
		}
		spec.Gate = r.gateRunning(m)
		if !clone && spec.Gate == "" { // it shares the caches with this machine
			spec.Gate = r.gateHere()
		}
		if clone { // a shared home has its transcripts gzipped from here
			for _, x := range runs {
				if t := parseTS(x.Ended); x.Machine == m && !Active(x.State) && !t.IsZero() && t.Before(cutoff) {
					spec.Transcripts = append(spec.Transcripts, x.Goal+"-"+x.Task)
				}
			}
		}
		spec.Ended, spec.Transcripts = newest(spec.Ended), newest(spec.Transcripts)
		got, err := r.askMachine(ctx, m, spec)
		if err != nil {
			rep.Skipped = append(rep.Skipped, m+": "+err.Error())
			if !dryRun && ctx.Err() == nil {
				r.recordCleanRun(m, now, err)
			}
			continue
		}
		if !dryRun {
			var merr error
			if len(got.Errors) > 0 {
				merr = errors.New(got.Errors[0])
			}
			r.recordCleanRun(m, now, merr)
		}
		rep.merge(m, got)
	}
}

// cleanRun is what the last cleans of one machine did.
type cleanRun struct {
	OK    int64  `json:"ok,omitempty"`  // unix time of the last success
	Err   string `json:"err,omitempty"` // the error of the last try; empty after a success
	At    int64  `json:"at"`            // unix time of the last try
	Since int64  `json:"since"`         // unix time of the first try: a machine that never succeeded is stale from here
}

// recordCleanRun saves the outcome of a clean of one machine (err nil = it succeeded).
func (r *Runner) recordCleanRun(machine string, now time.Time, err error) {
	runs := map[string]cleanRun{}
	_ = json.Unmarshal([]byte(r.Store.Meta(cleanRunMeta)), &runs)
	known := append([]string{r.Machine(), machine}, r.otherMachines()...)
	maps.DeleteFunc(runs, func(m string, _ cleanRun) bool { return !slices.Contains(known, m) }) // a machine that left starts afresh
	c := runs[machine]
	c.At = now.Unix()
	if c.Since == 0 {
		c.Since = c.At
	}
	if err == nil {
		c.OK, c.Err = now.Unix(), ""
	} else {
		c.Err = firstLine(err.Error())
	}
	runs[machine] = c
	if b, merr := json.Marshal(runs); merr == nil {
		_ = r.Store.SetMeta(cleanRunMeta, string(b))
	}
}

// cleanCheck is the health warning for machines whose clean has not succeeded for cleanStaleN intervals. A machine
// with a first failed try counts from that try, one with no record at all from the daemon start (or from when clean was
// switched on); none is checked while clean_every_min is off.
func (r *Runner) cleanCheck(now time.Time) *OwnerAlert {
	if v := strings.TrimSpace(r.Store.Cfg("clean_every_min")); v == "off" || v == "0" {
		return nil
	}
	every := time.Duration(cfgInt(r.Store, "clean_every_min")) * time.Minute
	if every <= 0 {
		return nil
	}
	runs := map[string]cleanRun{}
	if raw := r.Store.Meta(cleanRunMeta); raw != "" && json.Unmarshal([]byte(raw), &runs) != nil {
		return nil
	}
	known := append([]string{r.Machine()}, r.otherMachines()...) // a machine that left session_machines is forgotten
	names := make([]string, 0, len(runs))
	for m := range runs {
		if slices.Contains(known, m) {
			names = append(names, m)
		}
	}
	slices.Sort(names)
	var stale, lines []string
	for _, m := range names {
		c := runs[m]
		ref := c.OK
		if ref == 0 {
			ref = c.Since
		}
		if ref == 0 || now.Sub(time.Unix(ref, 0)) <= cleanStaleN*every {
			continue
		}
		last := "never succeeded"
		if c.OK > 0 {
			last = "last success " + time.Unix(c.OK, 0).UTC().Format("2006-01-02 15:04") + " UTC"
		}
		stale = append(stale, m)
		lines = append(lines, fmt.Sprintf("  %s: %s; last error: %s", m, last, or(c.Err, "none recorded")))
	}
	// A machine with no entry at all never ran a clean: counted from the daemon start.
	if start, err := strconv.ParseInt(r.Store.Meta(cleanStartMeta), 10, 64); err == nil && start > 0 && now.Sub(time.Unix(start, 0)) > cleanStaleN*every {
		for _, m := range known {
			if _, ok := runs[m]; !ok && !slices.Contains(stale, m) {
				stale = append(stale, m)
				lines = append(lines, fmt.Sprintf("  %s: never cleaned (no clean recorded)", m))
			}
		}
	}
	if len(stale) == 0 {
		return nil
	}
	return &OwnerAlert{Kind: "hivemill-clean", Ref: fmt.Sprintf("clean has not succeeded for %d intervals on %s", cleanStaleN, strings.Join(stale, ", ")),
		Text: fmt.Sprintf("clean has not succeeded for %d x clean_every_min (%s):\n%s", cleanStaleN, every, strings.Join(lines, "\n"))}
}

// newest keeps the last specTasks entries.
func newest(s []string) []string { return s[max(0, len(s)-specTasks):] }

// merge adds the report of a session machine, with its name in front of the paths.
func (c *CleanReport) merge(machine string, got *CleanReport) {
	for _, x := range got.Removed {
		x.Path = machine + ":" + x.Path
		c.Removed = append(c.Removed, x)
	}
	for _, x := range got.Kept {
		x.Path = machine + ":" + x.Path
		c.Kept = append(c.Kept, x)
	}
	for _, e := range got.Errors {
		c.Errors = append(c.Errors, machine+": "+e)
	}
	for _, u := range got.Tmp {
		u.Machine = machine
		c.Tmp = append(c.Tmp, u)
	}
	for _, s := range got.TmpSessions {
		s.Machine = machine
		c.TmpSessions = append(c.TmpSessions, s)
	}
	if u := got.Usage[""]; u != nil {
		c.usage(machine, u)
	} else if s := got.Sizes[""]; s != nil {
		c.sizes(machine, s)
	}
}

func (c *CleanReport) sizes(machine string, s map[string]int64) {
	if c.Sizes == nil {
		c.Sizes = map[string]map[string]int64{}
	}
	c.Sizes[machine] = s
}

// atticMachine saves and removes the ended worktrees a clone-mode machine still holds (removeRemoteWorktrees keeps the
// dirty and unpushed ones). Their task locks are held meanwhile, so no run can start on them. Under disk pressure a
// failed task's worktree goes after clean_pressure_age_h too, though spec.Ended lists it only after
// clean_attic_after_d days; a reserved task keeps its worktree always.
func (r *Runner) atticMachine(ctx context.Context, machine string, spec MachineSpec, runs []Run, rep *CleanReport, pressure bool, now time.Time) {
	var locks []*runnerLock
	defer func() {
		for _, l := range locks {
			l.Close()
		}
	}()
	byName := map[string]string{} // worktree name -> task
	for _, x := range runs {
		name := x.Goal + "-" + x.Task
		under := path.Join(spec.Home, "worktrees", name)
		if !x.cloned() || x.RemoteGone || x.Machine != machine || x.Worktree != under ||
			// the lock of an unfinished task is never taken: under pressure only a failed run joins the ended ones
			(!slices.Contains(spec.Ended, x.Task) && (!pressure || x.State != Failed || !r.failedEnded(x.Task, now))) {
			continue
		}
		l := r.lock(x.Task, false)
		if l == nil {
			continue
		}
		locks = append(locks, l)
		run, err := r.Store.Run(x.Task)
		status, updated, serr := r.Store.TaskState(x.Task)
		if err != nil || serr != nil || run == nil || Active(run.State) || run.RemoteGone || run.Worktree != under || r.reservedWork(x.Task) != "" ||
			(status != "done" && status != "cancelled" && !failedTask(status, run)) || !r.atticAgedUnder(run, updated, now, pressure) {
			continue
		}
		spec.Attic = append(spec.Attic, AtticWorktree{Name: name, Base: run.Base})
		byName[name] = x.Task
		if len(spec.Attic) == specAttic {
			break // the rest on the next pass
		}
	}
	if len(spec.Attic) == 0 {
		return
	}
	spec.Ended, spec.Transcripts = nil, nil
	got, err := r.askMachine(ctx, machine, spec)
	if err != nil {
		rep.Skipped = append(rep.Skipped, machine+": attic: "+err.Error())
		return
	}
	if !spec.DryRun {
		gone := slices.Clone(got.Absent)
		for _, x := range got.Removed {
			gone = append(gone, x.Path)
		}
		for _, name := range gone {
			if run, err := r.Store.Run(byName[name]); err == nil && run != nil {
				run.RemoteDone, run.RemoteGone = true, true
				if err := r.Store.PutRun(run); err != nil {
					rep.Errors = append(rep.Errors, run.Task+": "+err.Error())
				}
			}
		}
	}
	rep.merge(machine, got)
}

// diskUsage is what the last clean saw of the machines' disks.
type diskUsage struct {
	Disks []MachineDisk               `json:"disks"`
	Sizes map[string]map[string]int64 `json:"sizes_mb"`
	Tmp   []TmpUse                    `json:"tmp"`
}

func (r *Runner) recordDiskUsage(rep *CleanReport) {
	if r.fullDisk(r.Env.Home) {
		rep.usage(r.Machine(), r.measureUsage(r.repoPaths()))
	}
	// a machine that was not cleaned this time keeps its last temp readings: its warning is not resolved
	tmp := slices.Clone(rep.Tmp)
	var last diskUsage
	if json.Unmarshal([]byte(r.Store.Meta(diskUsageMeta)), &last) == nil {
		for _, x := range last.Tmp {
			if slices.ContainsFunc(rep.Disks, func(d MachineDisk) bool { return d.Machine == x.Machine }) &&
				!slices.ContainsFunc(rep.Tmp, func(u TmpUse) bool { return u.Machine == x.Machine }) {
				tmp = append(tmp, x)
			}
		}
	}
	if b, err := json.Marshal(diskUsage{Disks: rep.Disks, Sizes: rep.Sizes, Tmp: tmp}); err == nil {
		_ = r.Store.SetMeta(diskUsageMeta, string(b))
	}
}

// diskCheck is the health warning for machines whose disk the last clean saw above diskWarnPct.
func (r *Runner) diskCheck() *OwnerAlert {
	var u diskUsage
	if json.Unmarshal([]byte(r.Store.Meta(diskUsageMeta)), &u) != nil {
		return nil
	}
	var names, lines []string
	for _, d := range u.Disks {
		if d.UsedPct <= diskWarnPct {
			continue
		}
		sizes := u.Sizes[d.Machine]
		kinds := slices.Clone(cleanKinds)
		for k := range sizes {
			if !slices.Contains(kinds, k) {
				kinds = append(kinds, k)
			}
		}
		slices.SortStableFunc(kinds, func(a, b string) int { return cmp.Or(cmp.Compare(sizes[b], sizes[a]), cmp.Compare(a, b)) })
		var top []string
		for _, k := range kinds[:3] {
			if sizes[k] > 0 {
				top = append(top, fmt.Sprintf("%s %.1f GB", k, float64(sizes[k])/1024))
			}
		}
		biggest := "sizes unknown"
		if len(top) > 0 {
			biggest = "biggest: " + strings.Join(top, ", ")
		}
		names = append(names, d.Machine)
		lines = append(lines, fmt.Sprintf("  %s: %d%% used; %s", d.Machine, d.UsedPct, biggest))
	}
	if len(names) == 0 {
		return nil
	}
	return &OwnerAlert{Kind: "hivemill-disk", Ref: fmt.Sprintf("disk above %d%% on %s", diskWarnPct, strings.Join(names, ", ")),
		Text: fmt.Sprintf("disk above %d%% (see `hivemill clean --dry-run`):\n%s", diskWarnPct, strings.Join(lines, "\n"))}
}

// TmpUses is the use of every temp filesystem: of this machine now, of the session machines as the last clean saw it.
func (r *Runner) TmpUses() []TmpUse {
	me := r.Machine()
	out := r.tmpUse()
	for i := range out {
		out[i].Machine = me
	}
	var u diskUsage
	if json.Unmarshal([]byte(r.Store.Meta(diskUsageMeta)), &u) == nil {
		for _, x := range u.Tmp {
			if x.Machine != me {
				out = append(out, x)
			}
		}
	}
	return out
}

// tmpCheck is the health warning for temp filesystems above tmpWarnPct.
func (r *Runner) tmpCheck() *OwnerAlert {
	var names, lines []string
	for _, u := range r.TmpUses() {
		if u.UsedPct > tmpWarnPct {
			names = append(names, u.Machine+" "+u.Path)
			lines = append(lines, "  "+u.String())
		}
	}
	if len(names) == 0 {
		return nil
	}
	return &OwnerAlert{Kind: "hivemill-tmp", Ref: fmt.Sprintf("temp above %d%% on %s", tmpWarnPct, strings.Join(names, ", ")),
		Text: fmt.Sprintf("temp filesystem above %d%% (see `hivemill clean --dry-run`):\n%s", tmpWarnPct, strings.Join(lines, "\n"))}
}

// earlyCandidate says whether early disk pressure may take the worktree of a task: no active or held run, not the
// mirror of a clone-mode run, and an open task is one of staleStatuses. A reserved task is checked after the lock.
func (r *Runner) earlyCandidate(status string, run *Run) (why string, ok bool) {
	why = "task is " + status
	switch {
	case run != nil && (Active(run.State) || run.State == Held):
		return "a run of the task is " + run.State, false
	case run != nil && run.cloned():
		return why + ", the mirror of a clone-mode run", false
	case status != "done" && status != "cancelled" && !failedTask(status, run) && !slices.Contains(staleStatuses, status):
		return why, false
	}
	return "", true
}
