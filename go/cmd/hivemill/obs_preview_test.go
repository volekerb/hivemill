package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestObsPreviewIsolatedForSessionActor(t *testing.T) {
	live, tmp, user := t.TempDir(), t.TempDir(), t.TempDir()
	sentinel := filepath.Join(live, "factory.db")
	if err := os.WriteFile(sentinel, []byte("not a database: must never be opened"), 0600); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	called := filepath.Join(tools, "called")
	for _, name := range []string{"hc", "gh", "git"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\necho called >> '"+called+"'\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "obs", "--preview")
	cmd.Env = []string{runMainEnv + "=1", "PATH=" + tools + ":" + os.Getenv("PATH"), "HOME=" + user, "FACTORY_HOME=" + live, "FACTORY_AGENT=qa-test", "CLAUDECODE=1", "TMPDIR=" + tmp}
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("startup: %v", err)
	}
	var address string
	for _, word := range strings.Fields(line) {
		if strings.HasPrefix(word, "http://127.0.0.1:") {
			address = word
			break
		}
	}
	if address == "" {
		t.Fatalf("no loopback URL: %q", line)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	for _, path := range []string{"", "board", "api/obs/v1/summary"} {
		res, err := client.Get(address + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: status=%d err=%v", path, res.StatusCode, err)
		}
		if path == "api/obs/v1/summary" && !bytes.Contains(body, []byte("Temporary preview")) {
			t.Fatalf("not the isolated factory: %s", body)
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	waited = true
	if err != nil {
		t.Fatalf("shutdown: %v: %s", err, errs.String())
	}
	for _, dir := range []string{tmp, user} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("unexpected state in %s: %v %v", dir, entries, err)
		}
	}
	entries, err := os.ReadDir(live)
	if err != nil || len(entries) != 1 {
		t.Fatalf("live home changed: %v %v", entries, err)
	}
	b, err := os.ReadFile(sentinel)
	if err != nil || string(b) != "not a database: must never be opened" {
		t.Fatalf("live sentinel changed: %q %v", b, err)
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatalf("external factory tool invoked: %v", err)
	}
}

func TestObsPreviewRejectsLiveOptions(t *testing.T) {
	t.Setenv("FACTORY_HOME", filepath.Join(t.TempDir(), "does-not-exist"))
	t.Setenv("FACTORY_AGENT", "qa-test")
	for _, args := range [][]string{
		{"--preview", "--listen", "0.0.0.0"}, {"--preview", "--port", "7461"},
		{"--preview", "--hub", "--peers", "http://127.0.0.1:9"},
		{"pull", "--preview", "--from", "/example"}, {"--preview", "--preview"},
	} {
		var out, errs bytes.Buffer
		code := Main(append([]string{"obs"}, args...), strings.NewReader(""), &out, &errs)
		if code != 2 || out.Len() != 0 {
			t.Errorf("%v: rc=%d out=%q err=%q", args, code, out.String(), errs.String())
		}
	}
}

func TestOrdinaryObsStillRefusesSessionActor(t *testing.T) {
	c, _ := standalone(t)
	t.Setenv("FACTORY_AGENT", "qa-test")
	code, out, errs := c.run("", "obs", "--port", "0")
	if code != 3 || out != "" || !strings.Contains(errs, "owner or the director") {
		t.Fatalf("rc=%d out=%q err=%q", code, out, errs)
	}
}
