package hm

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanRemovesOnlyDeletedCloneTrust(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"removed", "dry-run", "kept", "no-entry"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newCleanFix(t)
			canonical, err := filepath.EvalSymlinks(f.wt)
			if err != nil {
				t.Fatal(err)
			}
			projects := map[string]any{"/other/project": map[string]any{"keep": true}}
			if kind != "no-entry" {
				projects[canonical] = map[string]any{"hasTrustDialogAccepted": true}
			}
			b, err := json.Marshal(map[string]any{"theme": "dark", "projects": projects})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.r.Env.UserHome, ".claude.json")
			zzWrite(t, path, string(b))
			before, _ := os.Stat(path)
			if kind == "kept" {
				zzWrite(t, filepath.Join(f.wt, "dirty.txt"), "uncommitted")
			}
			f.clean(t, kind == "dry-run")
			after, _ := os.Stat(path)
			b, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var data map[string]any
			if err := json.Unmarshal(b, &data); err != nil {
				t.Fatal(err)
			}
			got := data["projects"].(map[string]any)
			_, present := got[canonical]
			if present != (kind == "dry-run" || kind == "kept") {
				t.Fatalf("unexpected trust after %s: %s", kind, b)
			}
			if data["theme"] != "dark" || got["/other/project"] == nil {
				t.Fatalf("lost settings: %s", b)
			}
			if kind != "removed" && (!os.SameFile(before, after) || before.ModTime() != after.ModTime()) {
				t.Fatal("unnecessary config rewrite")
			}
			if exists(f.wt) != (kind == "dry-run" || kind == "kept") {
				t.Fatal("unexpected clone state")
			}
		})
	}
}

func TestCleanReportsUnsafeTrustConfigAfterRemoval(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	path := filepath.Join(f.r.Env.UserHome, ".claude.json")
	target := filepath.Join(f.r.Env.UserHome, "other.json")
	zzWrite(t, target, `{"keep":true}`)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	report, err := f.r.Clean(context.Background(), false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if exists(f.wt) {
		t.Fatal("clone not removed")
	}
	if len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "remove clone trust") {
		t.Fatalf("missing refusal: %+v", report.Errors)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("config symlink changed")
	}
	b, _ := os.ReadFile(target)
	if string(b) != `{"keep":true}` {
		t.Fatal("target changed")
	}
}
