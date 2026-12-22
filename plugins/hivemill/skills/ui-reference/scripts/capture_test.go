package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicURL(t *testing.T) {
	for _, raw := range []string{"file:///etc/hosts", "http://example.org/demo", "https://localhost/demo", "https://example.localhost/demo", "https://127.0.0.1/demo", "https://[::1]/demo", "https://user:pass@example.org/demo", "https://example.org/demo?token=hidden"} {
		if _, err := publicURL(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	got, err := publicURL("https://x.com/example/status/123?s=20&utm_source=share#video")
	if err != nil || got != "https://x.com/example/status/123" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestBlockedAndNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "blocked")
	t.Setenv("PATH", dir)
	if err := capture("missing.mp4", out, "test", 2); err == nil {
		t.Fatal("missing dependency succeeded")
	}
	b, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err = json.Unmarshal(b, &m); err != nil || m.Status != "blocked" || !strings.Contains(m.Reason, "missing dependency") {
		t.Fatalf("bad manifest %s", b)
	}
	if err = capture("missing.mp4", out, "changed", 2); err == nil {
		t.Fatal("overwrote pack")
	}
	after, _ := os.ReadFile(filepath.Join(out, "manifest.json"))
	if string(after) != string(b) {
		t.Fatal("existing pack changed")
	}
	if err = capture("missing.mp4", filepath.Join(dir, "invalid"), "test", 1000); err == nil {
		t.Fatal("unbounded frames")
	}
}

func TestCaptureSyntheticVideo(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("optional media tool absent:", name)
		}
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "demo with spaces.mp4")
	if _, err := run(dir, 30, "ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x240:rate=10", "-t", "2", "-c:v", "mpeg4", input); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "pack with spaces")
	if err := capture(input, out, "task inspection", 4); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(out, "manifest.json"))
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.Status != "captured" || len(m.Frames) != 4 || m.Duration != 2 || len(m.ReferenceID) != 71 {
		t.Fatalf("bad metadata: %+v", m)
	}
	for i, f := range m.Frames {
		if f.At != float64(i)/2 {
			t.Fatalf("bad timestamp %+v", f)
		}
		if st, err := os.Stat(filepath.Join(out, f.File)); err != nil || st.Size() == 0 {
			t.Fatal("missing frame", f)
		}
	}
	for _, name := range []string{"source.media", "probe.json", "contact-sheet.jpg", "evidence.md", "analysis.json"} {
		if st, err := os.Stat(filepath.Join(out, name)); err != nil || st.Size() == 0 {
			t.Fatal("missing artifact", name)
		}
	}
	b, _ = os.ReadFile(filepath.Join(out, "analysis.json"))
	var a map[string]any
	if err := json.Unmarshal(b, &a); err != nil || a["status"] != "pending_review" {
		t.Fatalf("claimed analysis: %s", b)
	}
}
