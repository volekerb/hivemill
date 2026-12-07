package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFS answers isExec from a fixed set of executable paths.
func fakeFS(paths ...string) func(string) bool {
	set := map[string]bool{}
	for _, p := range paths {
		set[p] = true
	}
	return func(p string) bool { return set[p] }
}

func TestFindGo(t *testing.T) {
	home := "/srv/u"
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	for _, tc := range []struct {
		name  string
		env   map[string]string
		files []string
		want  string
	}{
		{"path hit wins over fallbacks", env, []string{"/bin/go", "/opt/homebrew/bin/go", "/usr/local/go/bin/go"}, "/bin/go"},
		{"user bin before PATH", env, []string{"/srv/u/.local/bin/go", "/usr/bin/go"}, "/srv/u/.local/bin/go"},
		{"homebrew only", env, []string{"/opt/homebrew/bin/go"}, "/opt/homebrew/bin/go"},
		{"homebrew before go.dev tarball", env, []string{"/usr/local/go/bin/go", "/opt/homebrew/bin/go"}, "/opt/homebrew/bin/go"},
		{"usr local go only", env, []string{"/usr/local/go/bin/go"}, "/usr/local/go/bin/go"},
		{"intel homebrew only", env, []string{"/usr/local/bin/go"}, "/usr/local/bin/go"},
		{"home local go only", env, []string{"/srv/u/.local/go/bin/go"}, "/srv/u/.local/go/bin/go"},
		{"no PATH uses the default path", map[string]string{}, []string{"/usr/bin/go"}, "/usr/bin/go"},
		{"HIVEMILL_GO wins", map[string]string{"PATH": "/usr/bin", "HIVEMILL_GO": "/opt/go/bin/go"},
			[]string{"/usr/bin/go", "/opt/go/bin/go"}, "/opt/go/bin/go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FindGo(tc.env, home, fakeFS(tc.files...))
			if err != nil || got != tc.want {
				t.Fatalf("FindGo = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestFindGoNoneFound(t *testing.T) {
	_, err := FindGo(map[string]string{"PATH": "/usr/bin:/bin"}, "/srv/u", fakeFS())
	if err == nil {
		t.Fatal("FindGo found a go on an empty file system")
	}
	want := "go not found: install Go 1.27 or newer (brew install go, or https://go.dev/dl) or set HIVEMILL_GO=/path/to/go"
	if err.Error() != want || strings.Contains(err.Error(), "\n") {
		t.Fatalf("error = %q, want the one line %q", err, want)
	}
}

func TestFindGoBadOverride(t *testing.T) {
	_, err := FindGo(map[string]string{"PATH": "/usr/bin", "HIVEMILL_GO": "/nope/go"}, "/srv/u", fakeFS("/usr/bin/go"))
	if err == nil || !strings.Contains(err.Error(), "HIVEMILL_GO=/nope/go") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("error = %v", err)
	}
}

// TestGoLookupRealFiles runs the lookup over temp dirs with real executable bits.
func TestGoLookupRealFiles(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	notExec := filepath.Join(dir, "plain", "go")
	exec := filepath.Join(dir, "bin", "go")
	for p, mode := range map[string]os.FileMode{notExec: 0o644, exec: 0o755} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"PATH": filepath.Dir(notExec) + ":" + filepath.Dir(exec)}
	got, err := (&OSHost{HomeDir: home, Env: env}).LookGo()
	if err != nil || got != exec {
		t.Fatalf("LookGo = %q, %v; want %q (a non-executable go is skipped)", got, err, exec)
	}
}

func TestGoLookupRunsWithLocalToolchain(t *testing.T) {
	got := strings.Join(goCmd("/opt/homebrew/bin/go", "build", "./cmd/x"), " ")
	if got != "env GOTOOLCHAIN=local /opt/homebrew/bin/go build ./cmd/x" {
		t.Fatalf("goCmd = %q", got)
	}
}
