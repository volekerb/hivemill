package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"factory/go/internal/hm"
)

// A preview never accepts a factory path, peer, bind address or configuration.
// This entry point is safe for session actors because it creates only its own
// fresh state and does not invoke external factory tools.
func cmdObsPreview(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "--preview" {
		fmt.Fprintln(stderr, "usage: hivemill obs --preview (isolated temporary factory; no other options)")
		return 2
	}
	home, err := os.MkdirTemp("", "hivemill-obs-preview-")
	if err != nil {
		fmt.Fprintln(stderr, "hivemill: obs preview:", err)
		return 1
	}
	defer os.RemoveAll(home)
	e := hm.Env{Home: home, UserHome: home, Actor: os.Getenv("FACTORY_AGENT"), AgentSession: os.Getenv("CLAUDECODE") != ""}
	s, err := hm.CreateSQLite(filepath.Join(home, "factory.db"))
	if err != nil {
		fmt.Fprintln(stderr, "hivemill: obs preview:", err)
		return 1
	}
	if err := s.SetCfg("machine_name", "preview"); err != nil {
		s.Close()
		fmt.Fprintln(stderr, "hivemill: obs preview:", err)
		return 1
	}
	if err := s.SetCfg("obs_label", "Temporary preview"); err != nil {
		s.Close()
		fmt.Fprintln(stderr, "hivemill: obs preview:", err)
		return 1
	}
	s.Close()
	r, err := hm.NewRunner(e, io.Discard)
	if err != nil {
		fmt.Fprintln(stderr, "hivemill: obs preview:", err)
		return 1
	}
	defer r.Store.Close()
	const unavailable = "external tools are unavailable in an isolated preview"
	r.Tools = hm.Tools{
		Git: func(string, ...string) (int, string, string) { return 1, "", unavailable },
		GH:  func(string, ...string) (int, string, string) { return 1, "", unavailable },
		HC:  func(...string) (int, string, string) { return 1, "", unavailable },
		Sh:  func(string, time.Duration, []string, ...string) (int, string) { return 1, unavailable },
		Detach: func(string, string, string, []string, ...string) (int, error) {
			return 0, fmt.Errorf("%s", unavailable)
		},
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ready := func(bound string) error {
		_, err := fmt.Fprintf(stdout, "hivemill obs preview: http://%s/ (empty temporary factory; Ctrl-C stops and removes it)\n", bound)
		return err
	}
	if err := r.ServeObsReady(ctx, "127.0.0.1:0", ready); err != nil {
		fmt.Fprintln(stderr, "hivemill: obs preview:", err)
		return 1
	}
	return 0
}
