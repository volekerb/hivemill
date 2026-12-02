package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeInstallerUsesDownloadedFileAndReportsDigest(t *testing.T) {
	for _, mode := range []string{"success", "download failure", "script failure"} {
		t.Run(mode, func(t *testing.T) {
			f := newFake(t)
			f.tools["claude"] = false
			script := []byte("#!/bin/sh\nexit 0\n")
			if mode != "download failure" {
				f.assets[claudeInstallerURL] = script
			}
			c := NewCtx(f, &Args{}, &bytes.Buffer{}, false)
			c.tmp = t.TempDir()
			ran := false
			f.rules = func(argv []string) (int, string, bool) {
				if argv[0] != "bash" {
					return 0, "", false
				}
				ran = true
				if len(argv) != 2 || argv[1] != filepath.Join(c.tmp, "claude-install.sh") {
					t.Fatal("installer is not a file argument", argv)
				}
				data, err := os.ReadFile(argv[1])
				if err != nil || !bytes.Equal(data, script) {
					t.Fatal("script was not downloaded before execution", err)
				}
				if mode == "script failure" {
					return 1, "script failed", true
				}
				return 0, "", true
			}
			note, err := stepTools(c)
			if (err == nil) != (mode == "success") {
				t.Fatalf("mode=%s note=%s err=%v", mode, note, err)
			}
			if ran != (mode != "download failure") {
				t.Fatal("executed without successful download")
			}
			if len(f.downs) != 1 || f.downs[0] != claudeInstallerURL {
				t.Fatal("unexpected download sources", f.downs)
			}
			if mode == "success" && !strings.Contains(note, "claude installer sha256 "+shaHex(script)) {
				t.Fatal("missing script digest", note)
			}
		})
	}
}

func TestMissingNativeToolPinRefusesBeforeDownload(t *testing.T) {
	f := newFake(t)
	f.machine = "unsupported"
	f.tools["herdr"] = false
	c := NewCtx(f, &Args{}, &bytes.Buffer{}, false)
	c.tmp = t.TempDir()
	_, err := stepTools(c)
	if err == nil || !strings.Contains(err.Error(), "no pinned herdr release") || len(f.downs) != 0 {
		t.Fatalf("missing pin did not refuse: %v downloads=%v", err, f.downs)
	}
}
