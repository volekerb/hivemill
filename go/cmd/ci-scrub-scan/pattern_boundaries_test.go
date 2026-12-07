package main

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScrubEmailExemptionBoundaries(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	cases := []struct {
		userPart, domain string
		code             int
	}{
		{"12345+fixture", "users.noreply.github.com", 0}, {"fixture", "users.noreply.github.com", 0},
		{"someone", "github.com.evil.test", 1}, {"x", "noreply.github.com.attacker.test", 1}, {"fixture", "users.noreply.github.com.evil.test", 1},
		{"user", "1000.service", 0}, {"getty", "tty1.service", 0}, {"systemd-fsck", "dev-sda1.service", 0}, {"foo", "bar.socket", 0}, {"x", "y.timer", 0},
		{"alice", "corp.io", 1}, {"bob", "mail.example.net", 1}, {"a", "b.c.service", 1},
	}
	for _, c := range cases {
		t.Run(c.userPart+"_"+c.domain, func(t *testing.T) {
			repo, allow, e := treeFixture(t, map[string]string{"a.txt": "mail " + c.userPart + "@" + c.domain + "\n"})
			r := run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
			if r.code != c.code || (c.code == 1 && !strings.Contains(r.stdout, "email a.txt:1")) {
				t.Fatalf("result: %+v", r)
			}
		})
	}
	repo, allow, e := treeFixture(t, map[string]string{"a.txt": "clean\n"})
	identity := append(e, "GIT_AUTHOR_EMAIL=12345+fixture"+"@"+"users.noreply.github.com", "GIT_COMMITTER_EMAIL=fixture"+"@"+"users.noreply.github.com")
	git(t, repo, identity, "commit", "--amend", "--reset-author", "--no-edit", "-q")
	r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
	if r.code != 0 {
		t.Fatalf("noreply identities: %+v", r)
	}
}

func TestScrubHighEntropyContextBoundaries(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	token := "Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uv" + strings.Repeat("WxYz", 3)
	slash := "Ab1Cd2Ef3Gh4Ij5Kl6Mn7/Op8Qr9St0Uv" + strings.Repeat("WxYz", 3)
	cases := []struct {
		name, body string
		hits       int
	}{
		{"near keyword", "the token is " + token + " ok", 1},
		{"no keyword", "the id is " + token, 0},
		{"beyond lookback", "token " + strings.Repeat("x", 150) + " " + token, 0},
		{"within lookback", "token " + strings.Repeat("x", 40) + " " + token, 1},
		{"no digit", "token " + strings.Repeat("Abc", 15), 0},
		{"short", "token " + token[:39], 0},
		{"placeholder", "token example1" + token, 0},
		{"hex digest", "secret " + strings.Repeat("0123456789abcdef", 4), 0},
		{"slash equals", "token=" + slash, 1},
		{"slash colon", "api_key: " + slash, 1},
		{"slash quoted", "secret = \"" + slash + "\"", 1},
		{"slash space", "token " + slash, 0},
		{"slash prose", "token is " + slash, 0},
		{"slash indirect", "see token=1 and " + slash, 0},
		{"slash path", "token at /srv/" + slash, 0},
	}
	dir := realTempDir(t)
	allow := filepath.Join(dir, "allow")
	path := filepath.Join(dir, "a.txt")
	e := env(t)
	write(t, allow, "")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			write(t, path, c.body+"\n")
			r := run(t, dir, e, "", bin, "--path", path, "--allowlist", allow)
			hits := 0
			for _, ln := range strings.Split(r.stdout, "\n") {
				if strings.HasPrefix(ln, "high-entropy-id ") {
					hits++
				}
			}
			if (r.code != 0 && r.code != 1) || hits != c.hits || (c.hits > 0 && strings.Contains(r.stdout, c.body)) {
				t.Fatalf("result: %+v", r)
			}
			if c.name == "near keyword" && strings.Contains(r.stdout, token) {
				t.Fatal("token was not masked")
			}
		})
	}
}

func TestScrubPatternBoundedInputs(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	dir := realTempDir(t)
	allow := filepath.Join(dir, "allow")
	path := filepath.Join(dir, "long.txt")
	e := env(t)
	write(t, allow, "")
	cases := []struct {
		name, body string
		limit      time.Duration
		minBytes   int
	}{
		{"email local part without at", strings.Repeat("A1b2._%+-", 8889), 500 * time.Millisecond, 80000},
		{"short slash tokens", "token " + strings.Repeat("Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Q/r9StUvW ", 12000), time.Second, 400000},
		{"long slash tokens", "token " + strings.Repeat("Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Q/r9StUvWxYz0Zz1Zz2Zz3 ", 9000), time.Second, 400000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if len(c.body) < c.minBytes {
				t.Fatal("fixture too small")
			}
			write(t, path, c.body+"\n")
			// Bound scanner work, not time waiting for a CPU on a busy CI host.
			// Keep the original CPU budget and independently bound hangs or I/O waits.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "--path", path, "--allowlist", allow)
			cmd.Dir, cmd.Env = dir, e
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			start := time.Now()
			err := cmd.Run()
			if err != nil {
				t.Fatalf("scan failed: %v (deadline: %v): %s %s", err, ctx.Err(), stdout.String(), stderr.String())
			}
			cpu := cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
			t.Logf("scanner CPU %s, wall %s, CPU limit %s", cpu, time.Since(start), c.limit)
			if !strings.Contains(stdout.String(), "0 hits") || cpu >= c.limit {
				t.Fatalf("scan used %s CPU (limit %s): %s %s", cpu, c.limit, stdout.String(), stderr.String())
			}
		})
	}
}
