package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoOnlyShimFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, flag, stamp, body string
		mode                    os.FileMode
		want                    int
	}{
		{"allow", "go hash\n", "hash\n", "exit 0", 0755, 0},
		{"deny", "go hash\n", "hash\n", "exit 2", 0755, 2},
		{"crash", "go hash\n", "hash\n", "exit 42", 0755, 2},
		{"signal", "go hash\n", "hash\n", "kill -TERM $$", 0755, 2},
		{"missing flag", "", "hash\n", "exit 0", 0755, 2},
		{"stale", "go newer\n", "hash\n", "exit 0", 0755, 2},
		{"empty stamp", "go hash\n", "", "exit 0", 0755, 2},
		{"python mode", "python hash\n", "hash\n", "exit 0", 0755, 2},
		{"shadow mode", "shadow hash\n", "hash\n", "exit 0", 0755, 2},
		{"unknown mode", "other hash\n", "hash\n", "exit 0", 0755, 2},
		{"extra field", "go hash extra\n", "hash\n", "exit 0", 0755, 2},
		{"multiple lines", "go hash\ngo hash\n", "hash\n", "exit 0", 0755, 2},
		{"missing binary", "go hash\n", "hash\n", "", 0, 2},
		{"not executable", "go hash\n", "hash\n", "exit 0", 0644, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			hooks := filepath.Join(root, "roles/hooks")
			lib := filepath.Join(root, ".local/lib/factory")
			put := func(path, text string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(filepath.Join(dockerRepoRoot, "roles/hooks/worker-guard"))
			if err != nil {
				t.Fatal(err)
			}
			put(filepath.Join(hooks, "worker-guard"), string(b), 0755)
			// A permissive Python hook must never provide a fallback, even when Go fails.
			put(filepath.Join(hooks, "worker-guard.py"), "raise SystemExit(0)\n", 0644)
			put(filepath.Join(root, "run/guard_impl"), tc.flag, 0644)
			put(filepath.Join(lib, "worker-guard.stamp"), tc.stamp, 0644)
			if tc.body != "" {
				put(filepath.Join(lib, "worker-guard"), "#!/bin/sh\n"+tc.body+"\n", tc.mode)
			}
			cmd := exec.Command("sh", filepath.Join(hooks, "worker-guard"), "--role", "coder")
			cmd.Env = []string{"HOME=" + root, "PATH=" + os.Getenv("PATH")}
			cmd.Stdin = strings.NewReader("{}")
			out, err := cmd.CombinedOutput()
			rc := 0
			if err != nil {
				if e, ok := err.(*exec.ExitError); ok {
					rc = e.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if rc != tc.want {
				t.Fatalf("rc %d want %d: %s", rc, tc.want, out)
			}
		})
	}
}
