package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubHistorySurfaces(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	ip := strings.Join([]string{"192", "168", "4", "4"}, ".")
	token := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 3) + "A1b2C3"
	for _, mode := range []string{"deleted", "author email", "author owner", "message", "removed dashes", "clean"} {
		t.Run(mode, func(t *testing.T) {
			body := "clean\n"
			if mode == "deleted" {
				body = token + "\n"
			}
			if mode == "removed dashes" {
				body = "-- host " + ip + "\n"
			}
			repo, allow, e := treeFixture(t, map[string]string{"a.txt": body})
			args := []string{bin, "--history", repo, "--allowlist", allow}
			pid, location, secret := "", "", ""
			switch mode {
			case "author email":
				secret = "alice" + "@" + "corp.test"
				git(t, repo, append(e, "GIT_AUTHOR_EMAIL="+secret), "commit", "--amend", "--reset-author", "--no-edit", "-q")
				pid, location = "email", "author"
			case "author owner":
				secret = "Zorblax"
				git(t, repo, append(e, "GIT_AUTHOR_NAME="+secret), "commit", "--amend", "--reset-author", "--no-edit", "-q")
				terms := filepath.Join(filepath.Dir(repo), "terms")
				write(t, terms, strings.ToLower(secret)+"\n")
				args = append(args, "--terms-file", terms)
				pid, location = "owner-term", "author"
			case "message":
				git(t, repo, e, "commit", "--amend", "-q", "-m", "see "+ip+" for details")
				pid, location, secret = "rfc1918", "message", ip
			case "deleted":
				pid, location, secret = "github-token", "a.txt", token
			case "removed dashes":
				pid, location, secret = "rfc1918", "a.txt", ip
			}
			sha := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
			if mode == "deleted" || mode == "removed dashes" {
				if mode == "deleted" {
					if err := os.Remove(filepath.Join(repo, "a.txt")); err != nil {
						t.Fatal(err)
					}
				} else {
					write(t, filepath.Join(repo, "a.txt"), "select 1;\n")
				}
				git(t, repo, e, "add", "-A")
				git(t, repo, e, "commit", "-q", "-m", "remove")
				r := run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
				if r.code != 0 {
					t.Fatalf("clean tree: %+v", r)
				}
			}
			r := run(t, repo, e, "", args...)
			if mode == "clean" {
				if r.code != 0 || !strings.Contains(r.stdout, "0 hits") {
					t.Fatalf("clean history: %+v", r)
				}
				return
			}
			if r.code != 1 || !strings.Contains(r.stdout, pid+" "+sha+":"+location) || strings.Contains(strings.ToLower(r.stdout+r.err), strings.ToLower(secret)) {
				t.Fatalf("history result: %+v", r)
			}
			if mode == "removed dashes" && strings.Count(r.stdout, "rfc1918 ") != 2 {
				t.Fatalf("added and removed lines: %s", r.stdout)
			}
		})
	}
}

func TestScrubHistoryRefSelection(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	repo, allow, e := treeFixture(t, map[string]string{"a.txt": "clean\n"})
	git(t, repo, e, "checkout", "-q", "-b", "side")
	write(t, filepath.Join(repo, "secret.txt"), strings.Join([]string{"192", "168", "2", "3"}, "."))
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "-m", "side")
	git(t, repo, e, "checkout", "-q", "main")
	for _, c := range []struct {
		mode    string
		exclude bool
		code    int
	}{{"--history", false, 1}, {"--history", true, 0}, {"--tree", true, 2}} {
		args := []string{bin, c.mode, repo, "--allowlist", allow}
		if c.exclude {
			args = append(args, "--exclude-ref", "refs/heads/side")
		}
		r := run(t, repo, e, "", args...)
		if r.code != c.code || (c.code == 0 && !strings.Contains(r.stdout, "0 hits")) {
			t.Fatalf("ref selection: %+v", r)
		}
	}
	r := run(t, filepath.Dir(repo), e, "", bin, "--history", filepath.Dir(repo), "--allowlist", allow)
	if r.code != 2 {
		t.Fatalf("non-repository: %+v", r)
	}
}

func TestScrubHistoryExtraHeaders(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	for _, oddName := range []bool{false, true} {
		repo, allow, e := treeFixture(t, map[string]string{"a.txt": "clean\n"})
		parent := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
		tree := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD^{tree}"))
		ip := strings.Join([]string{"192", "168", "6", "6"}, ".")
		headers := "encoding " + ip + "\ngpgsig -----BEGIN-----\n " + ip + "\n -----END-----\nmergetag object " + ip + "\n"
		names := []string{"encoding", "gpgsig", "mergetag"}
		if oddName {
			headers = ip + " value\n"
			names = []string{""}
		}
		body := "tree " + tree + "\nparent " + parent + "\nauthor A <a\x40example.com> 1 +0000\ncommitter A <a\x40example.com> 1 +0000\n" + headers + "\nmsg\n"
		hashed := run(t, repo, e, body, "git", "hash-object", "-t", "commit", "-w", "--literally", "--stdin")
		if hashed.code != 0 {
			t.Fatalf("create commit: %+v", hashed)
		}
		sha := strings.TrimSpace(hashed.stdout)
		git(t, repo, e, "update-ref", "refs/heads/main", sha)
		r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
		if r.code != 1 || strings.Contains(r.stdout+r.err, ip) || strings.Contains(r.stdout, parent+":header") {
			t.Fatalf("header scan: %+v", r)
		}
		for _, name := range names {
			if !strings.Contains(r.stdout, sha+":header "+name) {
				t.Fatalf("missing %s header: %s", name, r.stdout)
			}
		}
	}
}
