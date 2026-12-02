package freshbox

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestStageExecutableWithPrivateUmask(t *testing.T) {
	previous := syscall.Umask(0077)
	defer syscall.Umask(previous)
	root := t.TempDir()
	path, remove, err := stageExecutable(strings.NewReader("fixture executable"), root)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	for _, p := range []string{path, filepath.Dir(path)} {
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0755 {
			t.Fatalf("mode for %s: %v %v", p, st, err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "fixture executable" {
		t.Fatal("staged bytes differ")
	}
	sentinel := filepath.Join(root, "unrelated")
	if err = os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = remove(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("owned scratch remains")
	}
	if _, err = os.Stat(sentinel); err != nil {
		t.Fatal("unrelated file removed")
	}
}
