package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func trustFixture(t *testing.T) (Env, string, string) {
	t.Helper()
	e := Env{Home: t.TempDir(), UserHome: t.TempDir()}
	clone := filepath.Join(e.Home, "worktrees", "task")
	if err := os.MkdirAll(clone, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.UserHome, ".claude.json")
	zzWrite(t, path, `{"theme":"dark","counter":9007199254740993,"projects":{}}`)
	return e, clone, path
}

func TestTrustCloneRejectsEscapingPaths(t *testing.T) {
	e, clone, path := trustFixture(t)
	outside := t.TempDir()
	link := filepath.Join(e.Home, "worktrees", "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for _, p := range []string{outside, filepath.Dir(clone), link, filepath.Dir(clone) + "/../escape"} {
		if err := TrustClone(e, p); err == nil {
			t.Errorf("accepted %s", p)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("refused path changed config")
	}
}

func TestTrustConfigRefusesSymlink(t *testing.T) {
	e, clone, path := trustFixture(t)
	other := filepath.Join(e.UserHome, "other.json")
	if err := os.Rename(path, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if err := TrustClone(e, clone); err == nil {
		t.Fatal("accepted symlink config")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("config symlink replaced")
	}
}

func TestTrustConfigPreservesSettings(t *testing.T) {
	e, clone, path := trustFixture(t)
	if err := TrustClone(e, clone); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var data map[string]any
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(clone)
	if err != nil {
		t.Fatal(err)
	}
	projects := data["projects"].(map[string]any)
	entry, ok := projects[canonical].(map[string]any)
	if len(projects) != 1 || !ok || entry["hasTrustDialogAccepted"] != true || entry["hasCompletedProjectOnboarding"] != true {
		t.Fatalf("wrong trust entry: %s", b)
	}
	if !strings.Contains(string(b), "9007199254740993") || !strings.Contains(string(b), `"theme": "dark"`) {
		t.Fatalf("lost settings: %s", b)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if err := TrustClone(e, clone); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(info, after) || after.ModTime() != info.ModTime() {
		t.Fatal("existing entry rewritten")
	}
}

func TestTrustConfigRefusesInvalidFiles(t *testing.T) {
	for _, kind := range []string{"missing", "directory", "fifo", "oversize", "null", "array", "trailing", "projects"} {
		t.Run(kind, func(t *testing.T) {
			e, clone, path := trustFixture(t)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "directory":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "oversize":
				zzWrite(t, path, strings.Repeat(" ", trustJSONLimit+1))
			case "null":
				zzWrite(t, path, "null")
			case "array":
				zzWrite(t, path, "[]")
			case "trailing":
				zzWrite(t, path, "{} {}")
			case "projects":
				zzWrite(t, path, `{"projects":42}`)
			}
			if err := TrustClone(e, clone); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestTrustConfigConcurrentUpdate(t *testing.T) {
	for _, rewrites := range []int{1, 2} {
		t.Run(fmt.Sprint(rewrites), func(t *testing.T) {
			_, clone, path := trustFixture(t)
			calls := 0
			check := func(p string) (os.FileInfo, error) {
				calls++
				if calls <= rewrites {
					tmp := p + ".writer"
					zzWrite(t, tmp, fmt.Sprintf(`{"racer":%d,"projects":{}}`, calls))
					if err := os.Rename(tmp, p); err != nil {
						t.Fatal(err)
					}
				}
				return os.Lstat(p)
			}
			err := updateTrustJSON(path, clone, true, check)
			if (err != nil) != (rewrites == 2) {
				t.Fatalf("rewrites=%d err=%v", rewrites, err)
			}
			b, _ := os.ReadFile(path)
			var data map[string]any
			if err := json.Unmarshal(b, &data); err != nil {
				t.Fatal(err)
			}
			if data["racer"] != float64(rewrites) {
				t.Fatalf("lost other writer: %s", b)
			}
			_, added := data["projects"].(map[string]any)[clone]
			if added != (rewrites == 1) {
				t.Fatalf("unexpected entry: %s", b)
			}
			temps, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".claude-trust-*"))
			if len(temps) != 0 {
				t.Fatalf("temp files leaked: %v", temps)
			}
		})
	}
}

type trustForeignOwner struct {
	os.FileInfo
	stat syscall.Stat_t
}

func (f trustForeignOwner) Sys() any { return &f.stat }

func TestTrustConfigRejectsForeignOwner(t *testing.T) {
	_, _, path := trustFixture(t)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateTrustFile(info); err != nil {
		t.Fatal(err)
	}
	stat := *info.Sys().(*syscall.Stat_t)
	stat.Uid++
	if err := validateTrustFile(trustForeignOwner{info, stat}); err == nil {
		t.Fatal("foreign ownership accepted")
	}
}
