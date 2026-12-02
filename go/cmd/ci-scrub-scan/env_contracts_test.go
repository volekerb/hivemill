package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubEnvironmentFileContracts(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	for _, name := range []string{".env", "prod.env", ".env.production", "sub/dir/.env", "x/a.env", ".env.example", ".env.sample", "sub/.env.example", "env.txt", "environment.md", "a.environ"} {
		t.Run(name, func(t *testing.T) {
			repo, allow, e := treeFixture(t, map[string]string{name: "harmless\n"})
			r := run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
			exempt := name == ".env.example" || name == ".env.sample" || name == "sub/.env.example" || name == "env.txt" || name == "environment.md" || name == "a.environ"
			if exempt {
				if r.code != 0 {
					t.Fatalf("template/ordinary file: %+v", r)
				}
				return
			}
			if r.code != 1 || !strings.Contains(r.stdout, "env-file "+name+":0") || !strings.Contains(r.stdout, "1 hits") {
				t.Fatalf("environment path: %+v", r)
			}
		})
	}
	value := "Zx9" + "Qw8Er7Ty6Ui5Op4"
	repo, allow, e := treeFixture(t, map[string]string{".env": "API_" + "KEY=" + value + "\n"})
	r := run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
	if r.code != 1 || !strings.Contains(r.stdout, "env-file .env:0") || !strings.Contains(r.stdout, "generic-secret .env:1") || !strings.Contains(r.stdout, "2 hits") || strings.Contains(r.stdout+r.err, value) {
		t.Fatalf("masked content: %+v", r)
	}
	repo, allow, e = treeFixture(t, map[string]string{".env": "clean\n"})
	if err := os.Remove(filepath.Join(repo, ".env")); err != nil {
		t.Fatal(err)
	}
	git(t, repo, e, "add", "-A")
	git(t, repo, e, "commit", "-q", "-m", "remove")
	r = run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
	if r.code != 0 {
		t.Fatalf("deleted tree: %+v", r)
	}
	r = run(t, repo, e, "", bin, "--history", repo, "--allowlist", allow)
	if r.code != 1 || strings.Count(r.stdout, "env-file ") != 2 || !strings.Contains(r.stdout, "2 hits") {
		t.Fatalf("added and removed history: %+v", r)
	}
	repo, allow, e = treeFixture(t, map[string]string{"prod.env": "clean\n"})
	write(t, allow, "prod.env:env-file:. # reviewed empty template\n")
	r = run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
	if r.code != 0 || !strings.Contains(r.stdout, "1 allowlisted") {
		t.Fatalf("exact exception: %+v", r)
	}
	write(t, allow, "prod.env:email:. # wrong pattern\n")
	r = run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
	if r.code != 1 || !strings.Contains(r.stdout, "env-file prod.env:0") {
		t.Fatalf("wrong exception: %+v", r)
	}
}

func TestScrubHelpListsPatterns(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	r := run(t, realTempDir(t), env(t, "COLUMNS=400"), "", bin, "--help")
	if r.code != 0 {
		t.Fatalf("help: %+v", r)
	}
	for _, id := range []string{"rfc1918", "cgnat", "railway-token", "oauth-secret", "generic-secret", "env-file"} {
		if !strings.Contains(r.stdout, id) {
			t.Fatalf("help missing %s", id)
		}
	}
}
