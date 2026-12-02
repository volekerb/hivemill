package installsmoke

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAcceptanceChecks(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		err  error
		ok   bool
	}{
		{"root refusal", RootRefusal(Result{1, "refusing to run as root: normal user required"}), true},
		{"root allowed", RootRefusal(Result{0, "RESULT PASS"}), false},
		{"root other error", RootRefusal(Result{1, "RESULT FAIL step=tools"}), false},
		{"rerun untouched", RerunRefusal(Result{4, "nothing was touched"}, now, now), true},
		{"rerun exit", RerunRefusal(Result{0, "RESULT PASS"}, now, now), false},
		{"rerun touched", RerunRefusal(Result{4, "nothing was touched"}, now, now.Add(time.Nanosecond)), false},
		{"rerun reason", RerunRefusal(Result{4, "other error"}, now, now), false},
		{"healthy", Health(Result{0, "last good pass 1s ago"}), true},
		{"no database", Health(Result{1, "cannot open database: no such file"}), true},
		{"unhealthy", Health(Result{1, "last good pass 2h ago"}), false},
		{"health crash", Health(Result{2, "cannot open database"}), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if (c.err == nil) != c.ok {
				t.Fatalf("err=%v, want pass=%v", c.err, c.ok)
			}
		})
	}
}
func TestNewestTag(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a refs/tags/v0.4.9\nb refs/tags/v0.10.0\nc refs/tags/v0.10.0^{}\nd refs/tags/v0.11.0-rc1\ne refs/tags/v0.9.12\nf refs/heads/v9.9.9\n", "v0.10.0"},
		{"a refs/tags/v1.0.0-rc1\nb refs/heads/v2.0.0\n", ""}, {"", ""},
		{"a refs/tags/v1.9.9\nb refs/tags/v2.0.0\nc refs/tags/v1.10.0", "v2.0.0"},
	} {
		if got := NewestTag(c.in); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}
func TestUserCommand(t *testing.T) {
	p := UserPath("/srv/u", "/opt/go/bin")
	if p != "/srv/u/.local/bin:/opt/go/bin:/usr/local/bin:/usr/bin:/bin" {
		t.Fatal(p)
	}
	c := UserCommand("/srv/u", "/opt/go/bin", []string{"go", "version"}, []string{"A=1"})
	want := []string{"runuser", "-u", "hmtest", "--", "env", "-i", "HOME=/srv/u", "PATH=" + p, "LANG=C.UTF-8", "A=1", "go", "version"}
	if strings.Join(c, "\n") != strings.Join(want, "\n") {
		t.Fatal(c)
	}
}
func TestGoBinDir(t *testing.T) {
	d := t.TempDir()
	real := filepath.Join(d, "toolcache", "go", "bin")
	link := filepath.Join(d, "shims")
	if err := os.MkdirAll(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(link, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "go"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, "go"), filepath.Join(link, "go")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", link)
	got, err := GoBinDir()
	want, _ := filepath.EvalSymlinks(real)
	if err != nil || got != want {
		t.Fatalf("%q %v", got, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := GoBinDir(); err == nil || !strings.Contains(err.Error(), "setup-go") {
		t.Fatal(err)
	}
}
func TestStageInstallerThroughVerifier(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Fatal("verifier test needs curl:", err)
	}
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	fake := func(_ time.Duration, _ []string, args ...string) Result {
		for i, s := range args {
			if s == "env" {
				return Result{0, "go: downloading toolchain\nlinux\namd64\n"}
			}
			if s == "-o" {
				if err := os.WriteFile(args[i+1], []byte("#!/bin/sh\necho \"built $*\"\nexit 3\n"), 0755); err != nil {
					t.Fatal(err)
				}
				return Result{0, ""}
			}
		}
		t.Fatalf("unexpected %v", args)
		return Result{}
	}
	d := t.TempDir()
	// The staged executable is a shell fixture: model Linux independently of the
	// test host (including shells running under translation on Apple Silicon).
	tools := filepath.Join(d, "tools")
	if err := os.Mkdir(tools, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "uname"), []byte("#!/bin/sh\ncase $1 in -s) echo Linux;; -m) echo x86_64;; esac\n"), 0755); err != nil {
		t.Fatal(err)
	}
	installer, base, err := Stage(root, filepath.Join(d, "stage"), fake, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	r := RunCommand(time.Minute, []string{"PATH=" + tools + ":" + os.Getenv("PATH"), "HOME=" + d, "HIVEMILL_INSTALL_BASE_URL=" + base}, installer, "--check")
	if r.Code != 3 || r.Output != "built --check\n" {
		t.Fatalf("%+v", r)
	}
}
func TestStageFailsClosed(t *testing.T) {
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	fake := func(_ time.Duration, _ []string, _ ...string) Result { return Result{1, "build failure"} }
	if _, _, err := Stage(root, t.TempDir(), fake, io.Discard); err == nil {
		t.Fatal("build failure ignored")
	}
}
func TestRunCommand(t *testing.T) {
	if r := RunCommand(time.Second, nil, "sh", "-c", "echo fail; exit 7"); r.Code != 7 || r.Output != "fail\n" {
		t.Fatal(r)
	}
	if r := RunCommand(time.Second, nil, "/nonexistent-install-smoke-command"); r.Code != 127 {
		t.Fatal(r)
	}
	if r := RunCommand(20*time.Millisecond, nil, "sh", "-c", "exec sleep 5"); r.Code != 124 {
		t.Fatal(r)
	}
}
