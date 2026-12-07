package install

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	// Real fallback installations may follow the PATH fixture. Assert selection
	// order and executable filtering without depending on the host having none.
	if err != nil || len(got) == 0 || got[0] != exec || slices.Contains(got, notExec) {
		t.Fatalf("LookGo = %q, %v; want %q first and non-executable %q absent", got, err, exec, notExec)
	}
}

func TestGoLookupRunsWithLocalToolchain(t *testing.T) {
	got := strings.Join(goCmd("/opt/homebrew/bin/go", "build", "./cmd/x"), " ")
	if got != "/usr/bin/env -u GOROOT GOTOOLCHAIN=local GOWORK=off /opt/homebrew/bin/go build ./cmd/x" {
		t.Fatalf("goCmd = %q", got)
	}
}

func TestFindGoRelativeHitIsAbsolute(t *testing.T) {
	got, err := FindGo(map[string]string{"PATH": "", "HIVEMILL_GO": "sdk/go"}, "/srv/u", fakeFS("sdk/go"))
	if err != nil || !filepath.IsAbs(got) || !strings.HasSuffix(got, "/sdk/go") {
		t.Fatalf("HIVEMILL_GO: FindGo = %q, %v; want an absolute path", got, err)
	}
	got, err = FindGo(map[string]string{"PATH": ":bin:/usr/bin"}, "/srv/u", fakeFS("go", "bin/go", "/usr/bin/go"))
	if err != nil || got != "/usr/bin/go" {
		t.Fatalf("relative PATH entries: FindGo = %q, %v; want /usr/bin/go", got, err)
	}
}

func TestGoLookupVersionCheck(t *testing.T) {
	for out, ok := range map[string]bool{
		"go version go1.27.3 darwin/arm64\n": true,
		"go version go1.28rc1 linux/amd64\n": true,
		"go version devel +abc linux/amd64":  true,
		"go version go1.26.4 darwin/arm64\n": false,
		"go version go1.9 linux/amd64\n":     false,
		"go version go1.27rc1 linux/amd64\n": false,
		"go version go1.270 linux/amd64\n":   true,
		"some shim 1.0\n":                    false,
		"warning: GOPATH set to GOROOT (/usr/local/go1.19) has no effect\ngo version go1.27.3 linux/amd64\n": true,
	} {
		err := checkGoVersion("/opt/homebrew/bin/go", out)
		if (err == nil) != ok {
			t.Errorf("checkGoVersion(%q) = %v, want ok=%v", out, err, ok)
		}
		if err != nil && (strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "HIVEMILL_GO=")) {
			t.Errorf("not one fix line: %q", err)
		}
	}
}

// TestGoLookupMinMatchesGoMod keeps goMinMinor in step with go/go.mod.
func TestGoLookupMinMatchesGoMod(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("\ngo 1.%d\n", goMinMinor)
	if !strings.Contains(string(b), want) || !strings.Contains(goNotFound, fmt.Sprintf("Go 1.%d ", goMinMinor)) {
		t.Fatalf("go.mod or goNotFound does not say go 1.%d", goMinMinor)
	}
}

// TestGoLookupOldGoStopsInstall: a go older than go.mod stops at prereqs, before anything is cloned.
func TestGoLookupOldGoStopsInstall(t *testing.T) {
	f := newFake(t)
	f.login(t)
	f.rules = func(argv []string) (int, string, bool) {
		if strings.Join(argv, " ") == "/usr/bin/env -u GOROOT GOTOOLCHAIN=local GOWORK=off go version" {
			return 0, "go version go1.26.4 darwin/arm64\n", true
		}
		return 0, "", false
	}
	rc, out, _ := runMain(t, f, "--yes", "--no-systemd", "--repo-url", testRepo)
	if rc != 3 || !strings.Contains(out, "missing: go.") || !strings.Contains(out, "go is go1.26, older than go1.27") {
		t.Fatalf("rc=%d\n%s", rc, out)
	}
	if len(f.muts) != 0 {
		t.Fatalf("something ran with an old go: %v", f.muts)
	}
}

// TestGoLookupSkipsOldGo: an old go first on PATH does not hide a new one at a fallback path; one that cannot run
// is passed over too.
func TestGoLookupSkipsOldGo(t *testing.T) {
	cands, err := FindGoAll(map[string]string{"PATH": "/usr/bin:/bin:/usr/bin"}, "/srv/u",
		fakeFS("/usr/bin/go", "/opt/homebrew/bin/go", "/usr/local/go/bin/go"))
	if err != nil || strings.Join(cands, " ") != "/usr/bin/go /opt/homebrew/bin/go /usr/local/go/bin/go" {
		t.Fatalf("FindGoAll = %v, %v", cands, err)
	}
	versions := map[string]string{"/usr/bin/go": "go version go1.22.2 linux/amd64\n", "/usr/local/go/bin/go": "go version go1.27.3 linux/amd64\n"}
	run := func(argv []string) (int, string) {
		goBin := argv[len(goEnv)]
		if v, ok := versions[goBin]; ok {
			return 0, v
		}
		return 126, "permission denied"
	}
	goBin, out, err := pickGo(cands, run)
	if err != nil || goBin != "/usr/local/go/bin/go" || !strings.Contains(out, "go1.27.3") {
		t.Fatalf("pickGo = %q, %q, %v; want the go1.27 at /usr/local/go/bin/go", goBin, out, err)
	}
	_, _, err = pickGo(cands[:2], run)
	if err == nil || !strings.Contains(err.Error(), "/usr/bin/go is go1.22") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("all old: error = %v; want the first candidate's one line", err)
	}
}
