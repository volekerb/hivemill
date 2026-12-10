package affected

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func DefaultRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "."
	}
	return strings.TrimSpace(string(out))
}

// Main validates a Go checkout. Until package dependency selection is available,
// every changed tree runs all packages: no Python selector and no deferred pass.
func Main(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ci-affected", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "", "base ref (required)")
	head := fs.String("head", "HEAD", "head ref (must be checked out for --run)")
	list := fs.Bool("list", false, "print packages without running")
	run := fs.Bool("run", false, "run Go tests")
	quick := fs.Bool("quick", false, "limit execution to 120 seconds; incomplete runs fail")
	budget := fs.Int("budget", 1200, "execution deadline in seconds")
	root := fs.String("root", "", "repository root")
	if fs.Parse(args) != nil {
		return 2
	}
	budgetSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "budget" {
			budgetSet = true
		}
	})
	if *base == "" || fs.NArg() != 0 || (*list && *run) || *budget < 1 || *budget > 86400 {
		fmt.Fprintln(stderr, "affected: require --base REF, --list or --run, and budget 1..86400 seconds")
		return 2
	}
	if *quick && !budgetSet {
		*budget = QuickBudgetS
	}
	if *root == "" {
		*root = DefaultRoot()
	}
	resolve := func(ref string) (string, error) {
		s, err := Git(*root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
		return strings.TrimSpace(s), err
	}
	b, err := resolve(*base)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	h, err := resolve(*head)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *run {
		current, e := resolve("HEAD")
		if e != nil || current != h {
			fmt.Fprintln(stderr, "affected: --head must match the checkout HEAD")
			return 2
		}
		dirty, e := Git(*root, "diff", "--name-only", "HEAD", "--")
		untracked, ue := Git(*root, "ls-files", "--others", "--exclude-standard", "-z")
		// Gate evidence is written after the reviewed commit; it is not test source.
		for _, name := range strings.Split(untracked, "\x00") {
			if name != "" && !strings.HasPrefix(name, ".hivemill/") {
				dirty += name
			}
		}
		if e != nil || ue != nil || strings.TrimSpace(dirty) != "" {
			fmt.Fprintln(stderr, "affected: commit or remove uncommitted changes before --run")
			return 2
		}
	}
	// Verify a Go module even for empty diffs: other projects need an explicit gate_cmd.
	dir := *root
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		dir = filepath.Join(dir, "go")
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		fmt.Fprintln(stderr, "affected: no Go module; configure the project's gate_cmd")
		return 2
	}
	changed, err := Git(*root, "diff", "--name-only", b+"..."+h, "--")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if strings.TrimSpace(changed) == "" {
		fmt.Fprintln(stdout, "no tests: unchanged tree")
		return 0
	}
	fmt.Fprintln(stdout, "./...")
	if !*run {
		return 0
	}
	mergeBase, err := Git(*root, "merge-base", b, h)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	rel, err := filepath.Rel(*root, dir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	tree := &baseTree{root: *root, commit: strings.TrimSpace(mergeBase), rel: rel}
	defer tree.close()
	return runGoTests(dir, time.Duration(*budget)*time.Second, tree.run, stdout, stderr)
}

// goTestCmd builds a hermetic `go test -json` run in dir.
func goTestCmd(ctx context.Context, dir string, timeout time.Duration, args ...string) *exec.Cmd {
	full := append([]string{"test", "-json", "-mod=readonly", "-p", "2", "-count=1", "-timeout", timeout.String()}, args...)
	cmd := exec.CommandContext(ctx, "go", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	cmd.WaitDelay = time.Second
	isolateTests(cmd)
	return cmd
}

// goEvents summarises a `go test -json` stream.
type goEvents struct {
	tests      int             // passed tests, subtests included
	passedPkgs map[string]bool // packages that passed
	failedPkgs map[string]bool // packages that failed
	failed     []TestID        // top-level tests that failed
	failedSubs map[TestID][]string
	panicked   map[TestID]bool              // top-level tests that panicked or timed out
	results    map[string]map[string]string // package -> full test name -> action
	malformed  bool
}

func scanGoEvents(r io.Reader, out io.Writer) (*goEvents, error) {
	ev := &goEvents{passedPkgs: map[string]bool{}, failedPkgs: map[string]bool{},
		failedSubs: map[TestID][]string{}, panicked: map[TestID]bool{}, results: map[string]map[string]string{}}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	for scanner.Scan() {
		var e struct{ Action, Package, Test, Output string }
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			ev.malformed = true
			continue
		}
		if e.Output != "" {
			fmt.Fprint(out, e.Output)
			if e.Test != "" && strings.HasPrefix(e.Output, "panic: ") {
				top, _, _ := strings.Cut(e.Test, "/")
				ev.panicked[TestID{e.Package, top}] = true
			}
		}
		if e.Action != "pass" && e.Action != "fail" && e.Action != "skip" {
			continue
		}
		switch {
		case e.Test == "" && e.Action == "pass":
			ev.passedPkgs[e.Package] = true
		case e.Test == "" && e.Action == "fail":
			ev.failedPkgs[e.Package] = true
		case e.Action == "pass":
			ev.tests++
		}
		if e.Test == "" {
			continue
		}
		if ev.results[e.Package] == nil {
			ev.results[e.Package] = map[string]string{}
		}
		ev.results[e.Package][e.Test] = e.Action
		if e.Action != "fail" {
			continue
		}
		top, _, sub := strings.Cut(e.Test, "/")
		if sub {
			id := TestID{e.Package, top}
			ev.failedSubs[id] = append(ev.failedSubs[id], e.Test)
		} else {
			ev.failed = append(ev.failed, TestID{e.Package, e.Test})
		}
	}
	return ev, scanner.Err()
}

// failedOutsideTests reports whether a package failed with no failing top-level test
// in it (build error, TestMain or package-level failure): no test id to re-run on the base.
func (ev *goEvents) failedOutsideTests() bool {
	withTest := map[string]bool{}
	for _, id := range ev.failed {
		withTest[id.Pkg] = true
	}
	for pkg := range ev.failedPkgs {
		if !withTest[pkg] {
			return true
		}
	}
	return false
}

func runPattern(tests []string) string {
	quoted := make([]string, len(tests))
	for i, t := range tests {
		quoted[i] = regexp.QuoteMeta(t)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

// passesWithout re-runs pkg on the head with the named top-level tests skipped: a
// TestMain or leak check can fail beside a baseline test, and this run shows whether
// anything else in the package fails.
func passesWithout(ctx context.Context, dir, pkg string, skip []string) bool {
	timeout := time.Second
	if dl, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(dl), time.Second)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := goTestCmd(ctx, dir, timeout, "-skip", runPattern(skip), pkg)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	ev, scanErr := scanGoEvents(pipe, io.Discard)
	if scanErr != nil {
		cancel()
	}
	return cmd.Wait() == nil && scanErr == nil && !ev.malformed && ev.passedPkgs[pkg] && len(ev.failedPkgs) == 0
}

// runGoTests runs every package; with base set, a failing test that also fails on the
// merge base is reported as baseline and only the other failures fail the gate.
func runGoTests(dir string, budget time.Duration, base BaseRunner, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	cmd := goTestCmd(ctx, dir, budget, "./...")
	cmd.Stderr = stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	ev, scanErr := scanGoEvents(pipe, stdout)
	if scanErr != nil {
		cancel()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "affected: test execution incomplete (deadline or output failure)")
		return ExitBudget
	}
	tests, packages := ev.tests, len(ev.passedPkgs)
	if err != nil {
		if base == nil || len(ev.failed) == 0 || ev.failedOutsideTests() {
			fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
			return 1
		}
		// The head run is complete and failed: a base re-run that errors or runs out of
		// budget leaves every failure counted, as before baseline detection.
		regressions, baseline, berr := SplitBaseline(ctx, ev.failed, ev.failedSubs, base)
		if berr != nil {
			fmt.Fprintf(stderr, "affected: merge-base re-run failed, every failure counts: %v\n", berr)
		}
		// A panic or timeout ends the test early, so its later checks never ran on the
		// head: such a test always counts.
		var kept, cut []TestID
		for _, id := range baseline {
			if ev.panicked[id] {
				cut = append(cut, id)
				continue
			}
			kept = append(kept, id)
			fmt.Fprintf(stdout, "baseline failure (also fails on the merge base): %s\n", id)
		}
		baseline = kept
		if len(regressions) == 0 && len(cut) == 0 {
			skip := map[string][]string{}
			var order []string
			for _, id := range baseline {
				if skip[id.Pkg] == nil {
					order = append(order, id.Pkg)
				}
				skip[id.Pkg] = append(skip[id.Pkg], id.Test)
			}
			for _, pkg := range order {
				if !passesWithout(ctx, dir, pkg, skip[pkg]) {
					fmt.Fprintf(stderr, "affected: package fails with its baseline tests skipped: %s\n", pkg)
					fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
					return 1
				}
			}
		}
		if len(regressions) > 0 || len(cut) > 0 {
			for _, id := range regressions {
				fmt.Fprintf(stderr, "affected: failure (passes or is absent on the merge base): %s\n", id)
			}
			for _, id := range cut {
				fmt.Fprintf(stderr, "affected: failure (panicked on the head; its later checks never ran): %s\n", id)
			}
			fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
			return 1
		}
		tests += len(baseline)
		packages += len(ev.failedPkgs)
	}
	if ev.malformed || scanErr != nil || tests == 0 || packages == 0 {
		fmt.Fprintln(stderr, "affected: no verified Go test result")
		return 2
	}
	fmt.Fprintf(stdout, "Ran %d tests in %d packages: OK\n", tests, packages)
	return 0
}

// baseTree re-runs tests in a detached worktree of the merge base, made on first use.
type baseTree struct {
	root, commit, rel string // rel is the Go module dir relative to root
	parent, dir       string
}

func (b *baseTree) run(ctx context.Context, pkg string, tests []string) (map[string]string, error) {
	if b.dir == "" {
		parent, err := os.MkdirTemp("", "hivemill-affected-base-")
		if err != nil {
			return nil, err
		}
		dir := filepath.Join(parent, "tree")
		if _, err := Git(b.root, "-c", "core.hooksPath=/dev/null", "worktree", "add", "--detach", "--quiet", dir, b.commit); err != nil {
			os.RemoveAll(parent)
			return nil, err
		}
		b.parent, b.dir = parent, dir
	}
	timeout := time.Minute
	if dl, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(dl), time.Second)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := goTestCmd(runCtx, filepath.Join(b.dir, b.rel), timeout, "-run", runPattern(tests), pkg)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ev, scanErr := scanGoEvents(pipe, io.Discard)
	if scanErr != nil {
		cancel() // stop a child blocked on the unread pipe
	}
	cmd.Wait() // a failing test exits non-zero; its events carry the result
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if scanErr != nil {
		return nil, scanErr
	}
	res := map[string]string{}
	for name, action := range ev.results[pkg] {
		res[name] = action
	}
	return res, nil
}

func (b *baseTree) close() {
	if b.dir == "" {
		return
	}
	Git(b.root, "-c", "core.hooksPath=/dev/null", "worktree", "remove", "--force", b.dir)
	os.RemoveAll(b.parent)
	Git(b.root, "-c", "core.hooksPath=/dev/null", "worktree", "prune")
}
