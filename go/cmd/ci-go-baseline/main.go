// ci-go-baseline runs Go tests and distinguishes matching main failures from PR failures.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type result struct {
	Failed   map[string]bool
	Packages map[string]bool
	Code     int
}
type event struct{ Action, Package, Test, Output string }

func parse(data []byte, code int) result {
	r := result{Failed: map[string]bool{}, Packages: map[string]bool{}, Code: code}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 4096), 4<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Action == "fail" {
			r.Packages[e.Package] = true
			if e.Test != "" {
				r.Failed[e.Package+"/"+e.Test] = true
			}
		}
	}
	if sc.Err() != nil {
		r.Code = 75
	}
	return r
}

// A build failure or unrelated red test is not evidence that the PR failure is inherited.
func inherited(head, base result) bool {
	if head.Code != 1 || base.Code != 1 || len(head.Failed) == 0 {
		return false
	}
	for f := range head.Failed {
		if !base.Failed[f] {
			return false
		}
	}
	for p := range head.Packages {
		named := false
		for f := range head.Failed {
			if strings.HasPrefix(f, p+"/") {
				named = true
				break
			}
		}
		if !named {
			return false
		}
	}
	return true
}

// cleanEnv keeps only what the Go toolchain needs, so session variables cannot
// make the main baseline fail. It is never nil: a nil Cmd.Env inherits everything.
func cleanEnv() []string {
	env := []string{}
	for _, k := range []string{"PATH", "HOME", "GOCACHE", "GOPATH", "GOMODCACHE", "GOTOOLCHAIN", "GOFLAGS", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func command(dir string, timeout time.Duration, name string, args ...string) ([]byte, int) {
	return commandEnv(dir, nil, timeout, name, args...)
}

// commandEnv runs with env as the whole environment; nil inherits the caller's.
func commandEnv(dir string, env []string, timeout time.Duration, name string, args ...string) ([]byte, int) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	c.Env = env
	isolate(c)
	c.WaitDelay = 5 * time.Second
	b, err := c.CombinedOutput()
	if ctx.Err() != nil {
		return b, 75
	}
	if err == nil {
		return b, 0
	}
	if e, ok := err.(*exec.ExitError); ok {
		return b, e.ExitCode()
	}
	return b, 75
}

func tests(root string, env, packages []string, out io.Writer) result {
	// The runner integration package can exceed five minutes on factory hosts.
	// Keep both limits finite, with time for the other packages and cleanup.
	args := append([]string{"test", "-json", "-count=1", "-timeout=15m", "-p=2"}, packages...)
	data, code := commandEnv(filepath.Join(root, "go"), env, 20*time.Minute, "go", args...)
	r := parse(data, code)
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 4096), 4<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Action == "output" {
			fmt.Fprint(out, e.Output)
		}
	}
	return r
}

func run(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("ci-go-baseline", flag.ContinueOnError)
	fs.SetOutput(out)
	base := fs.String("base", "origin/main", "trusted baseline ref (fetch before invoking)")
	cache := fs.String("cache", "", "owner-controlled cache directory outside the checkout")
	if fs.Parse(args) != nil || *cache == "" {
		return 75
	}
	root, err := os.Getwd()
	if err != nil {
		return 75
	}
	packages := fs.Args()
	if len(packages) == 0 {
		fmt.Fprintln(out, "gate: explicit package list required")
		return 75
	}
	head := tests(root, nil, packages, out)
	if head.Code == 0 {
		return 0
	}
	if head.Code != 1 || len(head.Failed) == 0 {
		return 75
	}
	rev, rc := command(root, time.Minute, "git", "rev-parse", "--verify", *base+"^{commit}")
	if rc != 0 {
		fmt.Fprintln(out, "gate: baseline unavailable")
		return 75
	}
	sha := strings.TrimSpace(string(rev))
	failing := make([]string, 0, len(head.Packages))
	for p := range head.Packages {
		failing = append(failing, p)
	}
	sort.Strings(failing)
	version, rc := command(root, time.Minute, "go", "version")
	if rc != 0 {
		return 75
	}
	exe, err := os.Executable()
	if err != nil {
		return 75
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		return 75
	}
	binhash := sha256.Sum256(binary)
	key := sha256.Sum256([]byte(sha + "\n" + string(version) + "\n" + hex.EncodeToString(binhash[:]) + "\n" + strings.Join(failing, "\n")))
	if err := os.MkdirAll(*cache, 0700); err != nil {
		return 75
	}
	path := filepath.Join(*cache, hex.EncodeToString(key[:])+".json")
	var baseline result
	b, readErr := os.ReadFile(path)
	// Only a passing baseline is reused; a failing one is always recomputed.
	if readErr != nil || json.Unmarshal(b, &baseline) != nil || baseline.Code != 0 {
		tmp, err := os.MkdirTemp("", "hm-baseline-")
		if err != nil {
			return 75
		}
		defer os.RemoveAll(tmp)
		tree := filepath.Join(tmp, "tree")
		b, rc := command(root, time.Minute, "git", "worktree", "add", "--detach", tree, sha)
		if rc != 0 {
			fmt.Fprintf(out, "gate: baseline checkout failed: %s\n", b)
			return 75
		}
		defer command(root, time.Minute, "git", "worktree", "remove", "--force", tree)
		fmt.Fprintf(out, "gate: checking failing packages on main %.12s\n", sha)
		baseline = tests(tree, cleanEnv(), failing, out)
		if baseline.Code == 0 {
			data, _ := json.Marshal(baseline)
			f, err := os.CreateTemp(*cache, "result-")
			if err == nil {
				name := f.Name()
				_, we := f.Write(data)
				ce := f.Close()
				if we == nil && ce == nil {
					_ = os.Rename(name, path)
				}
				_ = os.Remove(name)
			}
		}
	} else {
		fmt.Fprintf(out, "gate: cached baseline %.12s\n", sha)
	}
	if baseline.Code != 0 && baseline.Code != 1 {
		fmt.Fprintln(out, "gate: baseline infrastructure unavailable")
		return 75
	}
	if inherited(head, baseline) {
		fmt.Fprintln(out, "gate: same named tests fail on main; no coder repair round")
		return 76
	}
	return 1
}
func main() { os.Exit(run(os.Args[1:], os.Stdout)) }
