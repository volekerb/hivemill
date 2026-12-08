package install

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wrapperSource(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/install-wrapper")
	if err != nil {
		t.Fatal(err)
	}
	path := "../../../plugins/hivemill/scripts/install.sh"
	if real, err := os.ReadFile(path); err == nil {
		if !bytes.Equal(real, data) {
			t.Fatal("install-wrapper fixture differs from shipped install.sh")
		}
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm()&0111 == 0 {
			t.Fatal("shipped wrapper is not executable", err)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return data
}

// isolatedWrapper redirects only system-wide Go candidates into the fixture.
// This keeps fallback and missing-tool tests independent of the host installation;
// wrapperSource still verifies the shipped script and its checked-in fixture match.
func isolatedWrapper(t *testing.T, root string) []byte {
	t.Helper()
	src := string(wrapperSource(t))
	for i, candidate := range goFallbacks {
		src = strings.ReplaceAll(src, candidate, filepath.Join(root, "system-go", fmt.Sprint(i), "go"))
	}
	return []byte(src)
}

func TestInstallerWrapperRoutesArgumentsAndFailures(t *testing.T) {
	for _, route := range []string{"packaged", "source", "build failure", "missing Go"} {
		for _, code := range []int{0, 1, 2, 3, 4} {
			if code != 0 && (route == "build failure" || route == "missing Go") {
				continue
			}
			t.Run(fmt.Sprintf("%s/exit%d", route, code), func(t *testing.T) {
				root := t.TempDir()
				scripts := filepath.Join(root, "plugins", "a plugin", "scripts")
				tools := filepath.Join(root, "tools")
				scratch := filepath.Join(root, "scratch")
				for _, dir := range []string{scripts, tools, scratch} {
					mustMkdir(t, dir)
				}
				wrapper := filepath.Join(scripts, "install.sh")
				if err := os.WriteFile(wrapper, isolatedWrapper(t, root), 0755); err != nil {
					t.Fatal(err)
				}
				asset := filepath.Join(root, "asset")
				body := "#!/bin/sh\nfor a in \"$@\"; do printf 'arg=%s\\n' \"$a\"; done\nprintf 'root=%s\\n' \"${HIVEMILL_PLUGIN_ROOT:-packaged}\"\nprintf 'fixture stderr\\n' >&2\nexit \"$ASSET_RC\"\n"
				mustWrite(t, asset, body)
				// Packaged installs must execute the adjacent non-executable verifier via sh.
				mustWrite(t, filepath.Join(scripts, "install"), body)
				for _, name := range []string{"dirname", "mktemp", "rm", "cp", "chmod"} {
					path, err := exec.LookPath(name)
					if err != nil {
						t.Fatal(err)
					}
					if err = os.Symlink(path, filepath.Join(tools, name)); err != nil {
						t.Fatal(err)
					}
				}
				if route != "packaged" {
					mustMkdir(t, filepath.Join(root, "go", "cmd", "hivemill-install"))
					mustWrite(t, filepath.Join(root, "go", "cmd", "hivemill-install", "main.go"), "package main\n")
					mustWrite(t, filepath.Join(root, "go", "go.mod"), "module fixture\n")
				}
				if route != "missing Go" {
					fakeGo := `#!/bin/sh
[ "$GOWORK" = off ] && [ -z "$GOFLAGS" ] || exit 91
[ "$1" = version ] && { echo "go version go1.27.0 linux/amd64"; exit 0; }
[ "$1" = build ] && [ "$2" = -buildvcs=false ] && [ "$3" = -o ] && [ "$5" = ./cmd/hivemill-install ] || exit 92
pwd > "$BUILD_LOG"
umask >> "$BUILD_LOG"
[ "$BUILD_RC" = 0 ] || exit "$BUILD_RC"
cp "$ASSET" "$4"
chmod 700 "$4"
`
					if err := os.WriteFile(filepath.Join(tools, "go"), []byte(fakeGo), 0755); err != nil {
						t.Fatal(err)
					}
				}
				buildRC := 0
				if route == "build failure" {
					buildRC = 6
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, wrapper, "--yes", "--ref", "v1 2", "", "*")
				cmd.Dir = root
				log := filepath.Join(root, "build-log")
				cmd.Env = []string{"PATH=" + tools, "HOME=" + filepath.Join(root, "home"), "TMPDIR=" + scratch, "ASSET=" + asset, fmt.Sprintf("ASSET_RC=%d", code), fmt.Sprintf("BUILD_RC=%d", buildRC), "BUILD_LOG=" + log, "GOWORK=untrusted", "GOFLAGS=untrusted"}
				var out, errs bytes.Buffer
				cmd.Stdout = &out
				cmd.Stderr = &errs
				err := cmd.Run()
				got := 0
				if ee, ok := err.(*exec.ExitError); ok {
					got = ee.ExitCode()
				} else if err != nil {
					t.Fatal(err)
				}
				want := code
				if route == "build failure" {
					want = 6
				}
				if route == "missing Go" {
					want = 1
				}
				if got != want {
					t.Fatalf("exit=%d want=%d stderr=%s", got, want, &errs)
				}
				if route == "packaged" || route == "source" {
					pluginRoot := "packaged"
					if route == "source" {
						pluginRoot = scripts + "/.."
					}
					if out.String() != "arg=--yes\narg=--ref\narg=v1 2\narg=\narg=*\nroot="+pluginRoot+"\n" || errs.String() != "fixture stderr\n" {
						t.Fatalf("argument or output forwarding failed: stdout=%q stderr=%q", &out, &errs)
					}
				} else if out.Len() != 0 {
					t.Fatal("installer ran after build/preflight failure", &out)
				}
				entries, err := os.ReadDir(scratch)
				if err != nil || len(entries) != 0 {
					t.Fatal("temporary build directory leaked", entries, err)
				}
				data, err := os.ReadFile(log)
				if route == "source" || route == "build failure" {
					fields := strings.Fields(string(data))
					if err != nil || len(fields) != 2 || filepath.Clean(fields[0]) != filepath.Join(root, "go") || strings.TrimLeft(fields[1], "0") != "77" {
						t.Fatalf("build location or private umask wrong: %q %v", data, err)
					}
				} else if !os.IsNotExist(err) {
					t.Fatal("unexpected Go build", err)
				}
				if route == "missing Go" && !strings.Contains(errs.String(), "go not found") {
					t.Fatal("missing actionable Go diagnostic")
				}
			})
		}
	}
}
