package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubAllowlistScopeAndDiagnostics(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	ip := strings.Join([]string{"192", "168", "0", "7"}, ".")
	email := "alice" + "@" + "corp.test"
	token := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 3) + "A1b2C3"
	cases := []struct {
		name, body, entries, mode string
		code                      int
		out, absent, warning      string
	}{
		{"path scope", ip, "ok.txt:rfc1918:192 # reviewed", "other", 1, "rfc1918 other.txt:1", "rfc1918 ok.txt", ""},
		{"regex scope", ip, "ok.txt:nomatch # reviewed", "", 1, "rfc1918 ok.txt:1", "", "deprecated"},
		{"history ignores exceptions", ip, "ok.txt:rfc1918:192 # reviewed", "history", 1, "rfc1918", "", ""},
		{"absolute path", ip, "", "path", 0, "1 allowlisted", "", ""},
		{"reason required", "clean", "ok.txt:email:alice", "", 2, "", "", "reason"},
		{"legacy warning", ip, "ok.txt:192 # reviewed", "", 0, "1 allowlisted", "", "deprecated"},
		{"unused warning", ip, "ok.txt:rfc1918:192 # reviewed\ngone.txt:email:nobody # stale", "unused", 0, "1 allowlisted", "", "unused allowlist entry gone.txt:email:nobody"},
		{"used modern entry", ip, "ok.txt:rfc1918:192 # reviewed", "modern", 0, "1 allowlisted", "", ""},
		{"pattern scope", email + " /ho" + "me/alice/work", "ok.txt:email:alice # reviewed", "", 1, "home-path ok.txt:1", "email ok.txt", ""},
		{"wrong pattern", email, "ok.txt:rfc1918:alice # reviewed", "", 1, "email ok.txt:1", "", ""},
		{"legacy cannot hide token", email + " " + token, "ok.txt:alice # reviewed", "", 1, "github-token ok.txt:1", "", ""},
		{"email cannot hide token", email + " " + token, "ok.txt:email:alice # reviewed", "", 1, "github-token ok.txt:1", "", ""},
		{"exact token pattern", "t=" + token, "ok.txt:github-token:t= # dummy fixture", "", 0, "1 allowlisted", "", ""},
		{"wrong token pattern", "t=" + token, "ok.txt:github-pat:t= # wrong id", "", 1, "github-token ok.txt:1", "", ""},
		{"owner never suppressed", email + " ZorBlax", "ok.txt:alice # legacy\nok.txt:email:alice # modern", "owner", 1, "owner-term ok.txt:1", "", ""},
		{"owner exception refused", "clean", "ok.txt:owner-term:x # forbidden", "", 2, "", "", "never be allowlisted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"ok.txt": c.body + "\n"}
			if c.mode == "other" {
				files["other.txt"] = ip + "\n"
			}
			repo, allow, e := treeFixture(t, files)
			entries := c.entries
			args := []string{bin, "--tree", repo, "--allowlist", allow}
			if c.mode == "history" {
				args[1] = "--history"
			}
			if c.mode == "path" {
				path := filepath.Join(repo, "ok.txt")
				args[1], args[2] = "--path", path
				entries = path + ":rfc1918:192 # reviewed"
			}
			if c.mode == "owner" {
				terms := filepath.Join(filepath.Dir(repo), "terms")
				write(t, terms, "zorblax\n")
				args = append(args, "--terms-file", terms)
			}
			write(t, allow, entries+"\n")
			r := run(t, repo, e, "", args...)
			if r.code != c.code || !strings.Contains(r.stdout, c.out) || !strings.Contains(r.err, c.warning) || (c.absent != "" && strings.Contains(r.stdout, c.absent)) {
				t.Fatalf("unexpected result: %+v", r)
			}
			if c.mode == "modern" && (strings.Contains(r.err, "deprecated") || strings.Contains(r.err, "unused")) {
				t.Fatalf("used modern entry warned: %s", r.err)
			}
			if c.mode == "unused" && (strings.Count(r.err, "unused allowlist entry") != 1 || strings.Contains(r.err, "ok.txt")) {
				t.Fatalf("wrong unused warnings: %s", r.err)
			}
			if (c.mode == "other" || c.name == "pattern scope") && !strings.Contains(r.stdout, "1 hits not allowlisted, 1 allowlisted") {
				t.Fatalf("wrong counts: %s", r.stdout)
			}
		})
	}
}
