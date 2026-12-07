package hm

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"factory/go/internal/install"
)

// crossBuildRunner is a runner whose machine w1 reports a platform other than this one, with a source checkout in
// <home>/go, so binaryFor cross builds. Only files under the test's own directories count as go installs.
func crossBuildRunner(t *testing.T) (*Runner, string) {
	t.Helper()
	r, _ := testRunner(t, "owner")
	plat := "Darwin arm64"
	if GOOS == "darwin" && runtime.GOARCH == "arm64" {
		plat = "Linux x86_64"
	}
	r.SSH = func(_, _ string, _ time.Duration, _ string) (int, string, string) { return 0, plat + "\n", "" }
	if err := os.MkdirAll(filepath.Join(r.Env.Home, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(r.Env.Home, "go", "go.mod"), "module x\n", 0o644); err != nil {
		t.Fatal(err)
	}
	user := t.TempDir()
	r.Env.UserHome = user
	saved := isExecGo
	isExecGo = func(p string) bool {
		return strings.HasPrefix(p, user+string(os.PathSeparator)) && install.IsExecFile(p)
	}
	t.Cleanup(func() { isExecGo = saved })
	t.Setenv("HIVEMILL_GO", "")
	t.Setenv("PATH", t.TempDir())
	return r, user
}

func TestMachineAddUsesGoLookup(t *testing.T) {
	r, user := crossBuildRunner(t)
	goBin := filepath.Join(user, ".local", "go", "bin", "go")
	if err := os.MkdirAll(filepath.Dir(goBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(goBin, "#!/bin/sh\nexit 0\n", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTOOLCHAIN", "auto")
	var builds [][]string
	var buildEnv []string
	r.Tools.Sh = func(_ string, _ time.Duration, env []string, argv ...string) (int, string) {
		if slices.Contains(argv, "version") {
			return 0, "go version go1.27.0 linux/amd64\n"
		}
		builds = append(builds, argv)
		buildEnv = env
		return 0, ""
	}
	_, _ = r.binaryFor("w1", "") // the fake build writes no binary; only the command matters
	if len(builds) != 1 {
		t.Fatalf("builds %q", builds)
	}
	want := []string{goBin, "build", "-o"}
	if !slices.Equal(builds[0][:3], want) || builds[0][len(builds[0])-1] != "./cmd/hivemill" {
		t.Errorf("build argv %q, want %q ... ./cmd/hivemill", builds[0], want)
	}
	if !slices.Contains(buildEnv, "GOTOOLCHAIN=local") || slices.Contains(buildEnv, "GOTOOLCHAIN=auto") || !slices.Contains(buildEnv, "GOWORK=off") {
		t.Errorf("build env has no GOTOOLCHAIN=local only: %q", buildEnv)
	}
}

func TestMachineAddNoGoHint(t *testing.T) {
	r, _ := crossBuildRunner(t)
	r.Tools.Sh = func(_ string, _ time.Duration, _ []string, argv ...string) (int, string) {
		t.Errorf("ran %q with no go installed", argv)
		return 1, ""
	}
	_, err := r.binaryFor("w1", "")
	if err == nil || !strings.Contains(err.Error(), "go not found") || !strings.Contains(err.Error(), "HIVEMILL_GO=/path/to/go") {
		t.Fatalf("error %v, want the go fix line", err)
	}
}
