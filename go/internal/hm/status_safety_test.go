package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusRemoteRejectsLinkedDirectory(t *testing.T) {
	for _, hasPR := range []bool{false, true} {
		r, _ := testRunner(t, "")
		newFakeRemote(t, r)
		wt, outside := t.TempDir(), t.TempDir()
		sentinel := filepath.Join(outside, "status.json")
		if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(wt, ".hivemill")); err != nil {
			t.Fatal(err)
		}
		run := &Run{Task: "T-0001", Worktree: wt, Mirror: t.TempDir(), Machine: "w1", pr: &PR{State: "OPEN", HeadRefOid: "abc"}}
		if hasPR {
			run.PRURL = "https://example.test/pr/1"
		}
		if note := r.writeStatus(run, "", nil); note != "" {
			t.Errorf("linked directory accepted: %s", note)
		}
		b, err := os.ReadFile(sentinel)
		if err != nil || string(b) != "keep" {
			t.Fatalf("external file changed: %q %v", b, err)
		}
	}
}
func TestStatusReusesGatePRRead(t *testing.T) {
	for _, readOK := range []bool{false, true} {
		r, _ := testRunner(t, "")
		views := 0
		r.Tools.GH = func(_ string, args ...string) (int, string, string) {
			if len(args) > 1 && args[0] == "pr" && args[1] == "list" {
				return 0, "https://example.test/pr/1", ""
			}
			if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
				views++
				if readOK {
					return 0, `{"state":"OPEN","headRefOid":"` + strings.Repeat("a", 40) + `","mergeable":"MERGEABLE","statusCheckRollup":[]}`, ""
				}
				return 1, "", "rate limited"
			}
			return 1, "", "unavailable"
		}
		run := &Run{Task: "T-0001", Project: "www", Worktree: t.TempDir(), Base: "main", Branch: "factory/t-0001"}
		rec := r.Gate(run)
		if views != 1 {
			t.Fatalf("gate reads=%d", views)
		}
		r.writeStatus(run, rec.PRURL, rec.Problems)
		if views != 1 {
			t.Errorf("readOK=%v: status repeated PR read (%d)", readOK, views)
		}
	}
}

func TestStatusAtomicReplacementDoesNotFollowFinalLinks(t *testing.T) {
	t.Parallel()
	for _, remote := range []bool{false, true} {
		for _, kind := range []string{"file", "directory", "hardlink"} {
			t.Run(fmt.Sprintf("remote=%v/%s", remote, kind), func(t *testing.T) {
				r, _ := testRunner(t, "")
				wt, outside := t.TempDir(), t.TempDir()
				run := &Run{Task: "T-0001", Worktree: wt, PRURL: "https://example.test/pr/1", pr: &PR{State: "OPEN", HeadRefOid: "abc"}}
				if remote {
					newFakeRemote(t, r)
					run.Mirror = t.TempDir()
					run.Machine = "w1"
				}
				if err := os.Mkdir(filepath.Join(wt, ".hivemill"), 0700); err != nil {
					t.Fatal(err)
				}
				sentinel := filepath.Join(outside, "keep")
				if err := os.WriteFile(sentinel, []byte("unchanged"), 0600); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(wt, statusFile)
				var err error
				switch kind {
				case "directory":
					err = os.Symlink(outside, target)
				case "hardlink":
					err = os.Link(sentinel, target)
				default:
					err = os.Symlink(sentinel, target)
				}
				if err != nil {
					t.Fatal(err)
				}
				if note := r.writeStatus(run, "", nil); note != statusNote {
					t.Fatalf("write failed: %q", note)
				}
				b, err := os.ReadFile(sentinel)
				if err != nil || string(b) != "unchanged" {
					t.Fatalf("outside changed: %q %v", b, err)
				}
				fi, err := os.Lstat(target)
				if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 {
					t.Fatalf("not private regular file: %v %v", fi, err)
				}
				b, err = os.ReadFile(target)
				if err != nil || !json.Valid(b) {
					t.Fatalf("invalid status: %q %v", b, err)
				}
				r.writeStatus(run, "", nil)
				files, err := os.ReadDir(filepath.Dir(target))
				if err != nil || len(files) != 1 {
					t.Fatalf("temporary files remain: %v %v", files, err)
				}
			})
		}
	}
}
