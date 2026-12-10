package hm

// `hivemill update [--check]` (G-094 step 1): build the newest main commit whose main CI passed in a scratch worktree
// and install it next to the build it replaces. `hivemill update --rollback` and the daemon's start check (step 3) put
// the previous build back when the new one does not come back healthy. The daemon runs it by itself every
// update_every_min (step 4, AutoUpdate) and restarts on the new build (step 2).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SelfUpdateOpts is one `update`.
type SelfUpdateOpts struct {
	Check  bool
	Reason string // Rollback: why (the owner alert names it)
	BinDir string // installed hivemill ("" = ~/.local/bin)
	LibDir string // installed worker-guard ("" = ~/.local/lib/factory)
	Out    io.Writer
	// Target, when set, is the commit to install (the daemon resolved it): no second fetch or pick.
	Target string
	// Stop, when set, ends the update before each build and before the swap (the daemon is stopping).
	Stop func() bool
	// Did, when set, receives what the update did: installed, up to date, marked bad or stopped.
	Did *string
}

// BuildRecord is state/hivemill/build.json.
type BuildRecord struct {
	Installed      string `json:"installed"`
	Previous       string `json:"previous"`
	At             string `json:"at"`
	PendingRestart bool   `json:"pending_restart"`
	// Starts counts daemon starts while pending_restart is true; the third without a completed pass rolls back.
	Starts int `json:"starts,omitempty"`
	// StartedAt is the first daemon start of the pending build: update_health_min counts from it.
	StartedAt string `json:"started_at,omitempty"`
	// Bad lists commits rolled back: update never installs one again (newest last, at most suBadKeep).
	Bad []string `json:"bad,omitempty"`
	// Machines is the commit installed on each clone-mode session machine; MachineFails counts failed pushes (G-094 step 5).
	Machines     map[string]string      `json:"machines,omitempty"`
	MachineFails map[string]MachineFail `json:"machine_fails,omitempty"`
}

const (
	suBadKeep   = 20 // bad commits remembered
	suMaxStarts = 3  // daemon starts of a pending build without a completed pass, then rollback
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// suFindGo is a test seam: the go the build uses.
var suFindGo = func(r *Runner) (string, error) { return r.findGo() }

func suStep(step string, err error) error { return fmt.Errorf("update: %s: %w", step, err) }

// SelfUpdate runs the update. Any failed step before the swap leaves the installed binaries as they were.
func (r *Runner) SelfUpdate(o SelfUpdateOpts) error {
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	bin, lib := r.suPaths(o)
	home := r.Env.Home
	state := r.Env.StateDir()

	did := func(what string) {
		if o.Did != nil {
			*o.Did = what
		}
	}
	stopped := func() bool { return o.Stop != nil && o.Stop() }
	// (1) fetch origin main, (2) the newest main commit whose main CI run passed
	var target, installed string
	if o.Target != "" {
		target, installed = o.Target, r.suInstalled(state, bin)
	} else {
		var err error
		if target, installed, err = r.suResolve(bin); err != nil {
			return err
		}
	}
	old, err := readBuildRecord(state)
	if err != nil && !os.IsNotExist(err) { // a corrupt record would lose its bad-commit list
		return suStep("pick", fmt.Errorf("%v: fix or remove it first", err))
	}
	if old.isBad(target) { // rolled back: wait for a newer CI-green commit
		did("marked bad")
		fmt.Fprintf(out, "target %s is marked bad (rolled back); waiting for a newer CI-green main commit\n", short(target))
		return nil
	}

	// (3) up to date, or --check
	behind := "unknown"
	if installed != "" {
		if rc, _, _ := r.Tools.Git(home, "merge-base", "--is-ancestor", target, installed); rc == 0 {
			fmt.Fprintf(out, "up to date: installed %s, target %s\n", short(installed), short(target))
			did("up to date")
			r.updateMachines(state, bin, installed, out)
			return nil
		}
		if rc, n, _ := r.Tools.Git(home, "rev-list", "--count", installed+".."+target); rc == 0 {
			if _, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				behind = strings.TrimSpace(n)
			}
		}
	}
	if o.Check {
		in := "unknown"
		if installed != "" {
			in = short(installed)
		}
		fmt.Fprintf(out, "installed %s\ntarget %s\ncommits behind %s\n", in, short(target), behind)
		return nil
	}

	// (4) build both binaries at the target in a scratch worktree
	builds := filepath.Join(state, "builds")
	if err := os.MkdirAll(builds, 0o755); err != nil {
		return suStep("build", err)
	}
	lockRelease, err := suLock(state)
	if err != nil {
		return suStep("build", err)
	}
	released := false
	release := func() { // updateMachines takes the lock itself: released first
		if !released {
			released = true
			lockRelease()
		}
	}
	defer release()
	// read again under the lock: a rollback since the first read added to the bad list
	if old, err = readBuildRecord(state); err != nil && !os.IsNotExist(err) {
		return suStep("pick", fmt.Errorf("%v: fix or remove it first", err))
	}
	if old.isBad(target) {
		did("marked bad")
		fmt.Fprintf(out, "target %s is marked bad (rolled back); waiting for a newer CI-green main commit\n", short(target))
		return nil
	}
	// the last install has not completed a pass yet: keep its previous build, the last one known to run, as previous
	keepPrev := false
	if old.PendingRestart {
		if _, err := os.Stat(filepath.Join(builds, "previous", "hivemill")); err == nil {
			keepPrev = true
		}
	}
	wt := filepath.Join(builds, short(target))
	_ = os.RemoveAll(wt)
	r.Tools.Git(home, "worktree", "prune")
	if rc, _, errs := r.Tools.Git(home, "worktree", "add", "--detach", wt, target); rc != 0 {
		return suStep("build", fmt.Errorf("git worktree add: exit %d: %s", rc, firstLine(errs)))
	}
	defer func() {
		r.Tools.Git(home, "worktree", "remove", "--force", wt)
		_ = os.RemoveAll(wt)
	}()
	if stopped() {
		did("stopped")
		return nil
	}
	goBin, err := suFindGo(r)
	if err != nil {
		return suStep("build", err)
	}
	env := goBuildEnv(os.Environ())
	newHM, newGuard := filepath.Join(wt, ".out-hivemill"), filepath.Join(wt, ".out-worker-guard")
	if rc, out := r.Tools.Sh(filepath.Join(wt, "go"), 10*time.Minute, env, goBin, "build", "-trimpath", "-o", newHM, "./cmd/hivemill"); rc != 0 {
		if stopped() { // a stop signal killed the child: the commit is not to blame
			did("stopped")
			return nil
		}
		return r.suFailed(target, suStep("build", fmt.Errorf("go build hivemill: exit %d: %s", rc, firstLine(out))))
	}
	if stopped() {
		did("stopped")
		return nil
	}
	if rc, out := r.Tools.Sh(filepath.Join(wt, "go"), 10*time.Minute, env, goBin, "build", "-buildvcs=false", "-trimpath", "-o", newGuard, "./cmd/worker-guard"); rc != 0 {
		if stopped() { // a stop signal killed the child: the commit is not to blame
			did("stopped")
			return nil
		}
		return r.suFailed(target, suStep("build", fmt.Errorf("go build worker-guard: exit %d: %s", rc, firstLine(out))))
	}

	// (5) smoke: the new binary must report the target commit
	rc2, vout := r.Tools.Sh("", time.Minute, nil, newHM, "--version")
	if rc2 != 0 || !strings.Contains(vout, short(target)) {
		if stopped() { // a stop signal killed the child: the commit is not to blame
			did("stopped")
			return nil
		}
		return r.suFailed(target, suStep("smoke", fmt.Errorf("%s --version: exit %d, want commit %s (a build that cannot stamp the git revision reports unknown): %s", filepath.Base(newHM), rc2, short(target), firstLine(vout))))
	}

	if stopped() { // the swap and build.json write are not cut short: a stop waits for them
		did("stopped")
		return nil
	}
	// (6) keep the current binaries as the previous build, then swap the new ones in by rename
	prev, prevTmp := filepath.Join(builds, "previous"), filepath.Join(builds, "previous.tmp")
	if err := os.RemoveAll(prevTmp); err != nil {
		return suStep("install", err)
	}
	if err := os.MkdirAll(prevTmp, 0o755); err != nil {
		return suStep("install", err)
	}
	pairs := [][2]string{{newHM, filepath.Join(bin, "hivemill")}, {newGuard, filepath.Join(lib, "worker-guard")}}
	had := map[string]bool{}
	for _, p := range pairs {
		if _, err := os.Stat(p[1]); err == nil {
			had[p[1]] = true
			if err := copyFileMode(p[1], filepath.Join(prevTmp, filepath.Base(p[1]))); err != nil {
				return suStep("install", err)
			}
		}
	}
	for _, d := range []string{bin, lib} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return suStep("install", err)
		}
	}
	// restore puts the saved binaries back (and removes ones that were new) after a failed swap
	saved := prevTmp // where the saved binaries live; moves to prev once promoted
	restore := func() {
		for _, p := range pairs {
			if had[p[1]] {
				if copyFileMode(filepath.Join(saved, filepath.Base(p[1])), p[1]+".new") == nil {
					os.Rename(p[1]+".new", p[1])
				}
			} else {
				os.Remove(p[1])
			}
		}
	}
	for _, p := range pairs {
		staged := p[1] + ".new"
		if err := copyFileMode(p[0], staged); err != nil {
			restore()
			return suStep("install", err)
		}
		if err := os.Rename(staged, p[1]); err != nil {
			os.Remove(staged)
			restore()
			return suStep("install", err)
		}
	}
	// worker-guard.stamp is the builder's and tracks the home checkout (docs/worker-guard-go.md): left alone here.
	// previous is swapped first and build.json written last; a failure undoes the binaries and previous.
	prevInRec := installed
	if keepPrev {
		prevInRec = old.Previous
		rec := BuildRecord{Installed: target, Previous: prevInRec, At: time.Now().UTC().Format(time.RFC3339), PendingRestart: true, Bad: old.Bad, Machines: old.Machines, MachineFails: old.MachineFails}
		if err := writeBuildRecord(state, rec); err != nil {
			restore()
			_ = os.RemoveAll(prevTmp)
			return suStep("install", err)
		}
		_ = os.RemoveAll(prevTmp)
		fmt.Fprintf(out, "installed %s (was %s, not yet run; previous stays %s); restart pending\n", short(target), short(installed), short(prevInRec))
		release()
		did("installed")
		if !stopped() { // a stopped daemon's machines get the build at its next up-to-date check
			r.updateMachines(state, bin, target, out)
		}
		return nil
	}
	prevOld := prev + ".old"
	_ = os.RemoveAll(prevOld)
	hadPrev := os.Rename(prev, prevOld) == nil
	undoPrev := func() {
		_ = os.RemoveAll(prev)
		if hadPrev {
			os.Rename(prevOld, prev)
		}
	}
	if err := os.Rename(prevTmp, prev); err != nil {
		undoPrev()
		restore()
		return suStep("install", err)
	}
	saved = prev
	rec := BuildRecord{Installed: target, Previous: installed, At: time.Now().UTC().Format(time.RFC3339), PendingRestart: true, Bad: old.Bad, Machines: old.Machines, MachineFails: old.MachineFails}
	if err := writeBuildRecord(state, rec); err != nil {
		restore() // before undoPrev: the saved binaries are read from previous
		undoPrev()
		return suStep("install", err)
	}
	_ = os.RemoveAll(prevOld)
	fmt.Fprintf(out, "installed %s (was %s, %s commits behind); restart pending\n", short(target), short(installed), behind)
	release()
	did("installed")
	if !stopped() {
		r.updateMachines(state, bin, target, out)
	}
	return nil
}

// suResolve fetches main from the remote of the install source that is the hivemill repo (the remote-tracking ref
// only, never the home checkout or its working tree) and returns the newest main commit whose main CI run passed and
// the installed commit ("" = unknown).
func (r *Runner) suResolve(bin string) (target, installed string, err error) {
	home := r.Env.Home
	remote, slug, serr := r.suSource()
	if serr != nil {
		return "", "", suStep("source", serr)
	}
	if rc, _, errs := r.Tools.Git(home, "fetch", remote, "main"); rc != 0 {
		return "", "", suStep("fetch", fmt.Errorf("git fetch %s main: exit %d: %s", remote, rc, firstLine(errs)))
	}
	if target, err = r.suPick(home, remote, slug); err != nil {
		return "", "", suStep("pick", err)
	}
	return target, r.suInstalled(r.Env.StateDir(), bin), nil
}

// errSuNoSource marks an install source that has no remote for the hivemill repo.
var errSuNoSource = errors.New("update source not tracking main")

// suRepoName is the repository name an update source remote must point at (any owner: forks are sources too).
const suRepoName = "hivemill"

// suSourceFix is the one step that makes the update source track main.
const suSourceFix = "add the hivemill repo as a remote (git remote add upstream https://github.com/volekerb/hivemill.git) in the install source checkout, or reinstall from a clone of it"

// suSource is the remote of the install source checkout whose URL is the hivemill repo, with its OWNER/NAME. origin
// comes first. The checkout may be on any branch and origin may point elsewhere. A source that is not a git checkout,
// or has no such remote, gives errSuNoSource with the reason.
func (r *Runner) suSource() (remote, slug string, err error) {
	home := r.Env.Home
	rc, out, errs := r.Tools.Git(home, "remote")
	if rc != 0 {
		return "", "", fmt.Errorf("%w: %s is not a git checkout (%s)", errSuNoSource, home, firstLine(errs))
	}
	names := strings.Fields(out)
	sort.SliceStable(names, func(i, j int) bool { return names[i] == "origin" && names[j] != "origin" })
	for _, n := range names {
		rc, url, _ := r.Tools.Git(home, "remote", "get-url", n)
		if rc != 0 {
			continue
		}
		if sl := suSlug(strings.TrimSpace(url)); sl != "" && strings.EqualFold(path.Base(sl), suRepoName) {
			return n, sl, nil
		}
	}
	return "", "", fmt.Errorf("%w: no remote of %s is the hivemill repo", errSuNoSource, home)
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	if s == "" {
		return "none"
	}
	return s
}

// suSlug is OWNER/NAME of a GitHub remote URL (https form; factory git is https only).
func suSlug(url string) string {
	url = strings.TrimSuffix(strings.TrimSuffix(url, "/"), ".git")
	var s string
	switch {
	case strings.HasPrefix(url, "https://github.com/"):
		s = strings.TrimPrefix(url, "https://github.com/")
	default:
		return ""
	}
	if strings.Count(s, "/") != 1 {
		return ""
	}
	return s
}

// suPick is the newest commit of origin/main (first parent) with a passed main CI run: a passed tests.yml push run, or
// the green head of this runner's own main CI of the repo (mainCI.Green), which is the only main CI of a project whose
// gate runs locally. Without it such a runner never finds a commit to install.
func (r *Runner) suPick(home, remote, slug string) (string, error) {
	rc, out, errs := r.Tools.Git(home, "rev-list", "--first-parent", "-n", "50", remote+"/main")
	if rc != 0 {
		return "", fmt.Errorf("git rev-list %s/main: exit %d: %s", remote, rc, firstLine(errs))
	}
	rc, gout, gerrs := r.Tools.GH("", "run", "list", "-R", slug, "--workflow", "tests.yml", "--branch", "main", "--event", "push",
		"--limit", "50", "--json", "status,conclusion,headSha")
	local := r.suLocalGreen(slug)
	if rc != 0 && len(local) == 0 {
		return "", fmt.Errorf("gh run list: exit %d: %s", rc, firstLine(gerrs))
	}
	var runs []struct{ Status, Conclusion, HeadSha string }
	if rc == 0 {
		if err := json.Unmarshal([]byte(gout), &runs); err != nil && len(local) == 0 {
			return "", fmt.Errorf("gh run list: unreadable output: %v", err)
		}
	}
	green, seen := map[string]bool{}, map[string]bool{}
	for _, x := range runs { // newest first: the latest run of a sha decides
		if seen[x.HeadSha] {
			continue
		}
		seen[x.HeadSha] = true
		green[x.HeadSha] = x.Status == "completed" && x.Conclusion == "success"
	}
	for _, c := range local { // this runner tested exactly that head; a push run of the same head decides before it
		if !seen[c] {
			green[c] = true
		}
	}
	for _, c := range strings.Fields(out) {
		if shaRe.MatchString(c) && green[c] {
			return c, nil
		}
	}
	return "", fmt.Errorf("no recent main commit has a passed main CI run")
}

// suLocalGreen is the green heads this runner's own main CI recorded for the repo slug (one per project of that repo).
func (r *Runner) suLocalGreen(slug string) []string {
	files, _ := filepath.Glob(filepath.Join(r.mainCIDir(), "*.json"))
	var out []string
	for _, f := range files {
		m, err := r.readMainCI(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil || m.Green == "" || !strings.EqualFold(m.Slug, slug) || !shaRe.MatchString(m.Green) {
			continue
		}
		out = append(out, m.Green)
	}
	return out
}

// suInstalled is the installed commit as the installed binary reports it ("" = unknown). build.json only supplies the
// full sha when it agrees with the binary: another install path leaves it stale.
func (r *Runner) suInstalled(state, bin string) string {
	rc, out := r.Tools.Sh("", time.Minute, nil, filepath.Join(bin, "hivemill"), "--version")
	if rc != 0 {
		return ""
	}
	i := strings.Index(out, "(git ")
	if i < 0 {
		return ""
	}
	head, _, _ := strings.Cut(out[i+5:], ")")
	rev := strings.Fields(head)
	if len(rev) == 0 || rev[0] == "unknown" || len(rev) > 1 { // a modified build never counts as the commit it was built from
		return ""
	}
	if b, err := os.ReadFile(filepath.Join(state, "build.json")); err == nil {
		var rec BuildRecord
		if json.Unmarshal(b, &rec) == nil && strings.HasPrefix(rec.Installed, rev[0]) {
			return rec.Installed
		}
	}
	if rc, full, _ := r.Tools.Git(r.Env.Home, "rev-parse", "--verify", rev[0]+"^{commit}"); rc == 0 && shaRe.MatchString(strings.TrimSpace(full)) {
		return strings.TrimSpace(full)
	}
	return ""
}

func copyFileMode(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o755)
}

// suPaths are the installed hivemill's and worker-guard's directories.
func (r *Runner) suPaths(o SelfUpdateOpts) (bin, lib string) {
	bin, lib = o.BinDir, o.LibDir
	if bin == "" {
		bin = filepath.Join(r.Env.UserHome, ".local", "bin")
	}
	if lib == "" {
		lib = filepath.Join(r.Env.UserHome, ".local", "lib", "factory")
	}
	return bin, lib
}

func readBuildRecord(state string) (BuildRecord, error) {
	var rec BuildRecord
	b, err := os.ReadFile(filepath.Join(state, "build.json"))
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return BuildRecord{}, fmt.Errorf("build.json: %w", err)
	}
	return rec, nil
}

func writeBuildRecord(state string, rec BuildRecord) error {
	if n := len(rec.Bad); n > suBadKeep {
		rec.Bad = rec.Bad[n-suBadKeep:]
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	return writeFile(filepath.Join(state, "build.json"), string(b)+"\n", 0o644)
}

func (rec BuildRecord) isBad(sha string) bool {
	for _, b := range rec.Bad {
		if b == sha {
			return true
		}
	}
	return false
}

// suAlert raises one owner alert naming this runner by its RunnerID (never a host name).
func (r *Runner) suAlert(title, text string) {
	if r.Store == nil { // no factory DB: alert_cmd and the runner id cannot be read
		return
	}
	text = "runner " + r.RunnerID() + ": " + text
	if _, err := r.Alert(title, text); err != nil {
		fmt.Fprintf(os.Stderr, "hivemill: alert: %v\n", err)
	}
	_ = r.Log.Emit("update.alert", nil, Event{Data: map[string]any{"title": title, "why": text}})
}

// errSuBuild marks an update error of a failed build or smoke: the commit itself is broken.
var errSuBuild = errors.New("the build of the target failed")

// suBuildErr is a build or smoke failure (errors.Is errSuBuild); its message is the step's.
type suBuildErr struct{ error }

func (e suBuildErr) Is(t error) bool { return t == errSuBuild }

// suFailed alerts the owner that an update's build or smoke failed and returns err.
func (r *Runner) suFailed(target string, err error) error {
	r.suAlert("hivemill update failed", fmt.Sprintf("update to %s failed, the installed build stays: %v", short(target), err))
	return suBuildErr{err}
}

// suLock takes update.lock (one update, rollback or build.json change at a time); release removes it.
func suLock(state string) (release func(), err error) {
	if err := os.MkdirAll(state, 0o755); err != nil {
		return nil, err
	}
	lock := filepath.Join(state, "update.lock")
	// a flock: the OS drops it when its holder dies, so a crashed update never blocks a rollback. A short wait covers
	// the daemon and health --alert touching build.json at the same moment.
	for i := 0; ; i++ {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			f.Close()
			if i >= 20 {
				return nil, fmt.Errorf("another update is running (%s is locked)", lock)
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		// the holder before us removes the file on release: lock the file that is at the path now
		var a, b syscall.Stat_t
		if syscall.Fstat(int(f.Fd()), &a) != nil || syscall.Stat(lock, &b) != nil || a.Ino != b.Ino || a.Dev != b.Dev {
			f.Close()
			continue
		}
		_ = f.Truncate(0)
		fmt.Fprintf(f, "%d\n", os.Getpid())
		return func() {
			os.Remove(lock) // before the unlock: a waiter then finds a new file at the path
			f.Close()
		}, nil
	}
}

// Rollback (`hivemill update --rollback`) swaps the previous build back in by rename, marks the commit it replaces
// bad in build.json and raises one owner alert naming this runner and o.Reason.
func (r *Runner) Rollback(o SelfUpdateOpts, now time.Time) error {
	release, err := suLock(r.Env.StateDir())
	if err != nil {
		return suStep("rollback", err)
	}
	defer release()
	return r.rollbackLocked(o, now)
}

// rollbackLocked is Rollback under update.lock.
func (r *Runner) rollbackLocked(o SelfUpdateOpts, now time.Time) error {
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	bin, lib := r.suPaths(o)
	state := r.Env.StateDir()
	prev := filepath.Join(state, "builds", "previous")
	rec, err := readBuildRecord(state)
	if err != nil && !os.IsNotExist(err) {
		return suStep("rollback", err)
	}
	if _, err := os.Stat(filepath.Join(prev, "hivemill")); err != nil {
		return suStep("rollback", fmt.Errorf("no previous build in %s", prev))
	}
	// stage every file and keep the current one as .undo first, then rename: a failure puts back what was swapped
	type swap struct{ src, dst string } // src "" = not installed before the update: remove dst
	var swaps []swap
	for _, p := range [][2]string{{"hivemill", bin}, {"worker-guard", lib}} {
		s := swap{filepath.Join(prev, p[0]), filepath.Join(p[1], p[0])}
		if _, err := os.Stat(s.src); err != nil {
			s.src = ""
		}
		swaps = append(swaps, s)
	}
	cleanup := func() {
		for _, s := range swaps {
			os.Remove(s.dst + ".new")
			os.Remove(s.dst + ".undo")
		}
	}
	for _, s := range swaps {
		if _, err := os.Stat(s.dst); err == nil {
			if err := copyFileMode(s.dst, s.dst+".undo"); err != nil {
				cleanup()
				return suStep("rollback", err)
			}
		}
		if s.src != "" {
			if err := copyFileMode(s.src, s.dst+".new"); err != nil {
				cleanup()
				return suStep("rollback", err)
			}
		}
	}
	for i, s := range swaps {
		var err error
		if s.src != "" {
			err = os.Rename(s.dst+".new", s.dst)
		} else if err = os.Remove(s.dst); os.IsNotExist(err) {
			err = nil
		}
		if err != nil {
			for _, d := range swaps[:i] { // put the swapped files back
				if _, e := os.Stat(d.dst + ".undo"); e == nil {
					os.Rename(d.dst+".undo", d.dst)
				}
			}
			cleanup()
			return suStep("rollback", err)
		}
	}
	cleanup()
	bad := rec.Installed
	if bad != "" && !rec.isBad(bad) {
		rec.Bad = append(rec.Bad, bad)
	}
	rec.Installed, rec.Previous = rec.Previous, ""
	rec.At, rec.PendingRestart, rec.Starts, rec.StartedAt = now.UTC().Format(time.RFC3339), false, 0, ""
	if err := writeBuildRecord(state, rec); err != nil {
		return suStep("rollback", err)
	}
	_ = os.RemoveAll(prev) // installed again: a second rollback has nothing to go back to
	reason := strings.TrimSpace(o.Reason)
	if reason == "" {
		reason = "rolled back by hand"
	}
	r.suAlert("hivemill update rolled back", fmt.Sprintf("build %s rolled back to %s and marked bad: %s", short(bad), short(rec.Installed), reason))
	fmt.Fprintf(out, "rolled back %s to %s; %s marked bad; restart the hivemill service to run it\n", short(bad), short(rec.Installed), short(bad))
	return nil
}

// UpdateHealth applies the new-build rule while build.json has pending_restart: a daemon start (start) counts; the
// third start without a completed pass, or no completed pass update_health_min after the latest start, rolls back.
// Before any start (health --alert) the minutes count from the install or the old daemon's last good pass, whichever
// is later: a heartbeat means the restart has not happened yet. It reports whether it rolled back. The daemon calls
// it at start and after a pass that did not complete; `health --alert` calls it too, so a build whose daemon never
// starts is still caught.
func (r *Runner) UpdateHealth(o SelfUpdateOpts, now time.Time, start bool) (bool, error) {
	state := r.Env.StateDir()
	if _, err := os.Stat(filepath.Join(state, "build.json")); err != nil {
		return false, nil
	}
	release, err := suLock(state)
	if err != nil {
		return false, err
	}
	defer release()
	rec, err := readBuildRecord(state)
	if err != nil {
		return false, err
	}
	if !rec.PendingRestart {
		return false, nil
	}
	if start {
		rec.Starts++
		rec.StartedAt = now.UTC().Format(time.RFC3339) // each start gets the full window: time with no daemon is no failure
	}
	why := ""
	since := ""
	switch {
	case start || r.inDaemon:
		since = rec.StartedAt // the daemon judges its own build after each pass that did not complete
	case rec.Starts == 0:
		// health --alert while no daemon has started the build: a service that never comes up is caught. The clock
		// starts at the install or at the last good pass of the old daemon, whichever is later, so an old daemon
		// still running (or a restart gap of seconds) is no failure.
		since = rec.At
		if r.Store != nil {
			if ts, err := strconv.ParseInt(r.Store.Meta("heartbeat"), 10, 64); err == nil {
				if hb := time.Unix(ts, 0).UTC().Format(time.RFC3339); hb > since {
					since = hb
				}
			}
		}
	}
	// health --alert leaves a started build to its daemon (a slow first pass is no failure); a hung one still trips
	// the dead-man health alert
	if rec.Starts >= suMaxStarts {
		why = fmt.Sprintf("%d daemon starts without a completed pass", rec.Starts)
	} else if at, err := time.Parse(time.RFC3339, since); err == nil {
		if lim := time.Duration(r.suHealthMin()) * time.Minute; lim > 0 && now.Sub(at) >= lim {
			why = fmt.Sprintf("no completed pass within update_health_min (%s)", lim)
		}
	}
	if why == "" {
		if start {
			return false, writeBuildRecord(state, rec)
		}
		return false, nil
	}
	if start { // the count survives a failed rollback
		_ = writeBuildRecord(state, rec)
	}
	o.Reason = why
	if err := r.rollbackLocked(o, now); err != nil {
		return false, fmt.Errorf("%w: %v", ErrUpdateRollback, err)
	}
	return true, nil
}

// ErrUpdateReplaced is UpdatePassed's error when build.json no longer names the build the daemon started with.
var ErrUpdateReplaced = errors.New("update: the build was replaced on disk")

// ErrUpdateRollback is an UpdateHealth error after the rule was applied (a start is counted) and the rollback failed.
var ErrUpdateRollback = errors.New("update health: rollback failed")

// suHealthMin is update_health_min; 0 or off = no time limit.
func (r *Runner) suHealthMin() int {
	if r.Store == nil {
		n, _ := strconv.Atoi(Defaults["update_health_min"])
		return n
	}
	if strings.EqualFold(strings.TrimSpace(r.Store.Cfg("update_health_min")), "off") {
		return 0
	}
	return cfgInt(r.Store, "update_health_min")
}

// UpdatePassed clears pending_restart after the first completed pass of the build the daemon started with (installed):
// a build installed after that start still has to prove itself.
func (r *Runner) UpdatePassed(installed string) error {
	state := r.Env.StateDir()
	release, err := suLock(state)
	if err != nil {
		return err
	}
	defer release()
	rec, err := readBuildRecord(state)
	if err != nil {
		return err
	}
	if rec.Installed != installed { // rolled back or replaced since the pass began: the daemon runs a stale build
		return fmt.Errorf("%w: build.json names %s", ErrUpdateReplaced, short(rec.Installed))
	}
	if !rec.PendingRestart {
		return nil
	}
	rec.PendingRestart, rec.Starts = false, 0
	return writeBuildRecord(state, rec)
}

// UpdateReplaced reports whether build.json no longer names installed, the build this daemon started with pending:
// a rollback by `health --alert` or `update --rollback` put another build on disk, so the daemon exits.
func (r *Runner) UpdateReplaced(installed string) bool {
	rec, err := readBuildRecord(r.Env.StateDir())
	return err == nil && rec.Installed != installed
}

// autoUpdateState is the daemon's update trigger (G-094 step 4): when it last tried, and the run in flight.
type autoUpdateState struct {
	mu   sync.Mutex
	last time.Time      // the last attempt started (zero = none yet)
	busy bool           // an attempt runs in this process
	wg   sync.WaitGroup // the attempt in flight; the daemon waits for it before it exits
}

// Test seams: the daemon's update check (target, installed), the install of that target when main is ahead (it sets
// *o.Did), and the push of the installed build to the session machines when nothing is new.
var (
	suAutoResolve = func(r *Runner, o SelfUpdateOpts) (target, installed string, err error) {
		bin, _ := r.suPaths(o)
		return r.suResolve(bin)
	}
	suAutoInstall  = func(r *Runner, o SelfUpdateOpts) error { return r.SelfUpdate(o) }
	suAutoMachines = func(r *Runner, installed string) {
		bin, _ := r.suPaths(SelfUpdateOpts{})
		r.updateMachines(r.Env.StateDir(), bin, installed, io.Discard)
	}
)

// suAutoFailed is the file naming the commit whose automatic update failed: it is not tried again.
func suAutoFailed(state string) string { return filepath.Join(state, "update-failed") }

// suAutoEvery is update_every_min; 0, off or unreadable = the daemon never updates by itself.
func (r *Runner) suAutoEvery() time.Duration {
	if r.Store == nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(r.Store.Cfg("update_every_min")))
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Minute
}

// suHivemillHome reports whether the factory home is a checkout of the hivemill repository: the only home an update
// can build from.
func (r *Runner) suHivemillHome() bool {
	for _, p := range []string{".git", filepath.Join("go", "cmd", "hivemill"), filepath.Join("go", "cmd", "worker-guard")} {
		if _, err := os.Stat(filepath.Join(r.Env.Home, p)); err != nil {
			return false
		}
	}
	return true
}

// AutoUpdate is the daemon's update trigger, called after each pass: at most once per update_every_min it starts one
// update in its own goroutine, never with drain on, never while a new build has not proven itself (its rollback may
// still come), never over a dev or modified build and never beside another update. It reports whether it started
// one. The restart is the daemon's (step 2).
func (r *Runner) AutoUpdate(ctx context.Context, now time.Time) bool {
	every := r.suAutoEvery()
	if ctx.Err() != nil || every == 0 || r.Draining() || !r.suHivemillHome() {
		return false
	}
	if rec, err := readBuildRecord(r.Env.StateDir()); err == nil && rec.PendingRestart {
		return false
	}
	a := &r.autoUpdate
	a.mu.Lock()
	if a.busy || (!a.last.IsZero() && now.Sub(a.last) < every) {
		a.mu.Unlock()
		return false
	}
	a.busy, a.last = true, now
	a.wg.Add(1)
	a.mu.Unlock()
	go func() {
		defer a.wg.Done()
		defer func() { a.mu.Lock(); a.busy = false; a.mu.Unlock() }()
		r.autoUpdateOnce(ctx)
	}()
	return true
}

// AutoUpdateWait waits for the update AutoUpdate started, if one runs: a stopped daemon's update ends before its next
// build or the swap, so the wait is at most one build step or the swap.
func (r *Runner) AutoUpdateWait() { r.autoUpdate.wg.Wait() }

// autoUpdateOnce is one attempt under state/hivemill/auto-update.lock (never two daemon attempts at once, across
// processes too; a manual update and this one serialize on update.lock inside SelfUpdate). It logs update.check with
// installed, target and result. Only a failed build or smoke of a commit (one owner alert) keeps that commit from being
// tried again; any other error (fetch, a held update.lock) is retried at the next interval.
func (r *Runner) autoUpdateOnce(ctx context.Context) {
	state := r.Env.StateDir()
	emit := func(installed, target, result string) {
		_ = r.Log.Emit("update.check", nil, Event{Data: map[string]any{"installed": short(installed), "target": short(target), "result": result}})
	}
	if err := os.MkdirAll(state, 0o755); err != nil {
		emit("", "", "error: "+err.Error())
		return
	}
	f, err := os.OpenFile(filepath.Join(state, "auto-update.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		emit("", "", "error: "+err.Error())
		return
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		emit("", "", "busy: another update runs")
		return
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	var did string
	o := SelfUpdateOpts{Stop: func() bool { return ctx.Err() != nil }, Did: &did}
	if ctx.Err() != nil {
		return
	}
	target, installed, err := suAutoResolve(r, o)
	if errors.Is(err, errSuNoSource) { // nothing to fetch from: health names the step, the update does nothing
		emit(installed, target, "skipped: "+errSuNoSource.Error())
		return
	}
	if err != nil {
		emit(installed, target, "error: "+err.Error())
		return
	}
	if installed == "" { // a dev or modified build (or one that cannot say): only the owner replaces it, by hand
		emit(installed, target, "skipped: installed build unknown or modified")
		return
	}
	// a daemon not running the installed build (a dev binary, or one not yet restarted) would never restart onto
	// the new one, and its pending_restart would hold every later update
	if cur := runningBuild(); cur == "" || cur == "dev" || !strings.HasPrefix(installed, cur) {
		emit(installed, target, "skipped: the daemon does not run the installed build")
		return
	}
	upToDate := target == "" || installed == target
	if !upToDate {
		rc, _, _ := r.Tools.Git(r.Env.Home, "merge-base", "--is-ancestor", target, installed)
		upToDate = rc == 0
	}
	if upToDate {
		emit(installed, target, "up to date")
		if ctx.Err() != nil {
			return
		}
		suAutoMachines(r, installed) // a session machine whose push failed gets the build now
		return
	}
	if b, err := os.ReadFile(suAutoFailed(state)); err == nil && strings.TrimSpace(string(b)) == target {
		emit(installed, target, "skipped: failed before")
		return
	}
	if rec, err := readBuildRecord(state); err == nil && rec.isBad(target) {
		emit(installed, target, "skipped: marked bad")
		return
	}
	o.Target = target
	if err := suAutoInstall(r, o); err != nil {
		if errors.Is(err, errSuBuild) { // the install alerted the owner once: this commit is not tried again
			_ = writeFile(suAutoFailed(state), target+"\n", 0o644)
		}
		emit(installed, target, "failed: "+err.Error())
		r.printf("update: %v\n", err)
		return
	}
	if did == "installed" {
		_ = os.Remove(suAutoFailed(state))
	}
	if did == "" {
		did = "done"
	}
	emit(installed, target, did)
}
