package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerCredentialNeedsNoDBAndDoesNotForward(t *testing.T) {
	home := filepath.Join(t.TempDir(), "missing")
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_ROLE", "coder")
	t.Setenv("HIVEMILL_COORDINATOR", "zz-unused")
	t.Setenv("GH_TOKEN", "zz-worker")
	args := []string{"worker-credential", "git-credential", "org/repo", "get"}
	var out, errs bytes.Buffer
	if _, done := preMain(args, strings.NewReader(""), &out, &errs); done {
		t.Fatal("credential command forwarded")
	}
	code := Main(args, strings.NewReader("protocol=https\nhost=github.com\npath=org/repo\n"), &out, &errs)
	if code != 0 || out.String() != "username=x-access-token\npassword=zz-worker\n" || errs.Len() != 0 {
		t.Fatalf("command returned %d", code)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("credential helper created a factory home")
	}
}
