package freshbox

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCLIPlanNeedsNoPrivilegesAndDoesNotRun(t *testing.T) {
	var out, errs bytes.Buffer
	dir := t.TempDir()
	code := Main(context.Background(), []string{"--dry-run", "--go-bin", "/opt/go/bin/go", "--out", filepath.Join(dir, "results"), "--gh-token-file", filepath.Join(dir, "missing-token")}, os.Stdin, &out, &errs)
	if code != 0 || !strings.Contains(out.String(), "RESULT PLAN") || !strings.Contains(out.String(), "delete only the owned account") {
		t.Fatalf("code=%d output=%s errors=%s", code, &out, &errs)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("plan created files", entries, err)
	}
	last := -1
	for _, step := range []string{"require Linux", "create a private results file", "install verified dependencies", "start hc, daemon, obs, planner", "always log out", "RESULT PLAN"} {
		at := strings.Index(out.String(), step)
		if at <= last {
			t.Fatalf("missing or unordered step %q: %s", step, &out)
		}
		last = at
	}
	if strings.Contains(out.String(), "RESULT PASS") {
		t.Fatal("plan claimed installation evidence")
	}
}
func TestCLIRejectsInvalidInputsBeforeMutation(t *testing.T) {
	for _, args := range [][]string{{"--user", "root"}, {"--user", "../owner"}, {"--port", "0"}, {"--login-timeout", "0"}, {"--login-timeout", "9223372036854775807"}, {"--ref", "-bad"}, {"--go-bin", "relative"}, {"unexpected"}, {"--max-total-claude", "4"}, {"--herdr-bin", "/opt/legacy"}} {
		args = append([]string{"--dry-run", "--go-bin", "/opt/go/bin/go"}, args...)
		var out, errs bytes.Buffer
		if code := Main(context.Background(), args, os.Stdin, &out, &errs); code != 2 {
			t.Fatalf("args=%v code=%d", args, code)
		}
	}
}

func TestTokenFileRejectsBlockingAndOversizedInputs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 30)), 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := readTokenFile(path); err != nil || len(data) != 30 {
		t.Fatal("regular token file refused")
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 65537)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTokenFile(path); err == nil {
		t.Fatal("oversized token accepted")
	}
	if _, err := readTokenFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing token accepted")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	data, err := readTokenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ValidateToken(string(data)); err == nil {
		t.Fatal("empty token accepted")
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTokenFile(fifo); err == nil {
		t.Fatal("FIFO accepted as token file")
	}
	if _, err := readTokenFile(dir); err == nil {
		t.Fatal("directory accepted as token file")
	}
}
