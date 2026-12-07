package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleaseOutputRedactsAcrossChunks(t *testing.T) {
	t.Setenv("HIVEMILL_REDACT_VALUES", "secret-value")
	var lines []string
	w := releaseOutput{emit: func(s string) { lines = append(lines, s) }}
	// Construct synthetic PEM delimiters without embedding a key marker in source.
	marker := func(edge string) string { return "-----" + edge + " PRIVATE KEY-----" }
	text := "progress secret-value " + releaseJWT + "\n" + marker("BEGIN") + "\nPRIVATE-CONTENT\n" + marker("END") + "\nfinished\n"
	for i := range []byte(text) {
		_, _ = w.Write([]byte{text[i]})
	}
	if err := w.finish(); err != nil {
		t.Fatal(err)
	}
	log := strings.Join(lines, "\n")
	for _, secret := range []string{"secret-value", releaseJWT, "PRIVATE-CONTENT", "BEGIN PRIVATE"} {
		if strings.Contains(log, secret) {
			t.Fatalf("leaked %q", secret)
		}
	}
	if !strings.Contains(log, "progress [REDACTED]") || !strings.Contains(log, "finished") {
		t.Fatalf("missing progress: %s", log)
	}
}

func TestReleaseOutputBoundsAndRejectsLongLine(t *testing.T) {
	var tail releaseTail
	_, _ = tail.Write([]byte(strings.Repeat("a", releaseOutputLimit*2)))
	_, _ = tail.Write([]byte("end"))
	if len(tail.String()) != releaseOutputLimit || !strings.HasSuffix(tail.String(), "end") {
		t.Fatal("unbounded or incorrect tail")
	}
	cancelled := false
	var log []string
	w := releaseOutput{cancel: func() { cancelled = true }, emit: func(s string) { log = append(log, s) }}
	for i := 0; i < releaseLineLimit+1; i++ {
		_, _ = w.Write([]byte("x"))
	}
	_, _ = w.Write([]byte("secret suffix\n"))
	if w.finish() == nil || !cancelled || len(log) != 0 || len(w.pending) != 0 {
		t.Fatal("long line was not rejected without disclosure")
	}
}

func TestReleaseOutputVisibleBeforeCommandEnds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pgid := filepath.Join(dir, "pgid")
	seen := make(chan string, 10)
	done := make(chan int, 1)
	go func() {
		rc, _, _ := runReleaseCmd(time.Minute, dir, os.Environ(), []string{"sh", "-c", "echo progress; exec sleep 60"}, pgid, func(s string) error { seen <- s; return nil })
		done <- rc
	}()
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(dir, "stop-requested"), []byte("stop"), 0600) })
	select {
	case line := <-seen:
		if line != "progress" {
			t.Fatalf("unexpected line %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("output was buffered until process exit")
	}
	select {
	case rc := <-done:
		t.Fatalf("command ended before streaming assertion: %d", rc)
	default:
	}
	if err := os.WriteFile(filepath.Join(dir, "stop-requested"), []byte("stop"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case rc := <-done:
		if rc != 143 {
			t.Fatalf("stop rc %d", rc)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("command did not stop")
	}
}

func TestReleaseOutputOmitsUnterminatedSecret(t *testing.T) {
	var log []string
	w := releaseOutput{emit: func(s string) { log = append(log, s) }}
	_, _ = w.Write([]byte("eyJpartialcredential"))
	if err := w.finish(); err != nil {
		t.Fatal(err)
	}
	if len(log) != 1 || log[0] != "[unterminated output line omitted]" {
		t.Fatalf("published partial credential: %v", log)
	}
}

func TestReleaseOutputSinkFailureStopsCommand(t *testing.T) {
	dir := t.TempDir()
	started := time.Now()
	rc, _, stderr := runReleaseCmd(10*time.Second, dir, os.Environ(), []string{"sh", "-c", "echo progress; exec sleep 60"}, filepath.Join(dir, "pgid"), func(string) error { return fmt.Errorf("sink failed") })
	if rc != 127 || !strings.Contains(stderr, "log write failed") || strings.Contains(stderr, "stopped by owner") {
		t.Fatalf("rc=%d stderr=%s", rc, stderr)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("log failure did not cancel promptly")
	}
}
