package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryIgnoresGitPresentationAndReplacement(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	ip := strings.Join([]string{"192", "168", "9", "9"}, ".")
	email := "alice" + "@" + "corp.test"
	repo, allow, e := treeFixture(t, map[string]string{"net.txt": ip + "\n", "café.txt": "clean\n", ".mailmap": "Bob <bob\x40example.com> <" + email + ">\n"})
	git(t, repo, append(e, "GIT_AUTHOR_EMAIL="+email), "commit", "--amend", "--reset-author", "--no-edit", "-q")
	scan := func(environ []string) result {
		return run(t, repo, environ, "", bin, "--history", repo, "--allowlist", allow)
	}
	clean := scan(e)
	if clean.code != 1 || !strings.Contains(clean.stdout, "email ") {
		t.Fatalf("baseline: %+v", clean)
	}
	config := filepath.Join(filepath.Dir(repo), "hostile.cfg")
	write(t, config, "[diff]\n noprefix = true\n renames = copies\n[log]\n showRoot = false\n mailmap = true\n[color]\n ui = always\n[core]\n quotepath = true\n[i18n]\n logOutputEncoding = latin1\n")
	hostile := scan(append(e, "GIT_CONFIG_GLOBAL="+config))
	if hostile.code != clean.code || hostile.stdout != clean.stdout {
		t.Fatalf("global configuration changed scan: %+v", hostile)
	}
	for _, kv := range [][2]string{{"diff.noprefix", "true"}, {"diff.renames", "copies"}, {"log.showRoot", "false"}, {"log.mailmap", "true"}, {"color.ui", "always"}, {"core.quotepath", "true"}, {"i18n.logOutputEncoding", "latin1"}} {
		git(t, repo, e, "config", kv[0], kv[1])
	}
	hostile = scan(e)
	if hostile.code != clean.code || hostile.stdout != clean.stdout {
		t.Fatalf("local configuration changed scan: %+v", hostile)
	}

	repo, allow, e = treeFixture(t, map[string]string{"a.txt": "clean\n"})
	base := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
	write(t, filepath.Join(repo, "net.txt"), ip+"\n")
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "-m", "add")
	leaky := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
	git(t, repo, e, "replace", leaky, base)
	r := scan(e)
	if r.code != 1 || !strings.Contains(r.stdout, leaky+":net.txt") {
		t.Fatalf("replacement hid commit: %+v", r)
	}
}

func TestHistoryScansAttributesBinaryAndSymlinks(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	ip := strings.Join([]string{"192", "168", "9", "9"}, ".")
	token := "gh" + "p_" + strings.Repeat("A1b2C3d4E5", 3) + "A1b2C3"
	for _, mode := range []string{"attributes", "binary", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			files := map[string]string{"a.txt": "clean\n"}
			if mode == "attributes" {
				files = map[string]string{".gitattributes": "* -diff\n*.dat diff=x\n", "net.txt": ip + "\n", "f.dat": ip + "\n"}
			}
			if mode == "binary" {
				files["b.bin"] = "\x00\x01t=" + token + "\n"
			}
			repo, allow, e := treeFixture(t, files)
			if mode == "attributes" {
				git(t, repo, e, "config", "diff.x.textconv", "echo clean")
			}
			if mode == "symlink" {
				if err := os.Symlink("/ho"+"me/alice/work", filepath.Join(repo, "link")); err != nil {
					t.Fatal(err)
				}
				git(t, repo, e, "add", "-A")
				git(t, repo, e, "commit", "-q", "-m", "link")
			}
			r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
			if r.code != 1 || strings.Contains(r.stdout, ip) || strings.Contains(r.stdout, token) || strings.Contains(r.stdout, "alice") {
				t.Fatalf("result: %+v", r)
			}
			switch mode {
			case "attributes":
				if strings.Count(r.stdout, "rfc1918 ") != 2 {
					t.Fatal(r.stdout)
				}
			case "binary":
				if !strings.Contains(r.stdout, "github-token ") {
					t.Fatal(r.stdout)
				}
			case "symlink":
				if !strings.Contains(r.stdout, "home-path ") {
					t.Fatal(r.stdout)
				}
			}
		})
	}
}

func TestHistoryScansRefsTagsAndControlBytes(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	ip := strings.Join([]string{"192", "168", "9", "9"}, ".")
	email := "alice" + "@" + "corp.test"
	tagger := "bob" + "@" + "corp.test"
	for _, controls := range []bool{false, true} {
		repo, allow, e := treeFixture(t, map[string]string{"a.txt": "clean\n"})
		if controls {
			msg := filepath.Join(filepath.Dir(repo), "message")
			write(t, msg, "subject\n\n\x01H"+strings.Repeat("0", 40)+"\n\x01E\x01A\x01M\n"+ip+"\n")
			git(t, repo, e, "commit", "--amend", "-q", "-F", msg)
			write(t, msg, "a\x01b\x02c\x01K\x01C "+ip+"\n")
			git(t, repo, e, "tag", "-a", "v1", "-F", msg)
		} else {
			git(t, repo, e, "branch", email)
			git(t, repo, append(e, "GIT_COMMITTER_EMAIL="+tagger), "tag", "-a", "v1", "-m", "see "+ip)
		}
		r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
		if r.code != 1 || strings.Contains(r.stdout, ip) || strings.Contains(r.stdout, email) || strings.Contains(r.stdout, tagger) {
			t.Fatalf("result: %+v", r)
		}
		markers := []string{"email ref:", "email tag:refs/tags/v1", "rfc1918 tag:refs/tags/v1"}
		if controls {
			markers = []string{":message ", "tag:refs/tags/v1"}
		}
		for _, marker := range markers {
			if !strings.Contains(r.stdout, marker) {
				t.Fatalf("missing %s: %s", marker, r.stdout)
			}
		}
	}
}

func TestHistoryScansMergeOnlyContent(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	repo, allow, e := treeFixture(t, map[string]string{"a.txt": "clean\n"})
	for _, side := range []string{"side", "main"} {
		if side == "side" {
			git(t, repo, e, "checkout", "-q", "-b", side)
		} else {
			git(t, repo, e, "checkout", "-q", side)
		}
		write(t, filepath.Join(repo, side+".txt"), side+"\n")
		git(t, repo, e, "add", "-A")
		git(t, repo, e, "commit", "-q", "-m", side)
	}
	git(t, repo, e, "merge", "--no-commit", "--no-ff", "side")
	ip := strings.Join([]string{"192", "168", "9", "9"}, ".")
	write(t, filepath.Join(repo, "net.txt"), ip+"\n")
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "-m", "merge")
	sha := strings.TrimSpace(git(t, repo, e, "rev-parse", "HEAD"))
	r := run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
	if r.code != 1 || !strings.Contains(r.stdout, sha+":net.txt ") || strings.Contains(r.stdout, ip) {
		t.Fatalf("merge-only content: %+v", r)
	}
}
