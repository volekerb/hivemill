package freshbox

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestRedactsLegacyPatternsAndExactToken(t *testing.T) {
	exact := strings.Repeat("custom", 5)
	secrets := []string{"gh" + "p_" + strings.Repeat("a", 22), "gh" + "o_" + strings.Repeat("a_", 11), "github_" + "pat_" + strings.Repeat("b_", 12), "sk-" + "ant-" + strings.Repeat("c", 12), "Authorization: Bearer hidden", "https://user:password" + "@" + "example.test/repo", exact}
	for _, prefix := range []string{"ghs", "ghu", "ghr"} {
		secrets = append(secrets, prefix+"_"+strings.Repeat("d", 30))
	}
	for _, secret := range secrets {
		out := Redact("before "+secret+" after", exact)
		if strings.Contains(out, secret) || !strings.Contains(out, "[REDACTED]") {
			t.Fatalf("secret survived redaction")
		}
	}
	plain := "plain text, sk-learn, ghost"
	if Redact(plain, "") != plain {
		t.Fatal("ordinary text changed")
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 20) + " x"} {
		if _, err := ValidateToken(bad); err == nil {
			t.Fatal("accepted invalid token")
		}
	}
	if tok, err := ValidateToken("\n" + exact + "\n"); err != nil || tok != exact {
		t.Fatal("valid token refused")
	}
}
func TestResultsExclusivePrivateAndSurviveClosedTerminal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results")
	owner := Account{UID: os.Getuid(), GID: os.Getgid()}
	token := strings.Repeat("custom", 5)
	r, err := OpenResults(path, owner, closedWriter{}, token)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Line("failure: " + token); err == nil {
		t.Fatal("terminal error lost")
	}
	if err = r.Line("cleanup complete"); err == nil {
		t.Fatal("terminal error lost")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte(token)) || !bytes.Contains(data, []byte("cleanup complete")) {
		t.Fatal("unsafe or missing results")
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("results are not private")
	}
	if _, err = OpenResults(path, owner, nil, ""); err == nil {
		t.Fatal("overwrote existing results")
	}
	link := filepath.Join(filepath.Dir(path), "link")
	if err = os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err = OpenResults(link, owner, nil, ""); err == nil {
		t.Fatal("followed results symlink")
	}
}

func TestResultsRetainsFileFailureButNotTerminalFailure(t *testing.T) {
	r, err := OpenResults(filepath.Join(t.TempDir(), "results"), Account{UID: os.Getuid(), GID: os.Getgid()}, closedWriter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Line("terminal closed")
	if r.Err() != nil {
		t.Fatal("terminal failure was treated as a durable log failure")
	}
	if err = r.file.Close(); err != nil {
		t.Fatal(err)
	}
	_ = r.Line("cannot persist")
	if r.Err() == nil || r.Close() == nil {
		t.Fatal("results file failure was lost")
	}
}
