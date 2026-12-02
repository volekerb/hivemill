package spend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
