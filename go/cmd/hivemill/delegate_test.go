package main

import (
	"crypto/sha256"
	"factory/go/internal/hm"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStableStepRoutesTaskCommands(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	s, err := hm.OpenSQLite(filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := &hm.Runner{Env: hm.Env{Home: home, UserHome: t.TempDir()}, Store: s}
	bin := hm.StableBinary(r.Env.UserHome)
	data := []byte("#!/bin/sh\nexit 0\n")
	if err = os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(bin, data, 0755); err != nil {
		t.Fatal(err)
	}
	if err = s.SetMeta("stable_sha", fmt.Sprintf("%x", sha256.Sum256(data))); err != nil {
		t.Fatal(err)
	}
	if err = s.SetCfg("project.www.channel", "stable"); err != nil {
		t.Fatal(err)
	}
	if err = s.PutRun(&hm.Run{Task: "T-0001", Project: "www", Agent: "task-agent", State: hm.Working}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"gate", "T-0001"}, {"gate", "retry", "T-0001"}, {"run", "T-0001"}, {"run", "stop", "T-0001"}, {"run", "--project", "www"}, {"merge", "T-0001"}, {"eval", "T-0001"}, {"judge", "packet", "T-0001"}, {"gate", "hook"}, {"judge", "hook"}, {"run", "hook-session"}} {
		if got := stableStep(r, args, "task-agent"); got != bin {
			t.Errorf("%v: got %q want stable", args, got)
		}
	}
	for _, args := range [][]string{{"gate", "retry"}, {"report"}, {"run", "status"}, {"config", "model"}} {
		if got := stableStep(r, args, ""); got != "" {
			t.Errorf("%v unexpectedly delegated", args)
		}
	}
}
