package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The shim prefixes --py-hook. Both entry paths must produce the mode's
// protocol, including denies, instead of treating Cursor JSON as Claude input.
func TestShimModeRouting(t *testing.T) {
	bin := guardBinary(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hivemill"), []byte("#!/bin/sh\n[ \"$*\" = 'inbox --limit 1000' ] || exit 7\necho 'M1 fixture mail'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	hook := filepath.Join(dir, "roles", "hooks", "worker-guard")
	cases := []struct {
		name, mode, input, contains string
		extra                       []string
		code                        int
	}{
		{"inbox", "--boss-inbox", "not JSON", "M1 fixture mail", nil, 0},
		{"cursor malformed", "--cursor-adapter", "{", "deny", []string{"--event", "preToolUse"}, 2},
		{"cursor unsupported", "--cursor-adapter", `{}`, "deny", []string{"--event", "unknown"}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			direct := append([]string{c.mode, "--py-hook", hook}, c.extra...)
			prefixed := append([]string{"--py-hook", hook, c.mode}, c.extra...)
			want := runCmd(t, env, c.input, bin, direct...)
			got := runCmd(t, env, c.input, bin, prefixed...)
			if got.code != c.code || !strings.Contains(got.stdout, c.contains) {
				t.Fatalf("unexpected protocol: %+v", got)
			}
			if got != want {
				t.Fatalf("shim prefix: %+v; direct: %+v", got, want)
			}
		})
	}
}
