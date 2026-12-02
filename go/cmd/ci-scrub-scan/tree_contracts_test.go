package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func treeFixture(t *testing.T, files map[string]string) (string, string, []string) {
	t.Helper()
	dir := realTempDir(t)
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0755); err != nil {
		t.Fatal(err)
	}
	e := env(t)
	git(t, repo, e, "init", "-q", "-b", "main")
	for name, text := range files {
		write(t, filepath.Join(repo, name), text)
	}
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "--allow-empty", "-m", "fixture")
	allow := filepath.Join(dir, "allowlist")
	write(t, allow, "")
	return repo, allow, e
}

func TestScrubTreePatternCountsAndMasking(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	patterns := map[string]string{
		"home-path":         "/ho" + "me/alice/work",
		"rfc1918":           strings.Join([]string{"192", "168", "0", "7"}, "."),
		"email":             "alice" + "@" + "corp.test",
		"github-token":      "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 3) + "A1b2C3",
		"github-pat":        "github" + "_pat_" + "A1b2C3d4E5F6g7H8i9J0k1",
		"anthropic-key":     "sk" + "-ant-" + "api03-A1b2C3d4E5F6g7H8i9J0",
		"aws-access-key-id": "AK" + "IA" + "ABCDEFGHIJKLMNOP",
		"private-key":       "-----" + "BEGIN RSA " + "PRIVATE " + "KEY-----",
	}
	files := map[string]string{}
	for pid, text := range patterns {
		files[pid+".txt"] = text + "\n"
	}
	repo, allow, e := treeFixture(t, files)
	r := run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
	if r.code != 1 || !strings.Contains(r.stdout, "8 hits") {
		t.Fatalf("unexpected result: %+v", r)
	}
	for pid, secret := range patterns {
		count := 0
		for _, line := range strings.Split(r.stdout, "\n") {
			if strings.HasPrefix(line, pid+" ") {
				count++
			}
		}
		if count != 1 || !strings.Contains(r.stdout, "  "+pid+": 1") || strings.Contains(r.stdout+r.err, secret) {
			t.Fatalf("count or masking failed for %s", pid)
		}
	}
	if !strings.Contains(r.stdout, "home-path home-path.txt:1 /hom***") {
		t.Fatal("missing masked path location", r.stdout)
	}
}

func TestScrubTreeSelectionAndBoundedInput(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	clean := "/ho" + "me/user/x\nhost " + strings.Join([]string{"8", "8", "8", "8"}, ".") + "\nversion 10.0.0\nuser" + "@" + "example.com\n"
	secret := strings.Join([]string{"192", "168", "1", "2"}, ".")
	cases := []struct {
		name, body, path, marker string
		code                     int
	}{
		{"clean", clean, "a.txt", "0 hits", 0},
		{"short tokens", "gh" + "p_abc123 sk" + "-ant-api03-short AK" + "IATOOSHORT\n", "a.txt", "0 hits", 0},
		{"uppercase env", "A=1\n", "cfg/.ENV", "env-file", 1},
		{"untracked", clean, "a.txt", "0 hits", 0},
		{"cwd", secret, "a.txt", "rfc1918", 1},
		{"large", strings.Repeat("Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uvw ", 6000), "a.txt", "0 hits", 0},
	}
	for _, parts := range [][]string{{"192", "168", "001", "010"}, {"10", "000", "000", "001"}, {"172", "16", "000", "001"}, {"172", "016", "000", "001"}, {"100", "064", "000", "001"}} {
		marker := "rfc1918"
		if parts[0] == "100" {
			marker = "cgnat"
		}
		cases = append(cases, struct {
			name, body, path, marker string
			code                     int
		}{strings.Join(parts, "-"), strings.Join(parts, "."), "a.txt", marker, 1})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, allow, e := treeFixture(t, map[string]string{c.path: c.body})
			if c.name == "untracked" {
				write(t, filepath.Join(repo, "untracked.txt"), secret)
			}
			args := []string{bin, "--tree"}
			if c.name != "cwd" {
				args = append(args, repo)
			}
			args = append(args, "--allowlist", allow)
			started := time.Now()
			r := run(t, repo, e, "", args...)
			if r.code != c.code || !strings.Contains(r.stdout, c.marker) {
				t.Fatalf("result=%+v", r)
			}
			if c.name == "large" && (len(c.body) < 200000 || time.Since(started) > 2*time.Second) {
				t.Fatal("large input exceeded bounded scan time")
			}
		})
	}
	dir := realTempDir(t)
	allow := filepath.Join(dir, "allow")
	write(t, allow, "")
	if r := run(t, dir, env(t), "", bin, "--tree", dir, "--allowlist", allow); r.code != 2 || !strings.Contains(r.err, "git repository") {
		t.Fatalf("non-repository accepted: %+v", r)
	}
}

func TestScrubOwnerTermSourcesAndMasking(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	for _, mode := range []string{"environment", "flag", "unicode", "path", "none", "missing"} {
		t.Run(mode, func(t *testing.T) {
			term, body := "zorblax", "hello ZorBlax here\n"
			if mode == "unicode" {
				term, body = "qsynthos", "x q\u017fyntho\u017f\n"
			}
			files := map[string]string{"a.txt": body}
			if mode == "path" {
				files[term+"-notes.txt"] = "x\n"
			}
			repo, allow, e := treeFixture(t, files)
			terms := filepath.Join(filepath.Dir(repo), "terms")
			if mode != "missing" {
				write(t, terms, term+"\n")
			}
			args := []string{bin, "--tree", repo, "--allowlist", allow}
			switch mode {
			case "none":
			case "flag", "missing":
				args = append(args, "--terms-file", terms)
			default:
				e = append(e, "SCRUB_TERMS_FILE="+terms)
			}
			r := run(t, repo, e, "", args...)
			want := 1
			if mode == "none" {
				want = 0
			}
			if mode == "missing" {
				want = 2
			}
			if r.code != want {
				t.Fatalf("result=%+v", r)
			}
			if mode == "none" {
				if !strings.Contains(r.err, "no owner terms loaded") {
					t.Fatal("missing generic-only warning")
				}
				return
			}
			if mode == "missing" {
				return
			}
			if !strings.Contains(r.stdout, "owner-term a.txt:1") || !strings.Contains(r.err, "1 owner term(s) loaded") {
				t.Fatalf("missing term result: %+v", r)
			}
			if strings.Contains(strings.ToLower(r.stdout+r.err), term) || strings.Contains(r.stdout+r.err, "\u017f") {
				t.Fatal("owner term leaked")
			}
		})
	}
}
