package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"factory/go/internal/hm"
)

const fixture = "../../internal/hm/testdata/obs_fixture"

func TestPort(t *testing.T) {
	var out strings.Builder
	if code := run([]string{"port"}, time.Now(), &out, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(out.String())); err != nil || n <= 0 || n > 65535 {
		t.Fatalf("port %q", out.String())
	}
}

func TestSeedWork(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "db", "factory.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := hm.CreateSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	var errs strings.Builder
	if code := run([]string{"seed", "--work", "--src", fixture, "--home", home}, now, io.Discard, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	newest := ""
	for _, name := range []string{"events.jsonl", "obs/box-b/events.jsonl"} {
		b, err := os.ReadFile(filepath.Join(home, "state", "hivemill", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var e struct {
				TS   string `json:"ts"`
				Task string `json:"task_id"`
			}
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatalf("%s: %v: %s", name, err, line)
			}
			// The added open tasks are hours old; the copied log ends yesterday.
			if e.Task < "T-107" || e.Task > "T-110" {
				newest = max(newest, e.TS[:10])
			}
		}
	}
	if newest != "2026-03-09" {
		t.Errorf("newest copied day %s, want yesterday", newest)
	}
	task, err := s.Task("T-107")
	if err != nil || task == nil {
		t.Fatalf("T-107: %v", err)
	}
}

func TestBadUsageAndMissingDB(t *testing.T) {
	for _, args := range [][]string{nil, {"seed"}, {"nope"}, {"port", "x"}} {
		if code := run(args, time.Now(), io.Discard, io.Discard); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if code := run([]string{"seed", "--work", "--src", fixture, "--home", t.TempDir()}, time.Now(), io.Discard, io.Discard); code != 1 {
		t.Errorf("no DB: exit %d, want 1", code)
	}
}
