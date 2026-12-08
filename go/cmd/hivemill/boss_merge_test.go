package main

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"factory/go/internal/hm"
)

func TestBossMerge(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"boss", "planner"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FACTORY_AGENT", "boss")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	say := func(words string) {
		c.run(`{"session_id":"sid-1","prompt":"`+words+`"}`, "boss", "hook")
	}

	t.Run("without owner words refused", func(t *testing.T) {
		if code, _, errs := c.run("", "merge", "T-0001"); code != 3 || !strings.Contains(errs, "--owner-words") {
			t.Fatalf("%d %s", code, errs)
		}
	})
	t.Run("words not asking to merge refused", func(t *testing.T) {
		for _, words := range []string{"what is holding that one?", "do not merge it yet", "I don't approve this"} {
			say(words)
			if code, _, errs := c.run("", "merge", "T-0001", "--owner-words", words); code != 3 || !strings.Contains(errs, "say it explicitly") {
				t.Fatalf("%q: %d %s", words, code, errs)
			}
		}
		// the quote is clean, the message it was cut from is not
		for _, msg := range []string{"dont merge it", "do not squash and merge it", "wait before you merge it", "is it safe to merge it?", "merge it for T-0002", "merge it, I mean #9",
			"merge it, T-0001 and T-0002", "hold 12, then merge it", "merge it once I have read it", "merge it and 13",
			"hold the merge", "abort the merge", "revert the merge", "I will merge it myself", "the merge failed, look into it", "merge T2299", "merge PR2299"} {
			say(msg)
			if code, _, errs := c.run("", "merge", "T-0001", "--owner-words", "merge it"); code != 3 || !strings.Contains(errs, "say it explicitly") {
				t.Fatalf("%q: %d %s", msg, code, errs)
			}
		}
		// the owner took it back: the older message no longer counts
		say("merge it")
		say("never mind")
		if code, _, errs := c.run("", "merge", "T-0001", "--owner-words", "merge it"); code != 3 || !strings.Contains(errs, "latest message") {
			t.Fatalf("retracted: %d %s", code, errs)
		}
		for _, words := range []string{"merge it", "approve", "approved, merge", "ship it"} {
			if why := ownerWordsFit([]string{"merge", "T-0001"}, words); why != "" {
				t.Errorf("%q: %s", words, why)
			}
		}
	})
	t.Run("words that ask to merge reach the runner", func(t *testing.T) {
		say("approved, merge it")
		code, _, errs := c.run("", "merge", "T-0001", "--owner-words", "approved, merge it")
		if code == 0 || !strings.Contains(errs, "no run for T-0001") {
			t.Fatalf("%d %s", code, errs)
		}
	})
	t.Run("planner refused", func(t *testing.T) {
		t.Setenv("FACTORY_AGENT", "planner")
		for _, args := range [][]string{{"merge", "T-0001"}, {"merge", "T-0001", "--owner-words", "approved, merge it"}} {
			if code, _, errs := c.run("", args...); code != 3 {
				t.Fatalf("%v: %d %s", args, code, errs)
			}
		}
	})
}

// A stable project must receive the quote so its binary can validate the owner
// independently; checking it only in the edge CLI leaves the delegated call stuck.
func TestBossMergeStableReceivesWholeQuote(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	s, err := hm.OpenSQLite(filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(&hm.Run{Task: "T-0001", Project: "www", State: hm.Held}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("project.www.channel", "stable"); err != nil {
		t.Fatal(err)
	}
	bin := hm.StableBinary(userHome)
	data := []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\nexit 17\n")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("stable_sha", fmt.Sprintf("%x", sha256.Sum256(data))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_AGENT", "boss")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	c.run(`{"session_id":"sid-1","prompt":"approved, merge T-0001"}`, "boss", "hook")
	code, out, errs := c.run("", "merge", "T-0001", "--owner-words", "approved, merge T-0001")
	want := "merge\nT-0001\n--owner-words=approved, merge T-0001\n"
	if code != 17 || out != want {
		t.Fatalf("delegated: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}
