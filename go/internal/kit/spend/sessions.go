package spend

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// subagentOf reads a transcript's path under the root (split at "/"): a subagent transcript is
// <project>/<session>/subagents/*.jsonl, or <project>/<session>/subagents/workflows/<run>/*.jsonl for a Workflow agent.
func subagentOf(parts []string) (session string, workflow, ok bool) {
	if len(parts) < 4 || parts[2] != "subagents" {
		return "", false, false
	}
	workflow = len(parts) == 6 && parts[3] == "workflows"
	if len(parts) != 4 && !workflow {
		return "", false, false
	}
	return parts[1], workflow, true
}

// SessionCosts is the cost at API prices of each given session id, its subagent and Workflow agent transcripts
// (see subagentOf) included. It reads only those files under root (~/.claude/projects).
func SessionCosts(root string, sessions []string) map[string]Bucket {
	out, _ := sessionCosts(context.Background(), root, sessions, false, false, false)
	return out
}

// MissingTranscript identifies a registered session whose parent file is absent.
type MissingTranscript string

func (e MissingTranscript) Error() string {
	return fmt.Sprintf("session %q has no transcript", string(e))
}

// SessionCostsComplete reads usage and API-price estimates for accounting. Unlike
// SessionCosts, it returns no totals on cancellation, traversal/read errors,
// malformed JSON, oversized lines, or a requested session with no transcript.
// A valid empty transcript is zero usage. Callers must retain previous totals on
// error. This is a local-file scan, not proof that remote usage has been synced.
func SessionCostsComplete(ctx context.Context, root string, sessions []string) (map[string]Bucket, error) {
	return sessionCosts(ctx, root, sessions, true, false, true)
}

// SessionCostsAvailable reads available transcripts with the same error checks
// as SessionCostsComplete. Missing sessions are absent, not zero: observation
// callers can keep their recorded costs or show them as pending.
func SessionCostsAvailable(ctx context.Context, root string, sessions []string) (map[string]Bucket, error) {
	return sessionCosts(ctx, root, sessions, true, false, false)
}

func sessionCosts(ctx context.Context, root string, sessions []string, strict, all, requireAll bool) (map[string]Bucket, error) {
	want := map[string]bool{}
	for _, s := range sessions {
		want[s] = true
	}
	out := map[string]Bucket{}
	seen := map[string]bool{}
	parents := map[string]bool{}
	var billed []Request
	index := map[string]int{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(want) == 0 && !all {
		return out, nil
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if strict && err != nil {
			return err
		}
		if err != nil || d.Type()&fs.ModeSymlink != 0 || d.IsDir() || !isTranscript(path) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		owner := transcriptStem(parts[len(parts)-1])
		session, workflow, sub := subagentOf(parts)
		if sub {
			owner = session
		}
		if !all && !want[owner] {
			return nil
		}
		if requireAll && !sub {
			parents[owner] = true
		}
		b := out[owner]
		b.Key = owner
		if workflow && strings.HasPrefix(parts[len(parts)-1], "agent-") {
			b.WorkflowAgents++
		}
		if strict {
			emit := func(r Request) { b.add(r) }
			if requireAll {
				// A stream can repeat a request with more output in a later
				// record. Resolve the snapshots before pricing, even across
				// transcript copies, keeping a single owner and input charge.
				seen = nil
				emit = func(r Request) {
					if i, ok := index[r.Key]; ok {
						prev := &billed[i]
						prev.Usage.Output = max(prev.Usage.Output, r.Usage.Output)
						return
					}
					r.Session = owner
					index[r.Key] = len(billed)
					billed = append(billed, r)
				}
			}
			if err := readFileContext(ctx, path, nil, emit, nil, seen, true); err != nil {
				return fmt.Errorf("session %q transcript: %w", owner, err)
			}
		} else {
			_ = readFile(path, nil, func(r Request) { b.add(r) }, nil, seen)
		}
		out[owner] = b
		return nil
	})
	if strict {
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if requireAll {
			for _, r := range billed {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				b := out[r.Session]
				b.add(r)
				out[r.Session] = b
			}
			for _, id := range sessions {
				if !parents[id] { // child usage alone cannot attest to the parent session
					return nil, MissingTranscript(id)
				}
			}
		}
	}
	return out, nil
}

// AllSessionCostsComplete scans all local transcripts, including sessions with no
// factory ownership. It has the same failure semantics as SessionCostsComplete.
func AllSessionCostsComplete(ctx context.Context, root string) (map[string]Bucket, error) {
	return sessionCosts(ctx, root, nil, true, true, false)
}
