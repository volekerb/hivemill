package hm

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/kit/clean/fsx"
)

// The Claude session temp folder (<temp root>/claude-<uid>/s) can fill a disk in under a day. The clean report lists
// the largest sessions in it, and a disk at or over disk_trim_pct sheds them by size, largest first.

const (
	tmpSizeSessions = 10               // sessions listed in the report
	tmpSizeChildren = 3                // largest child paths listed per session
	tmpSizeRecent   = 30 * time.Minute // a session written to more recently is never trimmed by size
)

// TmpSession is one session directory of the Claude session temp folder, with its largest children.
type TmpSession struct {
	Machine string     `json:"machine"`
	Path    string     `json:"path"`
	Owner   string     `json:"owner"` // the task or session it belongs to, when the name or a live process tells it
	Bytes   int64      `json:"bytes"`
	Newest  time.Time  `json:"newest"`
	Top     []TmpChild `json:"top"`
}

// TmpChild is one child path of a session directory.
type TmpChild struct {
	Path   string    `json:"path"`
	Bytes  int64     `json:"bytes"`
	Newest time.Time `json:"newest"`
}

var tmpTaskID = regexp.MustCompile(`(?:^|[^A-Za-z0-9])([Tt]-\d+)`)

// tmpSessionsDir is where the sessions of this user live below a temp root.
func tmpSessionsDir(root string) string {
	return filepath.Join(root, "claude-"+strconv.Itoa(os.Getuid()), "s")
}

// tmpSizeOf measures one entry of dir: its bytes and newest write.
func tmpSizeOf(dir, name string) (fsx.SizeInfo, error) {
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return fsx.SizeInfo{}, err
	}
	defer root.Close()
	return fsx.Size(root, name)
}

type tmpSized struct {
	path string
	size fsx.SizeInfo
}

// tmpEntries lists the directories of dir with their sizes, largest first. Entries that cannot be measured are
// reported in rep.Errors.
func tmpEntries(ctx context.Context, rep *CleanReport, dir string, quiet bool) []tmpSized {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		if !quiet {
			rep.Errors = append(rep.Errors, cleanTmp+": "+err.Error())
		}
		return nil
	}
	var out []tmpSized
	for _, e := range ents {
		if ctx.Err() != nil {
			break
		}
		if !e.IsDir() && !e.Type().IsRegular() {
			continue
		}
		size, err := tmpSizeOf(real, e.Name())
		if err != nil {
			if quiet {
				continue
			}
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanTmp, Path: filepath.Join(real, e.Name()), Reason: "cannot be measured: " + err.Error()})
			continue
		}
		out = append(out, tmpSized{filepath.Join(real, e.Name()), size})
	}
	slices.SortStableFunc(out, func(a, b tmpSized) int { return cmp.Compare(b.size.Bytes, a.size.Bytes) })
	return out
}

// tmpOwner names the task or session a session directory belongs to: a task id in its name or in its largest paths,
// else "live process" when one uses it.
func tmpOwner(s TmpSession, used []string) string {
	if m := tmpTaskID.FindStringSubmatch(filepath.Base(s.Path)); m != nil {
		return strings.ToUpper(m[1])
	}
	for _, c := range s.Top {
		if m := tmpTaskID.FindStringSubmatch(c.Path[len(s.Path):]); m != nil {
			return strings.ToUpper(m[1])
		}
	}
	if inside(used, s.Path) {
		return "live process"
	}
	return "unknown"
}

// reportTmpSessions lists the largest session directories of each temp root.
func (r *Runner) reportTmpSessions(ctx context.Context, rep *CleanReport) {
	var used []string
	if paths, why := r.inUse(); why == "" {
		used = append(paths, processEnvPaths()...)
	}
	for _, root := range r.tmpRoots() {
		dir := tmpSessionsDir(root)
		for i, e := range tmpEntries(ctx, rep, dir, true) {
			if i >= tmpSizeSessions {
				break
			}
			// no machine here: a session machine has no factory DB to name itself; Clean and the merge name it
			s := TmpSession{Path: e.path, Bytes: e.size.Bytes, Newest: e.size.Newest}
			for j, c := range tmpEntries(ctx, rep, e.path, true) {
				if j >= tmpSizeChildren {
					break
				}
				s.Top = append(s.Top, TmpChild{Path: c.path, Bytes: c.size.Bytes, Newest: c.size.Newest})
			}
			s.Owner = tmpOwner(s, used)
			rep.TmpSessions = append(rep.TmpSessions, s)
		}
	}
}

// lines writes the session as the lines the owner reads.
func (s TmpSession) lines(w io.Writer) {
	fmt.Fprintf(w, "temp session %s:%s (%d MB, written %s, %s)\n", s.Machine, s.Path, s.Bytes>>20,
		s.Newest.Format(time.RFC3339), s.Owner)
	for _, c := range s.Top {
		fmt.Fprintf(w, "  %s (%d MB, written %s)\n", c.Path, c.Bytes>>20, c.Newest.Format(time.RFC3339))
	}
}

// cleanTmpSizeTrim removes session directories, largest first, while the disk of a temp root is at or over
// spec.DiskTrimPct, even when they are younger than the idle age. It never touches a session a process uses (cwd, open
// file or a path in its environment), one that holds a git repo or worktree, or one written in the last 30 minutes. Under
// the level nothing happens.
func (r *Runner) cleanTmpSizeTrim(ctx context.Context, spec MachineSpec, rep *CleanReport, now time.Time) {
	if spec.DiskTrimPct <= 0 {
		return
	}
	// the environments of the running sessions are read from /proc: without it (macOS) a live session's scratchpad is
	// known only by its cwd and open files, so the recent window is the pressure idle age instead of 30 minutes
	recent := tmpSizeRecent
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		recent = tmpPressIdle
	}
	for _, root := range r.tmpRoots() {
		total, free, err := r.diskUse(root)
		if err != nil || total == 0 || usedPct(total, free) < spec.DiskTrimPct {
			continue
		}
		dir := tmpSessionsDir(root)
		cands := tmpEntries(ctx, rep, dir, false)
		if len(cands) == 0 {
			continue
		}
		paths, why := r.inUse() // scanned here, right before the removals
		if why != "" {
			rep.Kept = append(rep.Kept, CleanItem{Kind: cleanTmp, Path: dir, Reason: "disk over disk_trim_pct, size trim skipped: " + why})
			continue
		}
		paths = append(paths, processEnvPaths()...)
		listed := map[string]bool{}
		for _, x := range rep.Removed {
			listed[x.Path] = true
			if rep.DryRun && x.Kind == cleanTmp && inside([]string{dir}, x.Path) {
				free += uint64(x.Bytes) // a dry run leaves it there, but a real run would have freed it
			}
		}
		for _, x := range rep.Kept {
			listed[x.Path] = true
		}
		for _, c := range cands {
			if ctx.Err() != nil || usedPct(total, free) < spec.DiskTrimPct {
				break
			}
			if listed[c.path] {
				continue
			}
			// holds a repo, was written lately, or cannot be read
			if info, err := os.Lstat(c.path); err != nil || !info.IsDir() || tmpTreeProtected(ctx, c.path, now.Add(-recent)) ||
				now.Sub(c.size.Newest) < recent {
				rep.Kept = append(rep.Kept, CleanItem{Kind: cleanTmp, Path: c.path, Reason: "disk over disk_trim_pct: holds a git repo, was written lately or cannot be read"})
				continue
			}
			reason := fmt.Sprintf("disk %d%% used, at or over disk_trim_pct %d: largest first, %d MB", usedPct(total, free), spec.DiskTrimPct, c.size.Bytes>>20)
			from := len(rep.Removed)
			removeStale(ctx, rep, cleanTmp, now, dir, 0, func(p string) string {
				if inside(paths, p) {
					return "a process uses it"
				}
				return ""
			}, func(name string) bool { return name == filepath.Base(c.path) })
			if len(rep.Removed) > from {
				rep.Removed[from].Reason = reason
				free += uint64(rep.Removed[from].Bytes)
			}
		}
	}
}
