package remotegate

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Exercise the real transport shell with a local SSH stand-in and an inspecting
// driver. No network or proposed-head program executes in these tests.
func transportFixture(t *testing.T, exit string) *fixture {
	t.Helper()
	f := newFixture(t)
	script, err := os.ReadFile(filepath.Join(f.root, "ci/remote_gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	f.root = filepath.Join(f.home, "trusted")
	f.write(filepath.Join(f.root, "ci/remote_gate.sh"), string(script), 0700)
	f.write(filepath.Join(f.root, "go/cmd/gate-supervisor/placeholder"), "trusted supervisor fixture", 0600)
	f.write(filepath.Join(f.stub, "ssh"), `#!/bin/bash
set -eu
printf '%s\n' "$*" >> "$SSH_CALL_LOG"
if [ -n "${TRANSPORT_HOOK-}" ] && [ ! -e "$SSH_CALL_LOG.hooked" ]; then
 touch "$SSH_CALL_LOG.hooked"
 bash -c "$TRANSPORT_HOOK"
fi
while [ "$1" = -o ]; do shift 2; done
shift
exec bash -c "$*"
`, 0700)
	f.write(filepath.Join(f.root, "ci/remote_gate_driver.sh"), `#!/bin/bash
set -eu
if [ "$1" = --pick-root ]; then echo /tmp; exit 0; fi
run=$1
printf 'INSPECT_BEGIN\n'
env | sort
printf 'INSPECT_HEAD\n'
(cd "$run/head" && find . -type f | sort && cat base.txt)
printf 'INSPECT_BASE\n'
cat "$run/base/base.txt"
printf 'INSPECT_TRUSTED\n'
cat "$run/trusted/go/cmd/gate-supervisor/placeholder"
printf '\nINSPECT_END\n'
exit `+exit+"\n", 0700)
	return f
}

func transportCleaned(t *testing.T, out string) {
	t.Helper()
	match := regexp.MustCompile(` dir (/tmp/fg-[A-Za-z0-9]{6}) `).FindStringSubmatch(out)
	if len(match) != 2 {
		t.Fatalf("no run directory: %s", out)
	}
	if _, err := os.Stat(match[1]); !os.IsNotExist(err) {
		t.Fatalf("run directory remains: %s (%v)", match[1], err)
	}
	if !strings.Contains(out, "removed ") {
		t.Fatalf("cleanup not reported: %s", out)
	}
}

func TestTransportExitAndCredentialIsolation(t *testing.T) {
	for _, code := range []string{"0", "7"} {
		t.Run(code, func(t *testing.T) {
			f := transportFixture(t, code)
			for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "SSH_AUTH_SOCK", "FACTORY_AGENT"} {
				f.vars[key] = "transport-secret-fixture"
			}
			out, rc := f.gate()
			if (code == "0" && rc != 0) || (code == "7" && rc != 7) {
				t.Fatalf("rc=%d %s", rc, out)
			}
			if !strings.Contains(out, "INSPECT_END") || strings.Contains(out, "transport-secret-fixture") {
				t.Fatalf("missing inspection or credential leak: %s", out)
			}
			calls, err := os.ReadFile(f.log)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
				for _, option := range []string{"BatchMode=yes", "ForwardAgent=no", "SendEnv=-*"} {
					if !strings.Contains(line, option) {
						t.Fatalf("missing %s: %s", option, line)
					}
				}
			}
			transportCleaned(t, out)
		})
	}
}

func TestTransportPreservesTrackedFilesDespiteAttributes(t *testing.T) {
	f := transportFixture(t, "0")
	f.write(filepath.Join(f.repo, ".gitattributes"), "go/** export-ignore\ngo export-ignore\nbase.txt export-subst\n", 0600)
	f.write(filepath.Join(f.repo, "base.txt"), "literal $Format:%H$\n", 0600)
	f.write(filepath.Join(f.repo, ".gitignore"), "hidden.txt\n", 0600)
	f.write(filepath.Join(f.repo, "hidden.txt"), "tracked despite ignore\n", 0600)
	f.git("add", ".")
	f.git("add", "-f", "hidden.txt")
	f.git("commit", "-qm", "archive contracts")
	out, rc := f.gate()
	for _, want := range []string{"./go/a_test.go", "./hidden.txt", "literal $Format:%H$", "INSPECT_BASE\nbase\n", "trusted supervisor fixture"} {
		if rc != 0 || !strings.Contains(out, want) {
			t.Fatalf("missing %q rc=%d %s", want, rc, out)
		}
	}
	transportCleaned(t, out)
}

func TestTransportRefusesChangesAfterPreflight(t *testing.T) {
	for _, hook := range []string{"printf changed > base.txt", "printf staged > added.txt; git add added.txt", "rm base.txt", "git -c commit.gpgsign=false commit --allow-empty -qm moved"} {
		t.Run(hook, func(t *testing.T) {
			f := transportFixture(t, "0")
			f.vars["TRANSPORT_HOOK"] = hook
			out, rc := f.gate()
			if rc != 2 || !strings.Contains(out, "before shipping") {
				t.Fatalf("%d %s", rc, out)
			}
			calls, err := os.ReadFile(f.log)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(calls), "tar -x") || strings.Contains(out, "INSPECT_BEGIN") {
				t.Fatalf("changed tree shipped: %s", out)
			}
			transportCleaned(t, out)
		})
	}
}

func TestTransportLocalHostAvoidsSSH(t *testing.T) {
	for _, host := range []string{"local", "matching-host"} {
		t.Run(host, func(t *testing.T) {
			f := transportFixture(t, "0")
			if host != "local" {
				f.write(filepath.Join(f.stub, "hostname"), "#!/bin/sh\necho matching-host\n", 0700)
			}
			f.vars["GATE_REMOTE_HOST"] = host
			out, rc := f.gate()
			if rc != 0 || !strings.Contains(out, "INSPECT_END") {
				t.Fatalf("%d %s", rc, out)
			}
			if host != "local" && !strings.Contains(out, "is this host") {
				t.Fatal(out)
			}
			f.noSSH()
			transportCleaned(t, out)
		})
	}
}

// Port of RemoteGate.test_run_roots_come_from_the_env. Root selection runs
// through the real transport and driver, with only SSH replaced locally.
func TestTransportRunRootsFromEnvironment(t *testing.T) {
	t.Run("invalid before SSH", func(t *testing.T) {
		f := newFixture(t)
		for _, roots := range []string{"/x;rm", "/tmp\n/tmp", "/tmp$(id)"} {
			f.vars["GATE_RUN_ROOTS"] = roots
			f.refuses("GATE_RUN_ROOTS has odd characters")
		}
	})
	t.Run("missing root reaches driver", func(t *testing.T) {
		f := transportFixture(t, "0")
		_, source, _, _ := runtime.Caller(0)
		driver, err := os.ReadFile(filepath.Join(filepath.Dir(source), "../../../../ci/remote_gate_driver.sh"))
		if err != nil {
			t.Fatal(err)
		}
		f.write(filepath.Join(f.root, "ci/remote_gate_driver.sh"), string(driver), 0700)
		missing := filepath.Join(f.home, "missing-root")
		f.vars["GATE_RUN_ROOTS"] = missing
		out, rc := f.gate()
		if rc != 2 || !strings.Contains(out, "no usable run root on gate-host among "+missing) {
			t.Fatalf("rc=%d %s", rc, out)
		}
		calls, err := os.ReadFile(f.log)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "--pick-root 82 "+missing) {
			t.Fatalf("wrong root or work attempted after refusal: %s", calls)
		}
	})
}
