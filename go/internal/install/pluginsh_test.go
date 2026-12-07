package install

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestPluginInstallShGoLookup checks that the plugin's install.sh picks go in the installer's order instead of
// running a bare go from PATH, and builds with it under GOTOOLCHAIN=local.
func TestPluginInstallShGoLookup(t *testing.T) {
	src := string(wrapperSource(t))
	if regexp.MustCompile(`(^|[\s;(&|])go build`).MatchString(src) {
		t.Error("install.sh still runs a bare `go build`")
	}
	if !strings.Contains(src, `GOTOOLCHAIN=local "$gobin" build`) {
		t.Error("install.sh does not build with the picked go under GOTOOLCHAIN=local")
	}
	order := []string{"HIVEMILL_GO", "command -v go", "/opt/homebrew/bin/go", "/usr/local/bin/go", "/usr/local/go/bin/go", "/.local/go/bin/go"}
	last := -1
	for _, s := range order {
		i := strings.Index(src, s)
		if i < 0 || i < last {
			t.Fatalf("install.sh lookup order: %q missing or out of order (%v)", s, order)
		}
		last = i
	}

	run := func(t *testing.T, home string, extraEnv ...string) (int, string, string) {
		root := t.TempDir()
		scripts := filepath.Join(root, "plugins", "hivemill", "scripts")
		tools := filepath.Join(root, "tools")
		scratch := filepath.Join(root, "scratch")
		for _, dir := range []string{scripts, tools, scratch, filepath.Join(root, "go", "cmd", "hivemill-install")} {
			mustMkdir(t, dir)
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
		cmd.Dir = root
		cmd.Env = append([]string{"PATH=" + tools, "TMPDIR=" + scratch, "HOME=" + home, "GOTOOLCHAIN=auto"}, extraEnv...)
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

	t.Run("bad HIVEMILL_GO", func(t *testing.T) {
		rc, _, errs := run(t, t.TempDir(), "HIVEMILL_GO="+filepath.Join(t.TempDir(), "nope"))
		if rc != 1 || !strings.Contains(errs, "HIVEMILL_GO=") || !strings.Contains(errs, "not an executable file") {
			t.Fatalf("rc=%d stderr=%q", rc, errs)
		}
	})

	t.Run("go only under HOME/.local/go", func(t *testing.T) {
		for _, p := range []string{"/opt/homebrew/bin/go", "/usr/local/bin/go", "/usr/local/go/bin/go"} {
			if IsExecFile(p) {
				t.Skipf("%s exists on this host and comes first", p)
			}
		}
		home := t.TempDir()
		log := filepath.Join(home, "go-log")
		goBin := filepath.Join(home, ".local", "go", "bin", "go")
		mustMkdir(t, filepath.Dir(goBin))
		fakeGo := "#!/bin/sh\nprintf '%s %s %s\\n' \"$0\" \"$GOTOOLCHAIN\" \"$1\" > " + log + "\nprintf '#!/bin/sh\\necho installer ran\\n' > \"$4\"\nchmod 700 \"$4\"\n"
		if err := os.WriteFile(goBin, []byte(fakeGo), 0o755); err != nil {
			t.Fatal(err)
		}
		rc, out, errs := run(t, home)
		if rc != 0 || out != "installer ran\n" {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
		got, err := os.ReadFile(log)
		if err != nil || string(got) != goBin+" local build\n" {
			t.Fatalf("go run as %q (%v), want %q", got, err, goBin+" local build\n")
		}
	})

	t.Run("no go anywhere", func(t *testing.T) {
		for _, p := range []string{"/opt/homebrew/bin/go", "/usr/local/bin/go", "/usr/local/go/bin/go"} {
			if IsExecFile(p) {
				t.Skipf("%s exists on this host", p)
			}
		}
		rc, out, errs := run(t, t.TempDir())
		if rc != 1 || out != "" || strings.Count(strings.TrimSpace(errs), "\n") != 0 || !strings.Contains(errs, "go not found") {
			t.Fatalf("rc=%d stdout=%q stderr=%q", rc, out, errs)
		}
	})
}
