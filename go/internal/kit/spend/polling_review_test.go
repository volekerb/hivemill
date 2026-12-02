package spend

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPollingScanCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PollingCalls(ctx, t.TempDir(), []string{"s"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
func TestPollingCorruptGzipIsNotAnEmptyReport(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "s.jsonl.gz"), []byte("broken gzip"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PollingCalls(context.Background(), root, []string{"s"}); err == nil {
		t.Fatal("corruption hidden")
	}
}

func TestBoundedTranscriptLine(t *testing.T) {
	for _, text := range []string{"short\n", strings.Repeat("x", 40)} {
		b, err := readBoundedLine(context.Background(), bufio.NewReaderSize(strings.NewReader(text), 16), 32)
		if len(text) > 32 {
			if err == nil || len(b) != 0 {
				t.Fatal("oversized line was retained")
			}
		} else if err != nil || string(b) != text {
			t.Fatalf("short line: %q %v", b, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readBoundedLine(ctx, bufio.NewReader(strings.NewReader("x")), 32); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
