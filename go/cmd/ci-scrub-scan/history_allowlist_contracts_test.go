package main

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func historyEntry(path, pid, line string) string {
	return fmt.Sprintf("%s:%s:%x  # reviewed\n", path, pid, sha256.Sum256([]byte(line)))
}

func TestHistoryAllowlistExactContentAndScope(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	ip := strings.Join([]string{"192", "168", "9", "9"}, ".")
	for _, mode := range []string{"exact", "changed", "copy", "pattern", "owner", "metadata", "removed", "unused"} {
		t.Run(mode, func(t *testing.T) {
			line, path := "host "+ip, "net.txt"
			if mode == "pattern" {
				line = "alice" + "@" + "corp.test " + ip
			}
			if mode == "owner" {
				line += " zorblax"
			}
			if mode == "metadata" {
				path = line
			}
			files := map[string]string{path: line + "\n"}
			if mode == "copy" {
				files["copy.txt"] = line + "\n"
			}
			if mode == "unused" {
				files = map[string]string{"a.txt": "clean\n"}
			}
			repo, allow, e := treeFixture(t, files)
			if mode == "changed" || mode == "removed" {
				text := line + " \n"
				if mode == "removed" {
					text = "clean\n"
				}
				write(t, filepath.Join(repo, path), text)
				git(t, repo, e, "add", "-A")
				git(t, repo, e, "commit", "-q", "-m", "edit")
			}
			if mode == "metadata" {
				git(t, repo, append(e, "GIT_AUTHOR_NAME="+line), "commit", "--amend", "--reset-author", "-q", "-m", line)
			}
			hist := filepath.Join(filepath.Dir(repo), "history.allow")
			pid := "rfc1918"
			if mode == "pattern" {
				pid = "email"
			}
			write(t, hist, historyEntry(path, pid, line))
			args := []string{bin, "--history", repo, "--allowlist", allow, "--history-allowlist", hist}
			if mode == "owner" {
				terms := filepath.Join(filepath.Dir(repo), "terms")
				write(t, terms, "zorblax\n")
				args = append(args, "--terms-file", terms)
			}
			r := run(t, repo, e, "", args...)
			want := 1
			if mode == "exact" || mode == "removed" || mode == "unused" {
				want = 0
			}
			if r.code != want || strings.Contains(r.stdout+r.err, ip) || strings.Contains(strings.ToLower(r.stdout), "zorblax") {
				t.Fatalf("result: %+v", r)
			}
			switch mode {
			case "exact":
				if !strings.Contains(r.stdout, "1 allowlisted") {
					t.Fatal(r.stdout)
				}
			case "removed":
				if !strings.Contains(r.stdout, "2 allowlisted") {
					t.Fatal(r.stdout)
				}
			case "copy":
				if !strings.Contains(r.stdout, ":copy.txt ") || strings.Contains(r.stdout, ":net.txt ") {
					t.Fatal(r.stdout)
				}
			case "pattern":
				if !strings.Contains(r.stdout, "rfc1918 ") || strings.Contains(r.stdout, "email ") {
					t.Fatal(r.stdout)
				}
			case "owner":
				if !strings.Contains(r.stdout, "owner-term ") || strings.Contains(r.stdout, "rfc1918 ") {
					t.Fatal(r.stdout)
				}
			case "metadata":
				for _, where := range []string{":message", ":author", "(path name)"} {
					if !strings.Contains(r.stdout, where) {
						t.Fatal(r.stdout)
					}
				}
				if strings.Count(r.stdout, "rfc1918 ") != 3 {
					t.Fatal(r.stdout)
				}
			case "unused":
				if !strings.Contains(r.err, "unused history allowlist entry net.txt:rfc1918") {
					t.Fatal(r.err)
				}
			}
		})
	}
}

func TestHistoryAllowlistMalformedEntries(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	repo, allow, e := treeFixture(t, map[string]string{"a.txt": "clean\n"})
	hist := filepath.Join(filepath.Dir(repo), "history.allow")
	digest := strings.Repeat("ab", 32)
	good := "net.txt:rfc1918:" + digest + "  # reviewed\n"
	cases := []struct{ name, entry, diagnostic string }{
		{"reason absent", "net.txt:rfc1918:" + digest, "reason"},
		{"short digest", "net.txt:rfc1918:" + digest[:63] + "  # r", "64-character"},
		{"uppercase digest", "net.txt:rfc1918:" + strings.ToUpper(digest) + "  # r", "64-character"},
		{"unknown pattern", "net.txt:nope:" + digest + "  # r", "unknown pattern"},
		{"empty reason", "net.txt:rfc1918:" + digest + "  #", "reason"},
		{"duplicate", good + good, "duplicate"},
		{"owner forbidden", "net.txt:owner-term:" + digest + "  # r", "never be allowlisted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			write(t, hist, c.entry)
			r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow, "--history-allowlist", hist)
			if r.code != 2 || !strings.Contains(r.err, c.diagnostic) {
				t.Fatalf("result: %+v", r)
			}
		})
	}
}

func TestHistoryAllowlistRawBytesAndHashFlag(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	line := "host " + strings.Join([]string{"192", "168", "9", "9"}, ".")
	lines := []string{line + " \xff\xfe", line + "\r", "a\x0b" + line + "\x0cb"}
	repo, allow, e := treeFixture(t, map[string]string{"raw.txt": strings.Join(lines, "\n") + "\n"})
	base := []string{bin, "--history", repo, "--allowlist", allow}
	plain := run(t, repo, e, "", base...)
	if plain.code != 1 || strings.Contains(plain.stdout, "sha256=") {
		t.Fatalf("plain: %+v", plain)
	}
	r := run(t, repo, e, "", append(base, "--show-line-hash")...)
	if r.code != 1 || strings.Count(r.stdout, "sha256=") != 3 || strings.Contains(r.stdout, line) {
		t.Fatalf("hash output: %+v", r)
	}
	hist := filepath.Join(filepath.Dir(repo), "history.allow")
	entries := ""
	for _, ln := range lines {
		if !strings.Contains(r.stdout, fmt.Sprintf("sha256=%x", sha256.Sum256([]byte(ln)))) {
			t.Fatal("wrong raw-byte hash", r.stdout)
		}
		entries += historyEntry("raw.txt", "rfc1918", ln)
	}
	write(t, hist, entries)
	r = run(t, repo, e, "", append(base, "--history-allowlist", hist)...)
	if r.code != 0 || !strings.Contains(r.stdout, "3 allowlisted") || strings.Contains(r.stdout, "sha256=") {
		t.Fatalf("exact raw exceptions: %+v", r)
	}
	write(t, hist, historyEntry("raw.txt", "rfc1918", lines[0])+historyEntry("raw.txt", "rfc1918", strings.TrimSuffix(lines[1], "\r"))+historyEntry("raw.txt", "rfc1918", lines[2]))
	r = run(t, repo, e, "", append(base, "--history-allowlist", hist)...)
	if r.code != 1 || !strings.Contains(r.stdout, "1 hits not allowlisted, 2 allowlisted") {
		t.Fatalf("CR must be significant: %+v", r)
	}
	r = run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow, "--show-line-hash")
	if r.code != 2 {
		t.Fatalf("tree hash flag: %+v", r)
	}
}
