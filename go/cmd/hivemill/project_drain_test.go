package main

import (
	"strings"
	"testing"
)

func TestProjectDrainCLI(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	if out := c.ok("drain", "--project", "www"); !strings.Contains(out, "drain false") || !strings.Contains(out, "drained projects: www") {
		t.Fatal(out)
	}
	for _, args := range [][]string{{"drain", "--project"}, {"resume", "--project"}, {"drain", "typo"}, {"resume", "extra"}, {"drain", "--status", "extra"}} {
		if code, _, _ := c.run("", args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if out := c.ok("resume"); !strings.Contains(out, "still drained: www") {
		t.Fatal(out)
	}
	c.ok("drain")
	c.ok("resume", "--project", "www")
	if out := c.ok("drain", "--status"); !strings.Contains(out, "drain true") || strings.Contains(out, "drained projects:") {
		t.Fatal(out)
	}
	if code, _, _ := c.run("", "drain", "--project", "missing"); code != 3 {
		t.Fatalf("unknown project: %d", code)
	}
}
