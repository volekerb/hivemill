package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionBuildMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"absent", nil, "hivemill dev"},
		{"development", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "hivemill dev"},
		{"module release", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, "hivemill v1.2.3"},
		{"revision", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abcdef0123456789"}, {Key: "vcs.modified", Value: "false"}}}, "hivemill dev (git abcdef012345)"},
		{"modified", &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abcdef0123456789"}, {Key: "vcs.modified", Value: "true"}}}, "hivemill dev (git abcdef012345) modified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionText(tc.info); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVersionDoesNotOpenFactory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root) // no git, Python or Go subprocess can be required
	t.Setenv("FACTORY_ROLE", "evaluator")
	for _, home := range []string{filepath.Join(root, "missing"), filepath.Join(root, "not-directory")} {
		if strings.HasSuffix(home, "not-directory") {
			if err := os.WriteFile(home, []byte("sentinel"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("FACTORY_HOME", home)
		for _, args := range [][]string{{"--version"}, {"--version", "extra"}} {
			var out, errOut bytes.Buffer
			code := Main(args, strings.NewReader(""), &out, &errOut)
			if len(args) == 1 {
				if code != 0 || !strings.HasPrefix(out.String(), "hivemill ") || errOut.Len() != 0 {
					t.Fatalf("version: %d %q %q", code, out.String(), errOut.String())
				}
			} else if code != 2 || out.Len() != 0 || errOut.String() != "usage: hivemill --version\n" {
				t.Fatalf("extra arguments: %d %q %q", code, out.String(), errOut.String())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root, "missing")); !os.IsNotExist(err) {
		t.Fatalf("version created factory home: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "not-directory"))
	if err != nil || string(b) != "sentinel" {
		t.Fatal("version modified factory path")
	}
}
