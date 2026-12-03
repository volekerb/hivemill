package workercred

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func tokenFile(t *testing.T, value string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadTokenFileSafety(t *testing.T) {
	p := tokenFile(t, "zz-fake-worker\n")
	if got, err := ReadToken(p); got != "zz-fake-worker" || err != nil {
		t.Fatalf("valid file: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, fifo, t.TempDir(), p + "-missing"} {
		if got, err := ReadToken(path); got != "" || !errors.Is(err, ErrUnavailable) {
			t.Fatal("unsafe file accepted")
		}
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadToken(p); !errors.Is(err, ErrUnavailable) {
		t.Fatal("loose mode accepted")
	}
	for _, value := range []string{"", " \n", "zz fake", "zz\nother", "zz\x00", "\xff", strings.Repeat("x", maxTokenBytes+1)} {
		if _, err := ReadToken(tokenFile(t, value)); !errors.Is(err, ErrUnavailable) {
			t.Fatal("invalid token accepted")
		}
	}
}

func TestGitCredentialScopeAndRotation(t *testing.T) {
	p := tokenFile(t, "zz-first")
	env := map[string]string{"FACTORY_GH_TOKEN_FILE": p}
	for _, path := range []string{"org/repo", "org/repo.git", "org/second"} {
		var out bytes.Buffer
		err := GitCredential("org/repo,org/second", "get", env, strings.NewReader("protocol=https\nhost=github.com\npath="+path+"\n"), &out)
		if err != nil || out.String() != "username=x-access-token\npassword=zz-first\n" {
			t.Fatalf("allowed request failed: %v", err)
		}
	}
	for _, req := range []string{
		"protocol=http\nhost=github.com\npath=org/repo\n",
		"protocol=https\nhost=other.example\npath=org/repo\n",
		"protocol=https\nhost=github.com\npath=org/other\n",
		"protocol=https\nhost=github.com\npath=Org/repo\n",
		"protocol=https\nhost=github.com\npath=org/repo/extra\n",
		strings.Repeat("x", 70000),
	} {
		var out bytes.Buffer
		if err := GitCredential("org/repo", "get", env, strings.NewReader(req), &out); !errors.Is(err, ErrScope) || out.Len() != 0 {
			t.Fatal("out-of-scope request answered")
		}
	}
	if err := os.WriteFile(p, []byte("zz-rotated"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := Token(env); err != nil || got != "zz-rotated" {
		t.Fatal("rotation not observed")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := GitCredential("org/repo", "get", env, strings.NewReader("protocol=https\nhost=github.com\npath=org/repo\n"), &out)
	if !errors.Is(err, ErrUnavailable) || out.Len() != 0 || strings.Contains(err.Error(), p) {
		t.Fatal("missing token leaked data or answered")
	}
}

func TestCredentialActionsAndExplicitToken(t *testing.T) {
	for _, action := range []string{"store", "erase"} {
		if err := GitCredential("", action, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := GitCredential("", "private-action-value", nil, nil, nil); !errors.Is(err, ErrAction) || strings.Contains(err.Error(), "private-action-value") {
		t.Fatal("action error leaked input")
	}
	env := map[string]string{"GH_TOKEN": "zz-explicit", "FACTORY_GH_TOKEN_FILE": "missing"}
	if got, err := Token(env); err != nil || got != "zz-explicit" {
		t.Fatal("explicit token refused")
	}
	env["GH_TOKEN"] = "invalid token"
	env["FACTORY_GH_TOKEN_FILE"] = tokenFile(t, "zz-file")
	if _, err := Token(env); !errors.Is(err, ErrUnavailable) {
		t.Fatal("invalid explicit token fell back")
	}
	for _, slug := range []string{"", "org", "org/repo\n", "org/repo,invalid"} {
		var out bytes.Buffer
		if err := GitCredential(slug, "get", env, strings.NewReader("protocol=https\nhost=github.com\npath=org/repo\n"), &out); !errors.Is(err, ErrScope) || out.Len() != 0 {
			t.Fatal("invalid allowlist accepted")
		}
	}
}
