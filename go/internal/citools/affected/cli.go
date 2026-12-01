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
	return runGoTests(dir, time.Duration(*budget)*time.Second, stdout, stderr)
}

func runGoTests(dir string, budget time.Duration, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-json", "-mod=readonly", "-p", "2", "-count=1", "-timeout", budget.String(), "./...")
	cmd.Dir, cmd.Stderr = dir, stderr
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	cmd.WaitDelay = time.Second
	isolateTests(cmd)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	tests, packages := 0, 0
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	malformed := false
	for scanner.Scan() {
		var e struct{ Action, Test, Output string }
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			malformed = true
			continue
		}
		if e.Output != "" {
			fmt.Fprint(stdout, e.Output)
		}
		if e.Action == "pass" {
			if e.Test != "" {
				tests++
			} else {
				packages++
			}
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil {
		cancel()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "affected: test execution incomplete (deadline or output failure)")
		return ExitBudget
	}
	if err != nil {
		fmt.Fprintf(stderr, "affected: Go tests failed: %v\n", err)
		return 1
	}
	if malformed || scanErr != nil || tests == 0 || packages == 0 {
		fmt.Fprintln(stderr, "affected: no verified Go test result")
		return 2
	}
	fmt.Fprintf(stdout, "Ran %d tests in %d packages: OK\n", tests, packages)
	return 0
}
