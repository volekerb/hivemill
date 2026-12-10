package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPipefailProblems(t *testing.T) {
	bad := []string{
		`git diff --name-only origin/main...HEAD | grep -vxE 'a|b' | wc -l | grep -x 0 => exit 0`,
		`grep -c '&&' file | grep -qx 0 => exit 0`,
		`set -o pipefail; cd go && git diff --name-only HEAD | grep -v '^go/' | wc -l | grep -qx '^0$' => exit 0`,
		`ls | grep -v x | wc -l | grep -x 0 => rc=0`,
	}
	for _, p := range bad {
		probs := PipefailProblems("1. x - cmd:" + p)
		if len(probs) != 1 || !strings.Contains(probs[0], "grep -qvxE") {
			t.Errorf("%q: %q", p, probs)
		}
	}
	good := []string{
		`! git diff --name-only origin/main...HEAD | grep -qvxE 'a|b' => exit 0`,
		`grep -c '|| &&' file | grep -qx 3 => exit 0`,
		`git diff --name-only | grep -v x | wc -l | grep -x 0 => exit 1`,
		`git diff --name-only | grep -v x | wc -l | grep -x 0 => 0`,
		`git diff --name-only | { grep -v x || true; } | wc -l | grep -x 0 => exit 0`,
		`set +o pipefail; ls | grep -v x | wc -l | grep -x 0 => exit 0`,
		`test "$(ls | grep -c x)" = 0 => exit 0`,
		`ls | grep -q x | wc -l => exit 0`,
	}
	for _, p := range good {
		if probs := PipefailProblems("1. x - cmd:" + p); len(probs) != 0 {
			t.Errorf("%q: %q", p, probs)
		}
	}
	if probs := FilingProblems("1. x - cmd:" + bad[0]); len(probs) != 1 {
		t.Errorf("filing: %q", probs)
	}
}

func TestModuleDirProblems(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go", "go.mod"), []byte("module m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := []string{
		`go test ./internal/hm/... => exit 0`,
		`go vet ./... => exit 0`,
		`GOTOOLCHAIN=local go build ./cmd/x && true => exit 0`,
		`go test -count=1 ./pkg/ -run X 2>&1 | grep -F PASS => exit 0`,
	}
	for _, p := range bad {
		probs := ModuleDirProblems("1. x - cmd:"+p, root)
		if len(probs) != 1 || !strings.Contains(probs[0], "go -C go ") || !strings.Contains(probs[0], "cd go &&") {
			t.Errorf("%q: %q", p, probs)
		}
	}
	if probs := ModuleDirProblems("1. x - test:go test ./pkg/", root); len(probs) != 1 {
		t.Errorf("test proof: %q", probs)
	}
	good := []string{
		`go -C go test ./internal/hm/... => exit 0`,
		`cd go && go test ./internal/hm/... => exit 0`,
		`(cd go && go vet ./...) => exit 0`,
		`go test factory/go/internal/hm => exit 0`,
		`go env GOPATH => exit 0`,
		`grep -c 'go test ./x' f => exit 0`,
	}
	for _, p := range good {
		if probs := ModuleDirProblems("1. x - cmd:"+p, root); len(probs) != 0 {
			t.Errorf("%q: %q", p, probs)
		}
	}
	if probs := ModuleDirProblems("1. x - cmd:"+bad[0], ""); len(probs) != 0 {
		t.Errorf("unknown repo: %q", probs)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if probs := ModuleDirProblems("1. x - cmd:"+bad[0], root); len(probs) != 0 {
		t.Errorf("module at the root: %q", probs)
	}
}
