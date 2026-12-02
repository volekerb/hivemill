package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHistoryPolicyFileExemption(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	val := "Zx9" + "Qw8Er7Ty6Ui5Op4"
	tail := ":generic-" + "secret:" + strings.Repeat("ab", 32) + "  # fine"
	policy := "ci/scrub_history_allowlist.txt"
	cases := []struct {
		name, path, body string
		code             int
	}{
		{"entry", policy, "tests/test_x.py" + tail, 0},
		{"hyphenated entry", policy, "tests/test_x-1.py" + tail, 0},
		{"ordinary file", "notes.txt", "tests/test_x.py" + tail, 1},
		{"reason", policy, "tests/test_x.py:generic-" + "secret:" + strings.Repeat("ab", 32) + "  # API_" + "KEY=" + val, 1},
		{"loose line", policy, "API_" + "KEY=" + val, 1},
		{"password prefix", policy, "pass" + "word:" + val + tail, 1},
		{"key prefix", policy, "API_" + "KEY=" + val + tail, 1},
		{"token prefix", policy, "tok" + "en=" + val + tail, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, allow, e := treeFixture(t, map[string]string{c.path: c.body + "\n"})
			r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
			if r.code != c.code || strings.Contains(r.stdout+r.err, val) {
				t.Fatalf("result: %+v", r)
			}
			if c.name == "ordinary file" && !strings.Contains(r.stdout, "generic-secret") {
				t.Fatal(r.stdout)
			}
		})
	}
}

func TestHistoryPlainOutputAndMaskedPaths(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	token := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 3) + "A1b2C3"
	repo, allow, e := treeFixture(t, map[string]string{"s.txt": token + "\n"})
	sha := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
	r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
	want := fmt.Sprintf("github-token %s:s.txt ghp_***\n  github-token: 1\n1 hits\n", sha)
	if r.code != 1 || r.stdout != want {
		t.Fatalf("plain output: %+v", r)
	}
	email := "alice" + "@" + "corp.test"
	repo, allow, e = treeFixture(t, map[string]string{email + "/f.txt": "clean\n", "g-" + email + ".txt": "clean\n", "zorblax-dir/ok.txt": "clean\n", "zorblax.txt": "clean\n"})
	terms := filepath.Join(filepath.Dir(repo), "terms")
	write(t, terms, "zorblax\n")
	r = run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow, "--terms-file", terms)
	if r.code != 1 || strings.Count(r.stdout, "(path name)") != 4 || strings.Contains(r.stdout, email) || strings.Contains(strings.ToLower(r.stdout), "zorblax") {
		t.Fatalf("path masking: %+v", r)
	}
}

func TestHistoryOddPathAttribution(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	line := "host " + strings.Join([]string{"192", "168", "9", "9"}, ".")
	names := []string{"x b/y.txt", "tab\tname.txt", "q\"uote.txt", "back\\slash.txt"}
	// Linux permits arbitrary non-NUL filename bytes. macOS rejects these names;
	// keep the portable cases there and require the extra case in Linux validation.
	if runtime.GOOS == "linux" {
		names = append(names, "\xff\xfe.txt")
	}
	files := map[string]string{"nl\nname.txt": line + "\n"}
	entries := ""
	for _, name := range names {
		files[name] = line + "\n"
		entries += historyEntry(name, "rfc1918", line)
	}
	repo, allow, e := treeFixture(t, files)
	r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
	if r.code != 1 || !strings.Contains(r.stdout, ":x b/y.txt ") || !strings.Contains(r.stdout, ":nl\\x0aname.txt ") || strings.Count(r.stdout, "\n") != len(files)+2 {
		t.Fatalf("path attribution: %+v", r)
	}
	hist := filepath.Join(filepath.Dir(repo), "history.allow")
	write(t, hist, entries)
	r = run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow, "--history-allowlist", hist)
	if r.code != 1 || strings.Count(r.stdout, "rfc1918 ") != 1 || !strings.Contains(r.stdout, "nl\\x0aname.txt") || !strings.Contains(r.stdout, fmt.Sprintf("%d allowlisted", len(names))) {
		t.Fatalf("path exceptions: %+v", r)
	}
}
