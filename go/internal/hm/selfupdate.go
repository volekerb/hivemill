package hm

// `hivemill update [--check]` (G-094 step 1): build the newest main commit whose main CI passed in a scratch worktree
// and install it next to the build it replaces. Restart, rollback and the automatic trigger are later steps.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SelfUpdateOpts is one `update`.
type SelfUpdateOpts struct {
	Check  bool
	BinDir string // installed hivemill ("" = ~/.local/bin)
	LibDir string // installed worker-guard ("" = ~/.local/lib/factory)
	Out    io.Writer
}

// BuildRecord is state/hivemill/build.json.
type BuildRecord struct {
	Installed      string `json:"installed"`
	Previous       string `json:"previous"`
	At             string `json:"at"`
	PendingRestart bool   `json:"pending_restart"`
	// Machines is the commit installed on each clone-mode session machine; MachineFails counts failed pushes (G-094 step 5).
	Machines     map[string]string      `json:"machines,omitempty"`
	MachineFails map[string]MachineFail `json:"machine_fails,omitempty"`
}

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
	bin, lib := o.BinDir, o.LibDir
	if bin == "" {
		bin = filepath.Join(r.Env.UserHome, ".local", "bin")
	}
	if lib == "" {
		lib = filepath.Join(r.Env.UserHome, ".local", "lib", "factory")
	}
	home := r.Env.Home
	state := r.Env.StateDir()

	// (1) fetch origin main: the remote-tracking ref only, never the home checkout or its working tree
	if rc, _, errs := r.Tools.Git(home, "fetch", "origin", "main"); rc != 0 {
		return suStep("fetch", fmt.Errorf("git fetch origin main: exit %d: %s", rc, firstLine(errs)))
	}
	rc, url, errs := r.Tools.Git(home, "remote", "get-url", "origin")
	if rc != 0 {
		return suStep("fetch", fmt.Errorf("no origin remote: %s", firstLine(errs)))
	}
	slug := suSlug(strings.TrimSpace(url))
	if slug == "" {
		return suStep("fetch", fmt.Errorf("origin %q is not a GitHub repository", firstLine(url)))
	}

	// (2) the newest main commit whose main CI run passed
	target, err := r.suPick(home, slug)
	if err != nil {
		return suStep("pick", err)
	}
	installed := r.suInstalled(state, bin)

	// (3) up to date, or --check
	behind := "unknown"
	if installed != "" {
		if rc, _, _ := r.Tools.Git(home, "merge-base", "--is-ancestor", target, installed); rc == 0 {
			fmt.Fprintf(out, "up to date: installed %s, target %s\n", short(installed), short(target))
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
	lock := filepath.Join(state, "update.lock")
	lf, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return suStep("build", fmt.Errorf("another update is running (remove %s if it is stale): %v", lock, err))
	}
	lf.Close()
	defer os.Remove(lock)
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
	goBin, err := suFindGo(r)
	if err != nil {
		return suStep("build", err)
	}
	env := goBuildEnv(os.Environ())
	newHM, newGuard := filepath.Join(wt, ".out-hivemill"), filepath.Join(wt, ".out-worker-guard")
	if rc, out := r.Tools.Sh(filepath.Join(wt, "go"), 10*time.Minute, env, goBin, "build", "-trimpath", "-o", newHM, "./cmd/hivemill"); rc != 0 {
		return suStep("build", fmt.Errorf("go build hivemill: exit %d: %s", rc, firstLine(out)))
	}
	if rc, out := r.Tools.Sh(filepath.Join(wt, "go"), 10*time.Minute, env, goBin, "build", "-buildvcs=false", "-trimpath", "-o", newGuard, "./cmd/worker-guard"); rc != 0 {
		return suStep("build", fmt.Errorf("go build worker-guard: exit %d: %s", rc, firstLine(out)))
	}

	// (5) smoke: the new binary must report the target commit
	rc2, vout := r.Tools.Sh("", time.Minute, nil, newHM, "--version")
	if rc2 != 0 || !strings.Contains(vout, short(target)) {
		return suStep("smoke", fmt.Errorf("%s --version: exit %d, want commit %s (a build that cannot stamp the git revision reports unknown): %s", filepath.Base(newHM), rc2, short(target), firstLine(vout)))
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
	rec := BuildRecord{Installed: target, Previous: installed, At: time.Now().UTC().Format(time.RFC3339), PendingRestart: true}
	if old, ok := readBuildRecord(state); ok {
		rec.Machines, rec.MachineFails = old.Machines, old.MachineFails
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	if err := writeFile(filepath.Join(state, "build.json"), string(b)+"\n", 0o644); err != nil {
		restore() // before undoPrev: the saved binaries are read from previous
		undoPrev()
		return suStep("install", err)
	}
	_ = os.RemoveAll(prevOld)
	fmt.Fprintf(out, "installed %s (was %s, %s commits behind); restart pending\n", short(target), short(installed), behind)
	r.updateMachines(state, bin, target, out)
	return nil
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

// suPick is the newest commit of origin/main (first parent) with a passed tests.yml push run.
func (r *Runner) suPick(home, slug string) (string, error) {
	rc, out, errs := r.Tools.Git(home, "rev-list", "--first-parent", "-n", "50", "origin/main")
	if rc != 0 {
		return "", fmt.Errorf("git rev-list origin/main: exit %d: %s", rc, firstLine(errs))
	}
	rc, gout, gerrs := r.Tools.GH("", "run", "list", "-R", slug, "--workflow", "tests.yml", "--branch", "main", "--event", "push",
		"--limit", "50", "--json", "status,conclusion,headSha")
	if rc != 0 {
		return "", fmt.Errorf("gh run list: exit %d: %s", rc, firstLine(gerrs))
	}
	var runs []struct{ Status, Conclusion, HeadSha string }
	if err := json.Unmarshal([]byte(gout), &runs); err != nil {
		return "", fmt.Errorf("gh run list: unreadable output: %v", err)
	}
	green, seen := map[string]bool{}, map[string]bool{}
	for _, x := range runs { // newest first: the latest run of a sha decides
		if seen[x.HeadSha] {
			continue
		}
		seen[x.HeadSha] = true
		green[x.HeadSha] = x.Status == "completed" && x.Conclusion == "success"
	}
	for _, c := range strings.Fields(out) {
		if shaRe.MatchString(c) && green[c] {
			return c, nil
		}
	}
	return "", fmt.Errorf("no recent main commit has a passed main CI run")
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
