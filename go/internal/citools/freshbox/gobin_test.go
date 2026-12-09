package freshbox

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakePaths struct {
	modes map[string]fs.FileMode
	links map[string]string
}

func (f fakePaths) LstatMode(p string) (fs.FileMode, error) {
	if _, ok := f.links[p]; ok {
		return fs.ModeSymlink | 0o777, nil
	}
	if v, ok := f.modes[p]; ok {
		return v, nil
	}
	return 0, fs.ErrNotExist
}
func (f fakePaths) Readlink(p string) (string, error) {
	if t, ok := f.links[p]; ok {
		return t, nil
	}
	return "", fs.ErrInvalid
}

const dir = fs.ModeDir

func TestPreflightGoBinUnreachable(t *testing.T) {
	modes := map[string]fs.FileMode{
		"/srv":                 dir | 0o755,
		"/srv/owner":           dir | 0o700,
		"/srv/owner/go":        dir | 0o755,
		"/srv/owner/go/bin":    dir | 0o755,
		"/srv/owner/go/bin/go": 0o755,
		"/opt":                 dir | 0o755,
		"/opt/go":              0o700,
		"/opt/bin":             dir | 0o755,
		"/opt/bin/go":          0o711,
		"/usr":                 dir | 0o755,
		"/usr/bin":             dir | 0o755,
		"/usr/local":           dir | 0o755,
		"/usr/local/go":        dir | 0o755,
		"/usr/local/go/bin":    dir | 0o755,
		"/usr/local/go/bin/go": 0o755,
	}
	links := map[string]string{
		"/usr/bin/go":        "/srv/owner/go/bin/go",
		"/usr/bin/go-mid":    "../../srv/owner/link",
		"/srv/owner/link":    "/usr/local/go/bin/go", // both ends reachable, the middle link is not
		"/usr/bin/go-loop":   "go-loop",
		"/usr/bin/go-direct": "../local/go/bin/../bin/go",
	}
	fsys := fakePaths{modes, links}
	for _, c := range []struct{ path, blocker string }{
		{"/srv/owner/go/bin/go", "/srv/owner is not searchable by other users (needs o+x)"},
		{"/usr/bin/go", "/srv/owner is not searchable"},
		{"/usr/bin/go-mid", "/srv/owner is not searchable"},
		{"/usr/bin/go-loop", "too many levels of symbolic links"},
		{"/opt/go/go", "/opt/go is not a directory"},
		{"/opt/bin/go", "/opt/bin/go is not readable and executable"},
		{"/opt/bin/missing", "/opt/bin/missing cannot be inspected"},
		{"/usr/local/go/bin", "/usr/local/go/bin is not a regular file"},
		{"opt/bin/go", "is not an absolute path"},
	} {
		err := CheckGoBinary(fsys, c.path)
		if err == nil || !strings.Contains(err.Error(), c.blocker) || !strings.Contains(err.Error(), "/usr/local/go") || !strings.Contains(err.Error(), "--go-bin "+c.path+" ") {
			t.Errorf("%s: got %v, want refusal naming %q and the fix", c.path, err, c.blocker)
		}
	}
	if err := CheckGoBinary(fsys, "/usr/bin/go-direct"); err != nil {
		t.Fatalf("relative link through reachable dirs refused: %v", err)
	}

	// In the trial, the refusal comes before useradd: no account is created or deleted.
	runtime, _ := newRuntimeFake()
	delete(runtime.users, "fbtest")
	h := &trialFake{runtimeFake: runtime, modes: modes}
	_, safety := fixture()
	o := TrialOptions{Safety: safety, Repo: PublicRepo, Ref: "main", GoBinary: "/srv/owner/go/bin/go", LoginTimeout: time.Minute}
	report := &testReport{}
	if code := RunTrial(context.Background(), h, o, strings.NewReader(""), io.Discard, report); code == 0 {
		t.Fatal("unreachable go-bin accepted")
	}
	if _, created := h.users["fbtest"]; created {
		t.Fatal("account created before go-bin refusal")
	}
	if h.deletes != 0 || h.installs != 0 || !strings.Contains(strings.Join(report.lines, "\n"), "FAIL --go-bin /srv/owner/go/bin/go is not usable by the disposable account: /srv/owner is not searchable") {
		t.Fatalf("lines=%v deletes=%d", report.lines, h.deletes)
	}
}

func TestPreflightGoBinReachable(t *testing.T) {
	fsys := fakePaths{map[string]fs.FileMode{
		"/usr":                 dir | 0o755,
		"/usr/bin":             dir | 0o755,
		"/usr/local":           dir | 0o755,
		"/usr/local/go":        dir | 0o751,
		"/usr/local/go/bin":    dir | 0o711,
		"/usr/local/go/bin/go": 0o755,
	}, map[string]string{"/usr/bin/go": "../local/go/bin/go"}}
	for _, p := range []string{"/usr/local/go/bin/go", "/usr/local//go/./bin/go", "/usr/bin/go"} {
		if err := CheckGoBinary(fsys, p); err != nil {
			t.Fatal(err)
		}
	}

	// The OS adapter follows a real symlink chain.
	d := t.TempDir()
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(d, "go")
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("go", filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	// Test temp roots may be private (0700); only that refusal is acceptable here.
	if err := CheckGoBinary(OSHost{}, filepath.Join(d, "link")); err != nil && !strings.Contains(err.Error(), "needs o+x") {
		t.Fatal(err)
	}
}
