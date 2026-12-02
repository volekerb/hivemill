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
