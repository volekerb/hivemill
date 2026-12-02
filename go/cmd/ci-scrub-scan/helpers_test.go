package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// Native tools run as subprocesses against real files and Git repositories.
// Recorded reference contracts require no Python executable.

// syntheticTerms are made-up owner terms: a long one (substring match) and a short one (whole word only).
const syntheticTerms = "Zorbulonic\nqux\n"

var (
	buildOnce sync.Once
	builtBin  string
	buildErr  error
	binDir    string
)

// TestMain owns the directory of the built binary and removes it: a test's t.TempDir would remove it under the later tests.
func TestMain(m *testing.M) {
	d, err := os.MkdirTemp("", "ci-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = d
	code := m.Run()
	os.RemoveAll(d)
	os.Exit(code)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test file")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func goBin(t *testing.T, name string) string {
	t.Helper()
	buildOnce.Do(func() {
		builtBin = filepath.Join(binDir, name)
		cmd := exec.Command("go", "build", "-o", builtBin, "factory/go/cmd/"+name)
		cmd.Dir = filepath.Join(repoRoot(t), "go")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &buildFailure{err, string(out)}
		}
	})
	if buildErr != nil {
		t.Fatalf("go build %s: %v", name, buildErr)
	}
	return builtBin
}

type buildFailure struct {
	err error
	out string
}

func (b *buildFailure) Error() string { return b.err.Error() + ": " + b.out }

// env is a hermetic process environment: no GIT_* and no factory variables, a fixed identity and clock for git.
func env(t *testing.T, extra ...string) []string {
	t.Helper()
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "FACTORY_") || strings.HasPrefix(kv, "SCRUB_") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "HOME="+t.TempDir(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test Author", "GIT_AUTHOR_EMAIL=author\x40example.com", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=Test Committer", "GIT_COMMITTER_EMAIL=committer\x40example.com", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z")
	return append(out, extra...)
}

type result struct {
	code        int
	stdout, err string
}

func run(t *testing.T, dir string, environ []string, stdin string, argv ...string) result {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, environ
	cmd.Stdin = strings.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run %v: %v", argv, err)
	}
	return result{code, o.String(), e.String()}
}

func git(t *testing.T, dir string, environ []string, args ...string) string {
	t.Helper()
	r := run(t, dir, environ, "", append([]string{"git"}, args...)...)
	if r.code != 0 {
		t.Fatalf("git %v: exit %d: %s", args, r.code, r.err)
	}
	return r.stdout
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type contract struct {
	Input          string
	Code           int
	Stdout, Stderr string
}

var contractCalls = map[string]int{}

func contractKey(t *testing.T, dir, stdin string, sameStderr bool, args []string) (string, string, func(string) string) {
	t.Helper()
	n := contractCalls[t.Name()]
	if n == 0 {
		t.Cleanup(func() { delete(contractCalls, t.Name()) })
	}
	contractCalls[t.Name()] = n + 1
	normalize := func(s string) string { return strings.ReplaceAll(s, filepath.Dir(dir), "<temp>") }
	normalized := make([]string, len(args))
	for i, a := range args {
		normalized[i] = normalize(a)
	}
	input, err := json.Marshal(struct {
		Args   []string
		Stdin  string
		Stderr bool
	}{normalized, normalize(stdin), sameStderr})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s/%02d", t.Name(), n), fmt.Sprintf("%x", sha256.Sum256(input)), normalize
}

// compare requires the captured exit code and stdout, plus stderr where the
// original differential test compared it. Only the test's temporary root changes.
func compare(t *testing.T, bin, dir string, environ []string, stdin string, sameStderr bool, args ...string) result {
	t.Helper()
	key, digest, normalize := contractKey(t, dir, stdin, sameStderr, args)
	// Resolve fixture identities from Git, independently of scanner output. This
	// preserves attribution to each commit without publishing random-looking IDs.
	if sameStderr && len(args) > 1 && args[0] == "--history" {
		first := strings.TrimSpace(git(t, args[1], environ, "rev-parse", "HEAD^"))
		second := strings.TrimSpace(git(t, args[1], environ, "rev-parse", "HEAD"))
		tempNormalize := normalize
		normalize = func(s string) string {
			return strings.NewReplacer(first, "<first-commit>", second, "<second-commit>").Replace(tempNormalize(s))
		}
	}

	b, err := os.ReadFile("testdata/contracts.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]contract
	if err = json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	want, ok := all[key]
	if !ok || want.Input != digest {
		t.Fatalf("missing or changed input contract %s", key)
	}
	if strings.HasSuffix(key, "/00") {
		count := 0
		for k := range all {
			if strings.HasPrefix(k, t.Name()+"/") {
				count++
			}
		}
		t.Cleanup(func() {
			if got := contractCalls[t.Name()]; got != count {
				t.Errorf("executed %d of %d contracts", got, count)
			}
		})
	}
	g := run(t, dir, environ, stdin, append([]string{bin}, args...)...)
	if g.code != want.Code || normalize(g.stdout) != want.Stdout || (sameStderr && normalize(g.err) != want.Stderr) {
		t.Errorf("%s: exit %d stdout %q stderr %q; want exit %d stdout %q stderr %q", key, g.code, normalize(g.stdout), normalize(g.err), want.Code, want.Stdout, want.Stderr)
	}
	return g
}
