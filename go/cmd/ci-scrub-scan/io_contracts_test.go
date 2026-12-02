package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScrubHistoryDrainsGitStderr(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	dir := realTempDir(t)
	fake := filepath.Join(dir, "bin", "git")
	write(t, fake, "#!/bin/sh\nhead -c 300000 /dev/zero | tr '\\0' 'e' >&2\nexit 3\n")
	if err := os.Chmod(fake, 0755); err != nil {
		t.Fatal(err)
	}
	allow := filepath.Join(dir, "allow")
	write(t, allow, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--history", dir, "--allowlist", allow)
	cmd.Dir = dir
	cmd.Env = env(t, "PATH="+filepath.Dir(fake)+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.WaitDelay = time.Second
	var out, errout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errout
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("scanner did not drain Git stderr: %v", ctx.Err())
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 2 || !strings.Contains(errout.String(), "git log failed") {
		t.Fatalf("unexpected result: err=%v stdout=%q stderr bytes=%d", err, out.String(), errout.Len())
	}
}

func TestScrubPathFilesAndBinaryNote(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	dir := realTempDir(t)
	allow := filepath.Join(dir, "allow")
	write(t, allow, "")
	bad, good, binary := filepath.Join(dir, "bad.html"), filepath.Join(dir, "good.html"), filepath.Join(dir, "x.bin")
	write(t, bad, "<p>alice"+"@"+"corp.test</p>\n")
	write(t, good, "<p>clean</p>\n")
	write(t, binary, "\x00\x01\x02"+strings.Join([]string{"192", "168", "1", "1"}, "."))
	for _, c := range []struct {
		name  string
		paths []string
		code  int
	}{{"hit", []string{bad}, 1}, {"clean", []string{good}, 0}, {"mixed", []string{good, bad}, 1}, {"missing", []string{filepath.Join(dir, "missing.sql")}, 2}, {"binary", []string{binary}, 0}} {
		t.Run(c.name, func(t *testing.T) {
			args := append([]string{bin, "--allowlist", allow, "--path"}, c.paths...)
			r := run(t, dir, env(t), "", args...)
			if r.code != c.code || (c.code == 1 && !strings.Contains(r.stdout, "email "+bad+":1")) || (c.name == "binary" && !strings.Contains(r.err, "skipped 1 binary")) {
				t.Fatalf("result: %+v", r)
			}
		})
	}
}
