// Package guardbuild exercises the owner-side guard build contract without Python.
package guardbuild

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBuildContract(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux maintenance script requires flock and timeout")
	}
	script, err := filepath.Abs("../../../ci/build_guard.sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	src, lib := filepath.Join(root, "repo"), filepath.Join(root, "lib")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0755); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", src}, args...)...)
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("git %v: %s %v", args, b, e)
		}
		return strings.TrimSpace(string(b))
	}
	write(filepath.Join(src, "go/source"), "committed\n")
	git("init", "-q")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	tool := filepath.Join(root, "go")
	write(tool, `#!/bin/bash
set -eu
[ "$GOENV" = off ] && [ "$GOPROXY" = off ] && [ -z "$GOFLAGS" ]
[ "$(cat source)" = committed ]
printf '#!/bin/sh\nexit 0\n' > "$5"
`)
	run := func(want int) string {
		t.Helper()
		c := exec.Command("bash", script, src, lib, tool)
		c.Env = append(os.Environ(), "GOFLAGS=hostile", "GOPROXY=invalid")
		b, e := c.CombinedOutput()
		rc := 0
		if e != nil {
			if x, ok := e.(*exec.ExitError); ok {
				rc = x.ExitCode()
			} else {
				t.Fatal(e)
			}
		}
		if rc != want {
			t.Fatalf("rc=%d want=%d: %s", rc, want, b)
		}
		return string(b)
	}
	read := func(p string) string {
		t.Helper()
		b, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	// Dirty source must not enter a binary stamped as a committed tree.
	write(filepath.Join(src, "go/source"), "dirty\n")
	if out := run(0); out != "built\n" {
		t.Fatal(out)
	}
	hash := git("rev-parse", "HEAD:go")
	if read(filepath.Join(lib, "worker-guard.stamp")) != hash+"\n" {
		t.Fatal("wrong stamp")
	}
	if read(filepath.Join(src, "run/guard_impl")) != "go "+hash+"\n" {
		t.Fatal("wrong flag")
	}
	write(tool, "#!/bin/sh\nexit 1\n")
	if out := run(0); out != "current\n" {
		t.Fatal(out)
	}
	before := read(filepath.Join(lib, "worker-guard"))
	git("add", "go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "new tree")
	run(1)
	if read(filepath.Join(lib, "worker-guard")) != before {
		t.Fatal("failed build replaced binary")
	}
	if read(filepath.Join(lib, "worker-guard.stamp")) != hash+"\n" {
		t.Fatal("failed build altered old stamp")
	}
	if read(filepath.Join(src, "run/guard_impl")) == "go "+hash+"\n" {
		t.Fatal("failed build still advertised old tree")
	}
	run(75)
}
