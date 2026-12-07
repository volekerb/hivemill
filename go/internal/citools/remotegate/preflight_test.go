// Package remotegate tests the trusted shell entry points without Python or SSH.
package remotegate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	t                           *testing.T
	root, repo, home, stub, log string
	vars                        map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	dir := t.TempDir()
	f := &fixture{t: t, root: filepath.Clean(filepath.Join(filepath.Dir(file), "../../../..")), repo: filepath.Join(dir, "repo"), home: filepath.Join(dir, "home"), stub: filepath.Join(dir, "bin"), log: filepath.Join(dir, "ssh.log"), vars: map[string]string{"GATE_REMOTE_HOST": "gate-host"}}
	for _, d := range []string{f.repo, f.home, f.stub} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.write(filepath.Join(f.stub, "ssh"), "#!/bin/sh\nprintf 'called\\n' >> \"$SSH_CALL_LOG\"\nexit 97\n", 0700)
	f.git("init", "-q", "-b", "main")
	f.write(filepath.Join(f.repo, "base.txt"), "base\n", 0600)
	f.git("add", ".")
	f.git("commit", "-qm", "base")
	f.git("update-ref", "refs/remotes/origin/main", "HEAD")
	f.write(filepath.Join(f.repo, "go", "a_test.go"), "package demo\nfunc TestOne() {}\n", 0600)
	f.write(filepath.Join(f.repo, "go", "nested", "b_test.go"), "package demo\nfunc TestTwo() {}\nfunc TestThree() {}\n", 0600)
	f.write(filepath.Join(f.repo, "tests", "test_old.py"), "def test_legacy(): pass\n", 0600)
	f.git("add", ".")
	f.git("commit", "-qm", "head")
	return f
}
func (f *fixture) write(p, s string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) environment() []string {
	env := []string{"PATH=" + f.stub + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + f.home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid", "SSH_CALL_LOG=" + f.log, "LC_ALL=C"}
	for k, v := range f.vars {
		env = append(env, k+"="+v)
	}
	return env
}
func (f *fixture) command(name string, args ...string) (string, int) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = f.repo
	c.Env = f.environment()
	out, err := c.CombinedOutput()
	if ctx.Err() != nil {
		f.t.Fatalf("command timed out: %s %s", name, out)
	}
	if err == nil {
		return string(out), 0
	}
	if e, ok := err.(*exec.ExitError); ok {
		return string(out), e.ExitCode()
	}
	f.t.Fatal(err)
	return "", -1
}
func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, rc := f.command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
	if rc != 0 {
		f.t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(out)
}
func (f *fixture) gate(args ...string) (string, int) {
	return f.command("bash", append([]string{filepath.Join(f.root, "ci/remote_gate.sh")}, args...)...)
}
func (f *fixture) noSSH() {
	f.t.Helper()
	if _, err := os.Stat(f.log); !os.IsNotExist(err) {
		f.t.Fatalf("unexpected SSH invocation: %v", err)
	}
}
func (f *fixture) refuses(needle string, args ...string) {
	f.t.Helper()
	out, rc := f.gate(args...)
	if rc != 2 || !strings.Contains(out, needle) {
		f.t.Fatalf("rc=%d output=%q; want refusal %q", rc, out, needle)
	}
	f.noSSH()
}

func TestHelpAndArguments(t *testing.T) {
	f := newFixture(t)
	out, rc := f.gate("--help")
	if rc != 0 || !strings.Contains(out, "--count") {
		t.Fatalf("%d %s", rc, out)
	}
	f.refuses("unknown argument", "--bogus")
	f.refuses("one argument", "--count", "--plan")
	f.noSSH()
}
func TestInvalidHostBeforeSSH(t *testing.T) {
	f := newFixture(t)
	for _, host := range []string{"", "-oProxyCommand=x", "a b"} {
		f.vars["GATE_REMOTE_HOST"] = host
		f.refuses("GATE_REMOTE_HOST")
	}
	delete(f.vars, "GATE_REMOTE_HOST")
	f.refuses("GATE_REMOTE_HOST")
	if out, rc := f.gate("--count"); rc != 0 {
		t.Fatalf("count without host: %d %s", rc, out)
	}
	f.noSSH()
}
func TestInvalidShardsBeforeSSH(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"abc", "0", "-1"} {
		f.vars["GATE_SHARDS"] = n
		f.refuses("GATE_SHARDS")
	}
}
func TestInvalidTimeoutBeforeSSH(t *testing.T) {
	f := newFixture(t)
	for _, n := range []string{"abc", "0", "-1", "01", "1;exit"} {
		f.vars["GATE_TIMEOUT_S"] = n
		f.refuses("GATE_TIMEOUT_S")
	}
}
func TestBaseMustExist(t *testing.T) {
	f := newFixture(t)
	f.git("update-ref", "-d", "refs/remotes/origin/main")
	f.refuses("no merge base")
	f.vars["GATE_BASE"] = f.git("rev-parse", "HEAD^")
	out, rc := f.gate()
	if rc != 2 || !strings.Contains(out, "no usable run root") {
		t.Fatalf("explicit base did not reach SSH: %d %s", rc, out)
	}
	if _, err := os.Stat(f.log); err != nil {
		t.Fatalf("valid explicit base refused before transport: %v", err)
	}
}
func TestDirtyTreeRefused(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.repo, "untracked.txt")
	f.write(p, "saved work", 0600)
	f.refuses("untracked.txt")
	f.refuses("untracked.txt", "--count")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.repo, "base.txt"), "edited", 0600)
	f.refuses("refusing")
	f.git("add", "base.txt")
	f.refuses("refusing")
	b, err := os.ReadFile(filepath.Join(f.repo, "base.txt"))
	if err != nil || string(b) != "edited" {
		t.Fatalf("changed user edits: %s %v", b, err)
	}
}
func TestCountUsesGoTestsWithoutSSH(t *testing.T) {
	f := newFixture(t)
	out, rc := f.gate("--count")
	if rc != 0 || strings.TrimSpace(out) != "3" {
		t.Fatalf("%d %s", rc, out)
	}
	f.noSSH()
}
func TestPlanMatchesExecutedSteps(t *testing.T) {
	f := newFixture(t)
	out, rc := f.gate("--plan")
	if rc != 0 {
		t.Fatal(out)
	}
	steps := strings.Fields(out)
	want := []string{"toolchain", "go-modules", "go-gofmt", "go-vet", "go-test", "go-build", "guard-build", "docs-check", "hygiene", "scrub"}
	if !reflect.DeepEqual(steps, want) {
		t.Fatalf("plan %v", steps)
	}
	b, err := os.ReadFile(filepath.Join(f.root, "ci/remote_gate_driver.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "step ") {
			ran = append(ran, strings.Fields(line)[1])
		}
	}
	header, err := os.ReadFile(filepath.Join(f.root, "ci/remote_gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range steps {
		if !strings.Contains(strings.SplitN(string(header), "set -euo pipefail", 2)[0], "#   "+step+" ") {
			t.Fatalf("step %s missing from documented map", step)
		}
	}
	if !reflect.DeepEqual(steps, ran) {
		t.Fatalf("advertised %v executed %v", steps, ran)
	}
	f.noSSH()
}
func TestJobCapFollowsMemoryAndCPU(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.home, "meminfo")
	for _, v := range []struct{ cores, shards, avail, total, want int }{{8, 8, 11000, 11897, 4}, {8, 8, 5000, 11897, 2}, {8, 8, 60000, 64000, 8}, {8, 3, 60000, 64000, 3}, {8, 8, 900, 11897, 1}} {
		f.write(p, fmt.Sprintf("MemTotal: %d kB\nMemFree: 1 kB\nMemAvailable: %d kB\n", v.total*1024, v.avail*1024), 0600)
		out, rc := f.command("bash", filepath.Join(f.root, "ci/remote_gate_driver.sh"), "--jobs", fmt.Sprint(v.cores), fmt.Sprint(v.shards), p)
		if rc != 0 || strings.TrimSpace(out) != fmt.Sprint(v.want) {
			t.Fatalf("%+v: %d %s", v, rc, out)
		}
	}
	f.write(p, "MemTotal: 1 kB\n", 0600)
	out, rc := f.command("bash", filepath.Join(f.root, "ci/remote_gate_driver.sh"), "--jobs", "8", "8", p)
	if rc != 2 || !strings.Contains(out, "MemAvailable") {
		t.Fatalf("missing memory: %d %s", rc, out)
	}
	f.noSSH()
}
