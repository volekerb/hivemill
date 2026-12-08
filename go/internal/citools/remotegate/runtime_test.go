package remotegate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func runtimeFixture(t *testing.T) *fixture {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux driver uses /proc and native supervisor")
	}
	f := transportFixture(t, "0")
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	copyFile := func(src, dst string) {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		f.write(dst, string(b), 0700)
	}
	copyFile(filepath.Join(root, "ci/remote_gate_driver.sh"), filepath.Join(f.root, "ci/remote_gate_driver.sh"))
	sources, err := filepath.Glob(filepath.Join(root, "go/cmd/gate-supervisor/*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range sources {
		if !strings.HasSuffix(src, "_test.go") {
			copyFile(src, filepath.Join(f.root, "go/cmd/gate-supervisor", filepath.Base(src)))
		}
	}
	return f
}

// supervisorCacheOnce finds the caller's Go build cache for the supervisor
// build. The driver builds the supervisor with HOME set to the fixture's empty
// home; without a shared cache every run compiles it and its standard library
// dependencies cold at -p 2, which under a loaded gate outlasts the fixture's
// command timeout. Only that trusted build shares the cache: the probed project
// steps still see the driver's isolated environment.
var supervisorCacheOnce = sync.OnceValues(func() (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin/go"), "env", "GOCACHE").Output()
	cache := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(cache) {
		return "", fmt.Sprintf("go env GOCACHE = %q (%v)", cache, err)
	}
	if err := os.MkdirAll(cache, 0777); err != nil {
		return "", err.Error()
	}
	probe, err := os.CreateTemp(cache, "remotegate-probe-")
	if err != nil {
		return "", err.Error()
	}
	probe.Close()
	os.Remove(probe.Name())
	return "GOCACHE='" + strings.ReplaceAll(cache, "'", `'\''`) + "' ", ""
})

// supervisorCache returns a shell assignment for the stub's supervisor build,
// or "" (a cold build, as before) when the caller's cache is unusable.
func supervisorCache(t *testing.T) string {
	t.Helper()
	assign, reason := supervisorCacheOnce()
	if reason != "" {
		t.Logf("supervisor build without the shared Go cache: %s", reason)
	}
	return assign
}

// Run the actual trusted driver and supervisor. Only SSH and the proposed
// project's Go commands are stand-ins; the supervisor uses the real toolchain.
func TestDriverRuntimeEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux driver uses /proc and native supervisor")
	}
	for _, host := range []string{"gate-host", "local"} {
		t.Run(host, func(t *testing.T) {
			f := runtimeFixture(t)
			if host == "local" {
				// Make the interval between a driver's directory removal and exit observable.
				// The supervisor must own that removal: otherwise it mistakes normal cleanup
				// for cancellation and replaces the actual check result with exit 143.
				driver := filepath.Join(f.root, "ci/remote_gate_driver.sh")
				b, err := os.ReadFile(driver)
				if err != nil {
					t.Fatal(err)
				}
				f.write(driver, strings.Replace(string(b), "real_home=$HOME", `rm() {
  command rm "$@"
  if [[ ${!#} == "$run" ]]; then sleep 0.3; fi
}
real_home=$HOME`, 1), 0700)
			}
			f.write(filepath.Join(f.home, ".local/go/bin/go"), fmt.Sprintf(`#!/bin/bash
case "$*" in
 *gate-supervisor*) %sexec %q "$@" ;;
esac
printf 'DRIVER_PROBE_BEGIN\n'
env | sort
stat -c 'MODE %%a %%n' "$HOME/.." "$TMPDIR"
find "$HOME/../head" -mindepth 1 -maxdepth 1 -printf 'SHIPPED %%f\n'
printf 'DRIVER_PROBE_END\n'
exit 7
`, supervisorCache(t), filepath.Join(runtime.GOROOT(), "bin/go")), 0700)
			for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "SSH_AUTH_SOCK", "FACTORY_AGENT"} {
				f.vars[key] = "driver-secret-fixture"
			}
			f.write(filepath.Join(f.repo, ".git/info/exclude"), ".ssh/\n.claude/\nfactory.db\n", 0600)
			for _, name := range []string{".ssh/private", ".claude/private", "factory.db"} {
				f.write(filepath.Join(f.repo, name), "untracked-private-fixture", 0600)
			}
			f.vars["GATE_REMOTE_HOST"], f.vars["GATE_SHARDS"] = host, "12"
			out, rc := f.gate()
			if rc != 1 || !strings.Contains(out, "DRIVER_PROBE_END") || !strings.Contains(out, "remote-gate-driver: FAIL") {
				t.Fatalf("rc=%d %s", rc, out)
			}
			if strings.Contains(out, "driver-secret-fixture") {
				t.Fatal("credential reached a project step")
			}
			match := regexp.MustCompile(` dir ((?:/var)?/tmp/fg-[A-Za-z0-9]{6}) `).FindStringSubmatch(out)
			if len(match) != 2 {
				t.Fatalf("missing run directory: %s", out)
			}
			run := match[1]
			fs, status := f.command("stat", "-f", "-c", "%T", "/var/tmp")
			if status == 0 && strings.TrimSpace(fs) != "tmpfs" && strings.TrimSpace(fs) != "ramfs" && !strings.HasPrefix(run, "/var/tmp/") {
				t.Fatalf("disk-backed root not selected: %s (%s)", run, fs)
			}
			allowed := map[string]bool{".git": true, "base.txt": true, "go": true, "tests": true}
			seen := map[string]bool{}
			for _, line := range strings.Split(out, "\n") {
				if name, ok := strings.CutPrefix(line, "SHIPPED "); ok {
					if !allowed[name] {
						t.Fatalf("unexpected shipped entry %q", name)
					}
					seen[name] = true
				}
			}
			if len(seen) != len(allowed) {
				t.Fatalf("incomplete shipped tree inspection: %v", seen)
			}
			if len(run+"/tmp")+82 > 107 {
				t.Fatalf("socket path too long: %s", run)
			}
			for _, want := range []string{"HOME=" + run + "/home", "TMPDIR=" + run + "/tmp", "GOTMPDIR=" + run + "/tmp", "FACTORY_HOME=" + run + "/factory-home", "MODE 711 " + run + "/home/..", "MODE 711 " + run + "/tmp"} {
				if !strings.Contains(out, want+"\n") {
					t.Fatalf("missing %q: %s", want, out)
				}
			}
			jobs := regexp.MustCompile(`(?m)^GATE_SHARDS=([0-9]+)$`).FindStringSubmatch(out)
			if len(jobs) != 2 {
				t.Fatalf("missing job cap: %s", out)
			}
			n, _ := strconv.Atoi(jobs[1])
			if n < 1 || n > 8 || n > runtime.NumCPU() {
				t.Fatalf("bad jobs %d", n)
			}
			if _, err := os.Stat(run); !os.IsNotExist(err) {
				t.Fatalf("run directory remains: %v", err)
			}
			if !strings.Contains(out, "removed "+host+":"+run) {
				t.Fatalf("cleanup not reported: %s", out)
			}
			if host == "local" {
				f.noSSH()
			}
		})
	}
}
