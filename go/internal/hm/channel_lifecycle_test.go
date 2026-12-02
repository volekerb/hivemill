package hm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func promotedTestRunner(t *testing.T) (*Runner, *SQLite, string) {
	t.Helper()
	r, s := testRunner(t, "")
	bin := StableBinary(r.Env.UserHome)
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	sum, _, err := fileSum(bin)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetMeta(stableMeta, sum); err != nil {
		t.Fatal(err)
	}
	if err = s.SetCfg("project.www.channel", ChannelStable); err != nil {
		t.Fatal(err)
	}
	return r, s, bin
}

func TestStableBinaryRequiresProjectScope(t *testing.T) {
	r, _, bin := promotedTestRunner(t)
	old := SelfBinary
	SelfBinary = func() (string, error) { return filepath.EvalSymlinks(bin) }
	t.Cleanup(func() { SelfBinary = old })
	if err := r.Pass(false); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "--project") {
		t.Fatalf("unscoped stable pass: %v", err)
	}
}

func TestDaemonWaitsForStablePassOnShutdown(t *testing.T) {
	r, _, bin := promotedTestRunner(t)
	started, finish := make(chan struct{}), make(chan struct{})
	r.Tools.Sh = func(_ string, _ time.Duration, _ []string, args ...string) (int, string) {
		if len(args) > 0 && args[0] == bin {
			close(started)
			<-finish
		}
		return 0, ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- r.Daemon(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(finish)
		t.Fatal("stable pass did not start")
	}
	cancel()
	select {
	case err := <-ended:
		close(finish)
		t.Fatalf("daemon exited with stable child outstanding: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(finish)
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not finish")
	}
}

func TestProjectPassDoesNotReleaseAnotherProject(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if _, err := g.s.db.Exec(`INSERT INTO projects(id,name,repo_path,gh_repo) VALUES('app','app','/nonexistent','zz-test/app')`); err != nil {
		t.Fatal(err)
	}
	if err := g.s.SetCfg("projects", "www,app"); err != nil {
		t.Fatal(err)
	}
	if err := g.r.PassProject("app", true); err != nil && !strings.Contains(err.Error(), "steps of the pass failed") {
		t.Fatal(err)
	}
	if len(g.lines(t)) != 0 {
		t.Fatal("app pass executed www release")
	}
}

func TestProjectPassLeavesSharedMaintenanceToCoordinator(t *testing.T) {
	g := newReleaseRig(t, "", releaseOK)
	if _, err := g.s.db.Exec(`INSERT INTO projects(id,name) VALUES('app','app')`); err != nil {
		t.Fatal(err)
	}
	if err := g.s.SetRelease(g.task, releaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(g.r.Env.Home, "run", "guard-export.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("coordinator export"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := g.r.PassProject("app", false); err != nil {
		t.Fatal(err)
	}
	state, _, err := g.s.Release(g.task)
	if err != nil || state != releaseRunning {
		t.Errorf("other project's release swept: %s %v", state, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "coordinator export" {
		t.Errorf("shared export rewritten: %q %v", b, err)
	}
}

func TestStableHardlinkDoesNotDelegateToItself(t *testing.T) {
	r, _, bin := promotedTestRunner(t)
	alias := filepath.Join(t.TempDir(), "stable-alias")
	if err := os.Link(bin, alias); err != nil {
		t.Fatal(err)
	}
	old := SelfBinary
	SelfBinary = func() (string, error) { return alias, nil }
	t.Cleanup(func() { SelfBinary = old })
	if got := r.Delegate("www"); got != "" {
		t.Fatalf("stable alias delegates back to %s", got)
	}
}

func TestDispatchLockFailureIsNotContention(t *testing.T) {
	r, s := testRunner(t, "")
	if err := s.TaskStatus("T-0001", "todo", ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.Env.StateDir(), "locks", "dispatch.lock")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	err := r.Start("T-0001")
	if err == nil || errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "dispatch lock") {
		t.Fatalf("broken lock reported as ordinary refusal: %v", err)
	}
}

func TestDispatchLockContentionRefusesStart(t *testing.T) {
	r, s := testRunner(t, "")
	if err := s.TaskStatus("T-0001", "todo", ""); err != nil {
		t.Fatal(err)
	}
	lock, err := r.lockErr("dispatch", false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = r.Start("T-0001"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "another start") {
		t.Fatalf("contention: %v", err)
	}
}
