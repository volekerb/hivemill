package install

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestPluginInstallShGoLookup checks that the plugin's install.sh picks go in the installer's order (FindGoAll and
// pickGo) instead of running a bare go from PATH, and builds with it under GOTOOLCHAIN=local.
func TestPluginInstallShGoLookup(t *testing.T) {
	src := string(wrapperSource(t))
	if regexp.MustCompile(`(^|[\s;(&|])go build`).MatchString(src) {
		t.Error("install.sh still runs a bare `go build`")
	}
	if !strings.Contains(src, `GOTOOLCHAIN=local "$gobin" build`) {
		t.Error("install.sh does not build with the picked go under GOTOOLCHAIN=local")
	}
	// the fallbacks after PATH are the installer's goFallbacks, then ~/.local/go
	want := "for c in " + strings.Join(goFallbacks, " ") + ` "$home/.local/go/bin/go"; do`
	if !strings.Contains(src, want) {
		t.Errorf("install.sh has no fallback loop %q", want)
	}
	if !strings.Contains(src, "cands=$home/.local/bin\n") {
		t.Error("install.sh does not try ~/.local/bin before PATH")
	}
	minor := strconv.Itoa(goMinMinor)
	if !strings.Contains(src, `[ "$minor" -gt `+minor+` ]`) || !strings.Contains(src, `[ "$minor" -eq `+minor+` ]`) {
		t.Errorf("install.sh does not check for go1.%d or newer", goMinMinor)
	}

	hostGo := func(t *testing.T) {
		for _, p := range goFallbacks {
			if IsExecFile(p) {
				t.Skipf("%s exists on this host and is tried before ~/.local/go", p)
			}
		}
	}
	// fakeGo answers `version` with ver and logs a build as "<$0> <GOTOOLCHAIN> <GOROOT> build".
	fakeGo := func(t *testing.T, path, ver, log string) {
		mustMkdir(t, filepath.Dir(path))
		body := "#!/bin/sh\n[ \"$1\" = version ] && { echo \"go version " + ver + " linux/amd64\"; exit 0; }\n" +
			"printf '%s %s %s %s\\n' \"$0\" \"$GOTOOLCHAIN\" \"${GOROOT:-none}\" \"$1\" > " + log + "\n" +
			"printf '#!/bin/sh\\necho installer ran\\n' > \"$4\"\nchmod 700 \"$4\"\n"
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(t *testing.T, dir, home string, extraPath []string, extraEnv ...string) (int, string, string) {
		root := t.TempDir()
		scripts := filepath.Join(root, "plugins", "hivemill", "scripts")
		tools := filepath.Join(root, "tools")
		scratch := filepath.Join(root, "scratch")
		for _, d := range []string{scripts, tools, scratch, filepath.Join(root, "go", "cmd", "hivemill-install")} {
			mustMkdir(t, d)
		}
		wrapper := filepath.Join(scripts, "install.sh")
		if err := os.WriteFile(wrapper, []byte(src), 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(root, "go", "cmd", "hivemill-install", "main.go"), "package main\n")
		mustWrite(t, filepath.Join(root, "go", "go.mod"), "module fixture\n")
		for _, name := range []string{"dirname", "mktemp", "rm", "cp", "chmod"} {
			p, err := exec.LookPath(name)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(p, filepath.Join(tools, name)); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, wrapper)
		cmd.Dir = dir
		path := strings.Join(append(extraPath, tools), ":")
		cmd.Env = append([]string{"PATH=" + path, "TMPDIR=" + scratch, "HOME=" + home, "GOTOOLCHAIN=auto", "GOROOT=/stale/goroot"}, extraEnv...)
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		err := cmd.Run()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), out.String(), errs.String()
		} else if err != nil {
			t.Fatal(err)
		}
		return 0, out.String(), errs.String()
	}
	built := func(t *testing.T, log, goBin string) {
		t.Helper()
		got, err := os.ReadFile(log)
		if want := goBin + " local none build\n"; err != nil || string(got) != want {
			t.Fatalf("go ran as %q (%v), want %q", got, err, want)
		}
	}

	t.Run("bad HIVEMILL_GO", func(t *testing.T) {
		rc, _, errs := run(t, t.TempDir(), t.TempDir(), nil, "HIVEMILL_GO="+filepath.Join(t.TempDir(), "nope"))
		if rc != 1 || !strings.Contains(errs, "HIVEMILL_GO=") || !strings.Contains(errs, "not an executable file") {
			t.Fatalf("rc=%d stderr=%q", rc, errs)
		}
	})

	t.Run("blank HIVEMILL_GO is unset", func(t *testing.T) {
		hostGo(t)
		rc, _, errs := run(t, t.TempDir(), t.TempDir(), nil, "HIVEMILL_GO= ")
		if rc != 1 || !strings.Contains(errs, "go not found") {
			t.Fatalf("rc=%d stderr=%q", rc, errs)
		}
	})

	t.Run("relative HIVEMILL_GO", func(t *testing.T) {
		home, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(home, "go-log")
		goBin := filepath.Join(home, "sdk", "bin", "go")
		fakeGo(t, goBin, "go1.27.1", log)
		rc, out, errs := run(t, home, t.TempDir(), nil, "HIVEMILL_GO=sdk/bin/go")
		if rc != 0 || out != "installer ran\n" {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
		built(t, log, goBin)
	})

	t.Run("padded HIVEMILL_GO", func(t *testing.T) {
		home := t.TempDir()
		log := filepath.Join(home, "go-log")
		goBin := filepath.Join(home, "sdk", "bin", "go")
		fakeGo(t, goBin, "go1.27.1", log)
		rc, out, errs := run(t, home, t.TempDir(), nil, "HIVEMILL_GO= \t"+goBin+"\t ")
		if rc != 0 || out != "installer ran\n" {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
		built(t, log, goBin)
	})

	t.Run("go only under HOME/.local/go", func(t *testing.T) {
		hostGo(t)
		home := t.TempDir()
		log := filepath.Join(home, "go-log")
		goBin := filepath.Join(home, ".local", "go", "bin", "go")
		fakeGo(t, goBin, "go1.27.0", log)
		rc, out, errs := run(t, home, home, nil)
		if rc != 0 || out != "installer ran\n" {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
		built(t, log, goBin)
	})

	t.Run("old go on PATH is passed over", func(t *testing.T) {
		hostGo(t)
		home := t.TempDir()
		log := filepath.Join(home, "go-log")
		old := filepath.Join(home, "oldgo", "go")
		fakeGo(t, old, "go1.27rc1", log)
		goBin := filepath.Join(home, ".local", "go", "bin", "go")
		fakeGo(t, goBin, "go1.28.0", log)
		rc, out, errs := run(t, home, home, []string{filepath.Dir(old)})
		if rc != 0 || out != "installer ran\n" {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
		built(t, log, goBin)
	})

	t.Run("only an old go", func(t *testing.T) {
		hostGo(t)
		home := t.TempDir()
		old := filepath.Join(home, ".local", "bin", "go")
		fakeGo(t, old, "go1.22.5", filepath.Join(home, "go-log"))
		rc, out, errs := run(t, home, home, nil)
		if rc != 1 || out != "" || !strings.Contains(errs, old) || !strings.Contains(errs, "go1.22.5") || !strings.Contains(errs, "Go 1.27 or newer") {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
	})

	t.Run("no go anywhere", func(t *testing.T) {
		hostGo(t)
		rc, out, errs := run(t, t.TempDir(), t.TempDir(), nil)
		if rc != 1 || out != "" || strings.Count(strings.TrimSpace(errs), "\n") != 0 || !strings.Contains(errs, "go not found") {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
	})
}
