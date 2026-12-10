package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"factory/go/internal/hm"
)

// freshWarnings is every line `hivemill health` may print on a home that has just been initialised. It exits 1 there:
// the daemon has not made a pass yet and the dashboard is not running.
var freshWarnings = []*regexp.Regexp{
	// no pass yet (the installer reads this line, see internal/install)
	regexp.MustCompile(`^last good pass 0s ago; drain false$`),
	// the boss session is on by default and nothing has opened it
	regexp.MustCompile(`^boss: on, not opened: hc cannot list terminals here`),
	// nothing serves the dashboard until the service or `hivemill obs` runs
	regexp.MustCompile(`^problem: hivemill obs does not answer on `),
	// the machine's temp use, always reported; the warning and its rows only on a machine with a full temp filesystem
	regexp.MustCompile(`^temp used on `),
	regexp.MustCompile(`^hivemill-tmp: temp filesystem above `),
	regexp.MustCompile(`^  temp used on `),
	// this runner's build against origin/main, always reported (a test binary is a dev build)
	regexp.MustCompile(`^build: runner `),
}

// G-076 SC4: a person with an empty home gets from `init` to a startable task and a dashboard that answers.
// docs/releases/v0.6.0-readiness.md gives the same steps by hand.
func TestFreshInstallReadiness(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// run from a git hook or `rebase -x`, these would point the temp repo's git calls at the real one
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE"} {
		t.Setenv(k, "") // restores the value after the test
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_ALLOW_PROTOCOL", "none") // git reaches no remote either
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_AGENT", "")
	t.Setenv("CLAUDECODE", "")

	// no real agent, ssh or GitHub: every such program is a stub that records its call and fails
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	for _, name := range []string{"hc", "herdr", "ssh", "gh", "claude", "codex", "systemctl", "launchctl"} {
		stub := "#!/bin/sh\necho " + name + " \"$*\" >>'" + calls + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	c := cli{t}
	c.ok("init", "--home", home, "--no-service")

	// a port nothing listens on, so the machine's own dashboard cannot answer for this home
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	c.ok("config", "obs_port", strconv.Itoa(port))

	rc, out, errs := c.run("", "health")
	if rc != 1 || errs != "" { // no daemon pass yet: exit 0 here would mean the dead-man check is broken
		t.Fatalf("health: exit %d: %s%s", rc, out, errs)
	}
lines:
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		for _, w := range freshWarnings {
			if w.MatchString(line) {
				continue lines
			}
		}
		t.Errorf("health: a warning a fresh home should not show: %q", line)
	}
	for _, want := range []string{"\nboss: ", "\nproblem: hivemill obs does not answer on "} {
		if !strings.Contains(out, want) {
			t.Errorf("health: no %q line in %q", strings.TrimSpace(want), out)
		}
	}

	gitT(t, repo, nil, "init", "-q", "-b", "main")
	gitT(t, repo, nil, "commit", "-q", "--allow-empty", "-m", "start")
	gitT(t, repo, nil, "remote", "add", "origin", "https://github.com/example-owner/example-repo.git")
	c.ok("project", "add", "demo", "--repo", "example-owner/example-repo", "--path", repo, "--gate", "true")
	c.ok("config", "projects", "demo")

	if out := c.ok("goal", "new", "--project", "demo", "--title", "first goal"); !strings.HasPrefix(out, "G-001 active in demo") {
		t.Fatalf("goal new: %q", out)
	}
	if out := c.ok("task", "add", "--goal", "G-001", "--title", "first task", "--spec", "add a readme",
		"--acceptance", "1. the check passes - cmd:true => exit 0"); !strings.Contains(out, "T-0001") {
		t.Fatalf("task add: %q", out)
	}
	c.ok("task", "lint", "T-0001")
	if out := c.ok("task", "list", "--startable"); out != "T-0001 G-001 first task\n" {
		t.Fatalf("task list --startable: %q", out)
	}

	r, err := hm.NewRunner(hm.LoadEnv(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Store.Close()
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	get := func(path string) []byte {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %s %v: %s", path, res.Status, err, body)
		}
		return body
	}
	if page := get("/"); !strings.Contains(strings.ToLower(string(page)), "<!doctype html>") {
		t.Errorf("GET /: not a page: %.200s", page)
	}
	var sum hm.Summary
	if err := json.Unmarshal(get("/api/obs/v1/summary"), &sum); err != nil || sum.API != hm.ObsAPI {
		t.Errorf("summary: api %v, %v", sum.API, err)
	}

	// hc may only list terminals (for the boss); nothing may reach another machine, GitHub or an agent
	b, err := os.ReadFile(calls)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, call := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if call != "" && call != "hc ls --json" {
			t.Errorf("a fresh install ran %q", call)
		}
	}
}
