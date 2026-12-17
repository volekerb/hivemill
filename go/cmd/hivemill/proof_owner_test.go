package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual command, with the same parser and filing gates as a user.
func TestRunnerProofFilingCLI(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	c.ok("config", "proof_dryrun_timeout_s", "0")
	bin := selfIsTheTestBinary(t)
	add := func(acc string) (int, string) {
		t.Helper()
		cmd := exec.Command(bin, "task", "add", "--goal", "G-001", "--title", "proof check", "--spec", "s", "--acceptance", "1. verify - "+acc)
		cmd.Env = hookEnv(home, "HOME="+filepath.Dir(home))
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		if x, ok := err.(*exec.ExitError); ok {
			return x.ExitCode(), string(out)
		}
		t.Fatal(err)
		return -1, ""
	}
	const command = "cd go && go test -count=1 -v ./internal/hm -run '^Test(One|Two)$'"
	for _, bad := range []string{
		"cmd: " + command + " => exit 0",
		"cmd: [runner] echo hello => exit 0",
		"cmd: [runner] " + command + "; true => exit 0",
		"cmd: [runner] " + command + " => exit 1",
		"cmd: [runner] " + strings.Replace(command, "internal/hm", "../escape", 1) + " => exit 0",
		"test: [runner] " + command,
		"cmd: [other] " + command + " => exit 0",
	} {
		if code, out := add(bad); code != 3 {
			t.Errorf("%q: code %d, %s", bad, code, out)
		}
	}
	if out := c.ok("task", "list"); out != "" {
		t.Fatalf("invalid proof filed: %s", out)
	}
	if code, out := add("cmd: [runner] " + command + " => exit 0"); code != 0 || !strings.Contains(out, "[runner]") {
		t.Fatalf("valid runner proof: %d %s", code, out)
	}
	if out := c.ok("task", "lint", "T-0001"); !strings.Contains(out, "[runner]") {
		t.Fatalf("missing proof owner: %s", out)
	}
}
