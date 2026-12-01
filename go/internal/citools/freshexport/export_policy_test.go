package freshexport

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportOriginRefusalsNeverEchoCredentials(t *testing.T) {
	credential := "synthetic-credential-marker"
	auth := "user:" + credential + "@"
	for i, url := range []string{
		"git" + "@github.com:acme/private.git", "ssh://git" + "@github.com/acme/private",
		"https://" + auth + "github.com/acme/private.git", "http://" + auth + "github.com/acme/private/",
		"https://" + credential + "@github.com/acme/private.git", "HTTPS://GitHub.com/ACME/Private.gIt/",
		"https://github.com/acme/private.git?x=1", "https://" + auth + "github.com/acme/private#hidden-fragment",
		"https://github.com/acme/private/tree/main", "https://gitlab.com/acme/private.git",
		"https://" + auth + "gitlab.com/acme/private.git", "https://github.com.evil.example/acme/private.git",
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e := newEnv(t, nil)
			gitIn(t, e.src, "remote", "add", "origin", url)
			out := filepath.Join(e.root, "out")
			r := e.goRun(t, common(e, out, "--public-repo", "acme/private")...)
			if r.rc != 2 {
				t.Fatalf("origin accepted: rc %d", r.rc)
			}
			for _, secret := range []string{credential, "hidden-fragment", "gitlab", "evil.example", "tree/main", "x=1"} {
				if strings.Contains(r.out+r.err, secret) {
					t.Fatalf("refusal exposed origin component %q", secret)
				}
			}
			entries, err := os.ReadDir(out)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatal("origin refusal left output")
			}
		})
	}
}

func TestExportPrivateSlugBoundaries(t *testing.T) {
	for i, c := range []struct {
		text, public string
		rc           int
	}{
		{"mirror acme/private\n", "example-org/public", 2},
		{"mirror acme%2Fprivate\n", "example-org/public", 2},
		{"mirror acme/private-extra\n", "acme/private-extra", 0},
		{"mirror acme%2Fprivate-extra\n", "acme/private-extra", 0},
		{"mirror largeracme/private\n", "example-org/public", 0},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e := newEnv(t, map[string]string{"NOTES.md": c.text})
			gitIn(t, e.src, "remote", "add", "origin", "http://github.com/acme/private.git")
			out := filepath.Join(e.root, "out")
			r := e.goRun(t, common(e, out, "--public-repo", c.public)...)
			if r.rc != c.rc {
				t.Fatalf("status %d want %d: %s", r.rc, c.rc, r.err)
			}
			if c.rc != 0 {
				entries, err := os.ReadDir(out)
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatal("private-slug refusal left output")
				}
			}
		})
	}
}

func TestExportHistoryAllowlistIsExactAndCannotHideOwnerTerms(t *testing.T) {
	line := "host 192.168." + "0.9"
	term := "synthetic-private-owner-marker"
	for _, kind := range []string{"exact", "changed byte", "other path", "owner term", "owner allowlist"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, nil)
			content, reviewed, pid := line, line, "rfc1918"
			if kind == "changed byte" {
				content += " "
			}
			if kind == "owner term" {
				content += " " + term
				reviewed = content
			}
			if kind == "owner allowlist" {
				pid = "owner-term"
			}
			write(t, filepath.Join(e.src, "net.txt"), content+"\n", 0644)
			if kind == "other path" {
				write(t, filepath.Join(e.src, "copy.txt"), line+"\n", 0644)
			}
			commitFixture(t, e)
			allow := filepath.Join(e.root, "allow.txt")
			write(t, allow, fmt.Sprintf("net.txt:%s:%x  # reviewed synthetic fixture\n", pid, sha256.Sum256([]byte(reviewed))), 0600)
			terms := filepath.Join(e.root, "terms.txt")
			write(t, terms, term+"\n", 0600)
			t.Setenv(termsEnv, terms)
			out := filepath.Join(e.root, "out")
			args := append([]string{"--ci-dir", e.ci}, common(e, out, "--public-repo", "example-org/hivemill", "--history-allowlist", allow)...)
			var stdout, stderr bytes.Buffer
			rc := Main(args, &stdout, &stderr)
			want := 1
			if kind == "exact" {
				want = 0
			}
			if kind == "owner allowlist" {
				want = 2
			}
			if rc != want {
				t.Fatalf("rc %d want %d: %s %s", rc, want, stdout.String(), stderr.String())
			}
			if strings.Contains(stdout.String()+stderr.String(), term) {
				t.Fatal("owner term exposed")
			}
			if kind == "exact" && !strings.Contains(stdout.String(), "0 hits not allowlisted, 1 allowlisted") {
				t.Fatal("exact reviewed line not recognized")
			}
			if kind == "owner term" && !strings.Contains(stdout.String(), "owner-term") {
				t.Fatal("owner term hidden by generic allowlist")
			}
		})
	}
}
