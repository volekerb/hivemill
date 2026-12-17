package spend

import (
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSessionCostsCompleteIncludesChildrenAndDeduplicates(t *testing.T) {
	root := t.TempDir()
	parent := entry(req{id: "parent", model: "claude-sonnet-5-5", at: t0, in: 10, out: 20, read: 100, write: 30, write1h: 10})
	writeSession(t, root, "project", "session", parent, parent)
	writeSession(t, root, "project/session/subagents", "agent-child", entry(req{id: "child", model: "claude-sonnet-5-5", at: t0, in: 1, out: 2}))
	p := writeSession(t, root, "project/session/subagents/workflows/run", "agent-flow", entry(req{id: "flow", model: "claude-sonnet-5-5", at: t0, out: 3}))
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(p + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	if _, err := z.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	writeSession(t, root, "project", "unrelated", "broken unrelated JSON")
	got, err := SessionCostsComplete(context.Background(), root, []string{"session"})
	if err != nil {
		t.Fatal(err)
	}
	b := got["session"]
	if b.Requests != 3 || b.Input != 11 || b.Output != 25 || b.CacheRead != 100 || b.CacheWrite != 30 || b.WorkflowAgents != 1 {
		t.Fatalf("wrong aggregation: %+v", b)
	}
	if !reflect.DeepEqual(got, SessionCosts(root, []string{"session"})) {
		t.Fatal("strict and report totals differ")
	}
}

func TestSessionCostsCompleteRejectsPartialResults(t *testing.T) {
	for _, bad := range []string{"{unfinished", `{"message":{"usage":{},"model":"model"}}`, `{"timestamp":"invalid","message":{"usage":{}}}`} {
		t.Run(bad, func(t *testing.T) {
			root := t.TempDir()
			writeSession(t, root, "project", "session", entry(req{id: "good", model: "claude-sonnet-5-5", at: t0, in: 10}), bad)
			got, err := SessionCostsComplete(context.Background(), root, []string{"session"})
			if err == nil || got != nil {
				t.Fatalf("partial totals accepted: %v %v", got, err)
			}
			if SessionCosts(root, []string{"session"})["session"].Input != 10 {
				t.Fatal("lenient report changed")
			}
		})
	}
}

func TestSessionCostsCompleteMissingAndEmpty(t *testing.T) {
	root := t.TempDir()
	writeSession(t, root, "project", "empty")
	got, err := SessionCostsComplete(context.Background(), root, []string{"empty"})
	if err != nil || got["empty"].Requests != 0 || len(got) != 1 {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, dir := range []string{root, filepath.Join(root, "missing")} {
		got, err := SessionCostsComplete(context.Background(), dir, []string{"absent"})
		if err == nil || got != nil {
			t.Fatalf("missing accepted: %v %v", got, err)
		}
	}
	got, err = SessionCostsComplete(context.Background(), filepath.Join(root, "missing"), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("no sessions should need no files: %v %v", got, err)
	}
	p := filepath.Join(root, "project", "linked.jsonl")
	if err := os.Symlink(filepath.Join(root, "project", "empty.jsonl"), p); err != nil {
		t.Fatal(err)
	}
	if got, err := SessionCostsComplete(context.Background(), root, []string{"linked"}); err == nil || got != nil {
		t.Fatal("symlink counted")
	}
}

func TestSessionCostsCompleteCorruptGzip(t *testing.T) {
	for _, header := range []bool{true, false} {
		t.Run(map[bool]string{true: "header", false: "trailer"}[header], func(t *testing.T) {
			root := t.TempDir()
			p := writeSession(t, root, "project", "session") + ".gz"
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			z := gzip.NewWriter(f)
			if _, err := z.Write([]byte(entry(req{id: "good", model: "claude-sonnet-5-5", at: t0, in: 10}) + "\n")); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if header {
				raw[0] ^= 0xff
			} else {
				raw[len(raw)-8] ^= 0xff
			}
			if err := os.WriteFile(p, raw, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := SessionCostsComplete(context.Background(), root, []string{"session"})
			if err == nil || got != nil {
				t.Fatalf("corrupt gzip accepted: %v %v", got, err)
			}
		})
	}
}

func TestSessionCostsCompleteCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := SessionCostsComplete(ctx, t.TempDir(), []string{"session"})
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("cancel: %v %v", got, err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	p := writeSession(t, t.TempDir(), "project", "session", entry(req{id: "first", model: "claude-sonnet-5-5", at: t0, in: 1}), entry(req{id: "second", model: "claude-sonnet-5-5", at: t0, in: 1}))
	count := 0
	err = readFileContext(ctx, p, nil, func(Request) { count++; cancel() }, nil, map[string]bool{}, true)
	if !errors.Is(err, context.Canceled) || count != 1 {
		t.Fatalf("mid-scan cancellation: count=%d err=%v", count, err)
	}
	if err := readFileContext(context.Background(), filepath.Join(t.TempDir(), "absent"), nil, func(Request) {}, nil, map[string]bool{}, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open error lost: %v", err)
	}
}

// Streaming chunks often repeat the same model response with a later output
// count. A new transcript scan must charge the final count once.
func TestSessionCostsCompleteReconcilesStreamingUsage(t *testing.T) {
	root := t.TempDir()
	q := req{id: "message", model: "claude-sonnet-5-5", at: t0, in: 30, out: 4}
	early := entry(q)
	q.out = 24
	final := entry(q)
	writeSession(t, root, "project", "coder", early, final, early)
	writeSession(t, root, "project/coder/subagents", "agent-copy", early)
	got, err := SessionCostsComplete(context.Background(), root, []string{"coder"})
	if err != nil {
		t.Fatal(err)
	}
	if b := got["coder"]; b.Requests != 1 || b.Input != 30 || b.Output != 24 {
		t.Fatalf("stream cost: %+v", b)
	}
}
