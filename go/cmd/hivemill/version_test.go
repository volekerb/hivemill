package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

func TestVersionBuildMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"absent", nil, "hivemill dev (git unknown)"},
		{"development", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "hivemill dev (git unknown)"},
		{"module release", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, "hivemill v1.2.3 (git unknown)"},
		{"revision", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abcdef0123456789"}, {Key: "vcs.modified", Value: "false"}}}, "hivemill dev (git abcdef012345)"},
		{"modified", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abcdef0123456789"}, {Key: "vcs.modified", Value: "true"}}}, "hivemill dev (git abcdef012345) modified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionText(tc.info); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVersionDoesNotOpenFactory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root) // no git, Python or Go subprocess can be required
	t.Setenv("FACTORY_ROLE", "evaluator")
	for _, home := range []string{filepath.Join(root, "missing"), filepath.Join(root, "not-directory")} {
		if strings.HasSuffix(home, "not-directory") {
			if err := os.WriteFile(home, []byte("sentinel"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("FACTORY_HOME", home)
		for _, args := range [][]string{{"--version"}, {"--version", "extra"}} {
			var out, errOut bytes.Buffer
			code := Main(args, strings.NewReader(""), &out, &errOut)
			if len(args) == 1 {
				if code != 0 || !strings.HasPrefix(out.String(), "hivemill ") || errOut.Len() != 0 {
					t.Fatalf("version: %d %q %q", code, out.String(), errOut.String())
				}
			} else if code != 2 || out.Len() != 0 || errOut.String() != "usage: hivemill --version\n" {
				t.Fatalf("extra arguments: %d %q %q", code, out.String(), errOut.String())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root, "missing")); !os.IsNotExist(err) {
		t.Fatalf("version created factory home: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "not-directory"))
	if err != nil || string(b) != "sentinel" {
		t.Fatal("version modified factory path")
	}
}

// TestVersionIgnoresCheckoutHead builds the real binary and runs it inside a git
// repository whose HEAD differs: --version must name the build revision only.
func TestVersionIgnoresCheckoutHead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the binary")
	}
	// The toolchain running this test first; PATH when GOROOT is unknown (-trimpath).
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goBin); err != nil {
		if goBin, err = exec.LookPath("go"); err != nil {
			t.Skipf("no go tool: %v", err)
		}
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("no git: %v", err)
	}
	// No inherited GIT_DIR and friends (hooks, rebase -x) may point git or go's VCS
	// stamping at another repository, and no FACTORY_*/HIVEMILL_* setting may steer the binary.
	env := cleanVersionEnv()
	bin := filepath.Join(t.TempDir(), "hivemill")
	build := exec.Command(goBin, "build", "-o", bin, ".")
	build.Env = append(slices.Clone(env), "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		if strings.Contains(string(out), "requires go >=") {
			t.Skipf("go tool %s is too old for this module:\n%s", goBin, out)
		}
		if !strings.Contains(string(out), "error obtaining VCS status") {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		// Git cannot read this checkout (ownership, missing common dir): build without
		// VCS stamping; the binary must then say "(git unknown)".
		t.Logf("go build cannot stamp VCS here, checking the (git unknown) path only:\n%s", out)
		build = exec.Command(goBin, "build", "-buildvcs=false", "-o", bin, ".")
		build.Env = append(slices.Clone(env), "GOTOOLCHAIN=local")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build -buildvcs=false: %v\n%s", err, out)
		}
	}
	vm := exec.Command(goBin, "version", "-m", bin)
	vm.Env = append(slices.Clone(env), "GOTOOLCHAIN=local")
	meta, err := vm.CombinedOutput()
	if err != nil {
		t.Fatalf("go version -m: %v\n%s", err, meta)
	}
	revision := ""
	defer func() { t.Logf("build revision %q", revision) }()
	for _, line := range strings.Split(string(meta), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "build" && strings.HasPrefix(f[1], "vcs.revision=") {
			revision = strings.TrimPrefix(f[1], "vcs.revision=")
		}
	}

	repo := t.TempDir()
	gitEnv := append(slices.Clone(env), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	for _, args := range [][]string{{"init", "-q"}, {"commit", "-q", "--allow-empty", "-m", "other"}} {
		c := exec.Command(git, args...)
		c.Dir, c.Env = repo, gitEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	c := exec.Command(git, "rev-parse", "HEAD")
	c.Dir, c.Env = repo, gitEnv
	headOut, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(headOut))
	if head == revision {
		t.Fatalf("temporary HEAD %s equals the build revision", head)
	}

	run := exec.Command(bin, "--version")
	run.Dir = repo
	// No coordinator and no factory home: --version must answer from the build alone.
	run.Env = append(slices.Clone(env), "HIVEMILL_COORDINATOR=", "HOME="+t.TempDir(), "FACTORY_HOME="+filepath.Join(repo, "missing"))
	out, err := run.Output()
	if err != nil {
		t.Fatalf("--version: %v", err)
	}
	got := strings.TrimSpace(string(out))
	if strings.Contains(got, head[:12]) {
		t.Fatalf("--version %q names the working directory HEAD %s", got, head)
	}
	want := "(git unknown)"
	if revision != "" {
		want = "(git " + revision[:min(12, len(revision))] + ")"
	}
	if !strings.HasPrefix(got, "hivemill ") || !strings.Contains(got, want) {
		t.Fatalf("--version %q, want it to contain %q (go version -m revision %q)", got, want, revision)
	}

	// Exercise the real entry point in worker mode, not only preMain in-process.
	// An SSH sentinel prevents network access and makes accidental forwarding fail.
	sshDir := t.TempDir()
	marker := filepath.Join(sshDir, "called")
	if err := os.WriteFile(filepath.Join(sshDir, "ssh"), []byte("#!/bin/sh\nprintf called > \"$SSH_SENTINEL\"\nexit 42\n"), 0700); err != nil {
		t.Fatal(err)
	}
	worker := exec.Command(bin, "--version")
	worker.Dir = repo
	worker.Env = append(slices.Clone(env), "HIVEMILL_COORDINATOR=coordinator.invalid",
		"HOME="+t.TempDir(), "FACTORY_HOME="+filepath.Join(repo, "missing"),
		"PATH="+sshDir, "SSH_SENTINEL="+marker)
	workerOut, err := worker.CombinedOutput()
	if err != nil || strings.TrimSpace(string(workerOut)) != got {
		t.Fatalf("worker --version: %v, output %q; want local version %q", err, workerOut, got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("worker --version invoked SSH or sentinel could not be checked: %v", err)
	}
}

// A worker forwards most commands to its coordinator; --version must still name this
// executable's build, so it never forwards.
func TestVersionDoesNotForward(t *testing.T) {
	t.Setenv("FACTORY_ROLE", "")
	t.Setenv("HIVEMILL_COORDINATOR", "coordinator.invalid")
	t.Setenv(forwarded, "")
	var out, errOut bytes.Buffer
	if code, done := preMain([]string{"--version"}, strings.NewReader(""), &out, &errOut); done || code != 0 || out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("preMain forwarded --version: done=%v code=%d %q %q", done, code, out.String(), errOut.String())
	}
}

// cleanVersionEnv is the environment without git repository overrides or factory settings.
func cleanVersionEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "FACTORY_") || strings.HasPrefix(kv, "HIVEMILL_") {
			continue
		}
		env = append(env, kv)
	}
	return env
}
