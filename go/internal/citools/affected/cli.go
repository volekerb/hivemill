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
	// The base worktree holds the whole repository: the module dir is taken from the
	// repository top, not from --root, which may be a folder inside it.
	prefix, err := Git(dir, "rev-parse", "--show-prefix")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	rel := filepath.FromSlash(strings.TrimSpace(prefix))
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
	panicked   map[string]bool              // packages whose test binary panicked or timed out
	messages   map[TestID][]string          // top-level test -> failure messages (FailureMessage)
	lastMsg    map[string]int               // pkg+" "+full test name -> index of its open message in messages
	running    map[string]map[string]bool   // package -> tests started with no result yet
	results    map[string]map[string]string // package -> full test name -> action
	malformed  bool
}

// scanGoEvents reads a `go test -json` stream, copying its output to out. root is the
// repository top, written as a placeholder in failure messages (NormaliseMessage).
func scanGoEvents(r io.Reader, out io.Writer, root string) (*goEvents, error) {
	ev := &goEvents{passedPkgs: map[string]bool{}, failedPkgs: map[string]bool{},
		failedSubs: map[TestID][]string{}, panicked: map[string]bool{}, messages: map[TestID][]string{},
		lastMsg: map[string]int{}, running: map[string]map[string]bool{}, results: map[string]map[string]string{}}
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
			// A panic, a runtime fatal error or `-timeout` stops the whole test binary,
			// and its output can be attributed to any test that was running: blame the package.
			if strings.HasPrefix(e.Output, "panic: ") || strings.HasPrefix(e.Output, "fatal error: ") {
				ev.panicked[e.Package] = true
			}
			if e.Test != "" {
				top, _, _ := strings.Cut(e.Test, "/")
				id := TestID{e.Package, top}
				// Parallel subtests interleave their output: a continuation line belongs
				// to the open message of the subtest that wrote it.
				key := e.Package + " " + e.Test
				if msg, ok := FailureMessage(e.Output); ok {
					ev.lastMsg[key] = len(ev.messages[id])
					ev.messages[id] = append(ev.messages[id], NormaliseMessage(msg, root))
				} else if i, open := ev.lastMsg[key]; open && isContinuation(e.Output) {
					ev.messages[id][i] += "\n" + NormaliseMessage(strings.TrimSpace(e.Output), root)
				} else {
					delete(ev.lastMsg, key)
				}
			}
		}
		if e.Test != "" && e.Action == "run" {
			if ev.running[e.Package] == nil {
				ev.running[e.Package] = map[string]bool{}
			}
			ev.running[e.Package][e.Test] = true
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
		delete(ev.running[e.Package], e.Test)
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
	// A test with no result was cut off: its binary exited (os.Exit, log.Fatal, a
	// crash), so later checks of any test in that package never ran.
	for pkg, tests := range ev.running {
		if len(tests) > 0 {
			ev.panicked[pkg] = true
		}
	}
	return ev, scanner.Err()
}

// isContinuation reports whether an output line continues a multi-line failure message:
// `go test` indents those lines deeper than the "file.go:N:" line.
func isContinuation(line string) bool {
	text := strings.TrimSpace(line)
	if strings.HasPrefix(text, "--- ") || strings.HasPrefix(text, "=== ") {
		return false // a nested test's status line, with its duration
	}
	return strings.HasPrefix(line, "        ") || strings.HasPrefix(line, "\t\t")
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

// passesWithout re-runs every package on the head with the named top-level tests
// skipped: a TestMain or leak check can fail beside a baseline test, and a failure that
// `go test` reports only on stderr has no event, so the whole run must pass without
// the baseline tests. A same-named test in another package is skipped too; the first
// run already gave its result there.
func passesWithout(ctx context.Context, dir string, skip []string, stdout, stderr io.Writer) bool {
	timeout := time.Second
	if dl, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(dl), time.Second)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := goTestCmd(ctx, dir, timeout, "-skip", runPattern(skip), "./...")
	cmd.Stderr = stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	ev, scanErr := scanGoEvents(pipe, stdout, repoTop(dir))
	if scanErr != nil {
		cancel()
	}
	return cmd.Wait() == nil && scanErr == nil && !ev.malformed && len(ev.passedPkgs) > 0 && len(ev.failedPkgs) == 0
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
	ev, scanErr := scanGoEvents(pipe, stdout, repoTop(dir))
	if scanErr != nil {
		cancel()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "affected: test execution incomplete (deadline or output failure)")
		return ExitBudget
	}
	tests, packages, nBaseline := ev.tests, len(ev.passedPkgs), 0
	if err != nil {
		if base == nil || len(ev.failed) == 0 || ev.failedOutsideTests() {
			fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
			return 1
		}
		// The head run is complete and failed: a base re-run that errors or runs out of
		// budget leaves every failure counted, as before baseline detection.
		regressions, baseline, berr := SplitBaseline(ctx, ev.failed, ev.failedSubs, ev.messages, base)
		if berr != nil {
			fmt.Fprintf(stderr, "affected: merge-base re-run failed, every failure counts: %v\n", berr)
		}
		// A panic or timeout stops the package's test binary, so later checks never ran
		// on the head: a baseline test in such a package always counts.
		var kept, cut []TestID
		for _, id := range baseline {
			if ev.panicked[id.Pkg] {
				cut = append(cut, id)
			} else {
				kept = append(kept, id)
			}
		}
		baseline = kept
		if len(regressions) > 0 || len(cut) > 0 {
			label := "passes or is absent on the merge base"
			if berr != nil {
				label = "merge base not run"
			}
			for _, id := range regressions {
				fmt.Fprintf(stderr, "affected: failure (%s): %s\n", label, id)
			}
			for _, id := range cut {
				fmt.Fprintf(stderr, "affected: failure (panicked on the head; its later checks never ran): %s\n", id)
			}
			fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
			return 1
		}
		seen := map[string]bool{}
		var skip []string
		for _, id := range baseline {
			if !seen[id.Test] {
				seen[id.Test] = true
				skip = append(skip, id.Test)
			}
		}
		fmt.Fprintln(stdout, "affected: re-running every package with the baseline tests skipped")
		if !passesWithout(ctx, dir, skip, stdout, stderr) {
			if ctx.Err() != nil {
				// The head run failed; an unconfirmed baseline counts, as when the base
				// re-run runs out of budget.
				fmt.Fprintln(stderr, "affected: budget ran out confirming the baseline, every failure counts")
			} else {
				fmt.Fprintln(stderr, "affected: Go tests still fail with the baseline tests skipped")
			}
			fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
			return 1
		}
		for _, id := range baseline {
			fmt.Fprintf(stdout, "baseline failure (also fails on the merge base): %s\n", id)
		}
		packages += len(ev.failedPkgs)
		nBaseline = len(baseline)
	}
	if ev.malformed || scanErr != nil || tests+nBaseline == 0 || packages == 0 {
		fmt.Fprintln(stderr, "affected: no verified Go test result")
		return 2
	}
	if nBaseline > 0 {
		// gate.go reads the "Ran N tests in" line: keep it, with the baseline count apart.
		fmt.Fprintf(stdout, "affected: %d baseline failures tolerated\n", nBaseline)
	}
	fmt.Fprintf(stdout, "Ran %d tests in %d packages: OK\n", tests, packages)
	return 0
}

// repoTop is the repository holding dir, or dir itself outside a repository.
func repoTop(dir string) string {
	top, err := Git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return dir
	}
	return strings.TrimSpace(top)
}

// baseTree re-runs tests in a detached worktree of the merge base, made on first use.
type baseTree struct {
	root, commit, rel string // rel is the Go module dir relative to root
	parent, dir       string
}

func (b *baseTree) run(ctx context.Context, pkg string, tests []string) (BaseResult, error) {
	if b.dir == "" {
		parent, err := os.MkdirTemp("", "hivemill-affected-base-")
		if err != nil {
			return BaseResult{}, err
		}
		dir := filepath.Join(parent, "tree")
		if _, err := Git(b.root, "-c", "core.hooksPath=/dev/null", "worktree", "add", "--detach", "--quiet", dir, b.commit); err != nil {
			os.RemoveAll(parent)
			return BaseResult{}, err
		}
		b.parent, b.dir = parent, dir
	}
	timeout := time.Minute
	if dl, ok := ctx.Deadline(); ok {
		timeout = max(time.Until(dl), time.Second)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	modDir := filepath.Join(b.dir, b.rel)
	cmd := goTestCmd(runCtx, modDir, timeout, "-run", runPattern(tests), pkg)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return BaseResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return BaseResult{}, err
	}
	ev, scanErr := scanGoEvents(pipe, io.Discard, b.dir)
	if scanErr != nil {
		cancel() // stop a child blocked on the unread pipe
	}
	cmd.Wait() // a failing test exits non-zero; its events carry the result
	if ctx.Err() != nil {
		return BaseResult{}, ctx.Err()
	}
	if scanErr != nil {
		return BaseResult{}, scanErr
	}
	res := BaseResult{Results: map[string]string{}, Messages: map[string][]string{}}
	for name, action := range ev.results[pkg] {
		res.Results[name] = action
	}
	for id, msgs := range ev.messages {
		if id.Pkg == pkg {
			res.Messages[id.Test] = msgs
		}
	}
	return res, nil
}

func (b *baseTree) close() {
	if b.dir == "" {
		return
	}
	// A registration left by a failed remove has no directory after RemoveAll; git
	// expires it on its own, so no repo-wide prune here.
	Git(b.root, "-c", "core.hooksPath=/dev/null", "worktree", "remove", "--force", b.dir)
	os.RemoveAll(b.parent)
}
