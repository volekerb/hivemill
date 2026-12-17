package hm

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rejectedFake is a run on real git whose judge just rejected the PR over its body: the session is back at work and the
// head it was rejected on has a passing gate record.
type rejectedFake struct {
	*t3Fixture
	title, body string
	head        string
	judges      int
	prompts     []string
}

const rejectAgent = "claude-task-t-0001"

func rejectedBody(evidence string) string {
	return "## Summary\nzz\n\n## Why\nzz\n\n## Changes\nzz\n\n## Test evidence\n`go test ./...` -> ok\n" + evidence +
		"\n\n## Risk / rollback\nzz\n\n<details>\n\n## Acceptance walk\n\n1. x: passed\n\n</details>\n"
}

func rejected(t *testing.T) *rejectedFake { t.Helper(); return rejectedAfter(t, nil) }

// rejectedAfter is rejected with the run changed by before ahead of the REJECT.
func rejectedAfter(t *testing.T, before func(*rejectedFake)) *rejectedFake {
	t.Helper()
	f := &rejectedFake{t3Fixture: gatedOn(t, Judging), title: "T-0001: zz change", body: rejectedBody("")}
	f.head = f.run.Head
	gh := f.r.Tools.GH
	f.r.Tools.GH = func(in string, args ...string) (int, string, string) {
		rc, out, errs := gh(in, args...)
		if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			m := map[string]any{}
			_ = json.Unmarshal([]byte(out), &m)
			m["title"], m["body"] = f.title, f.body
			b, _ := json.Marshal(m)
			out = string(b)
		}
		return rc, out, errs
	}
	trustFixtureHome(t, f.r.Env)
	hc := &fakeHC{}
	f.r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "run":
			f.judges++
			hc.terms = []Terminal{{Name: flagValues(args, "--name")[0], State: "live", Agent: "claude-code", Status: "idle"}}
		case "send":
			f.prompts = append(f.prompts, args[2])
		}
		return hc.hc(args...)
	}
	dir := filepath.Join(f.r.Env.Home, "roles", "hivemill")
	for _, d := range []string{dir, filepath.Join(f.run.Worktree, ".hivemill")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(dir, "task-judge.json.in"), filepath.Join(dir, "task-judge.md"), filepath.Join(f.run.Worktree, ".hivemill", "findings.json")} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.db.Exec(`UPDATE tasks SET pr_url=? WHERE id=?`, f.run.PRURL, "T-0001"); err != nil {
		t.Fatal(err)
	}
	f.run.Agent, f.run.Judges = rejectAgent, []string{"claude-task-judge-t-0001-r1"}
	if before != nil {
		before(f)
	}
	// This fixture represents the files present at its successful gate.
	var observed bool
	f.run.LastGate.WorktreeDigest, observed = f.r.at(f.run).treeDigest(f.run.Worktree)
	if !observed {
		t.Fatal("could not snapshot the passing gate's worktree")
	}
	putRuns(t, f.s, f.run)
	f.verdict(t, VerdictReject)
	f.advance(t)
	if f.run.State != Working || f.run.Round != 2 || len(f.prompts) != 1 || f.run.RejectedHead != f.head {
		t.Fatalf("after the REJECT: %s round %d (%s), rejected head %q, prompts %v",
			f.run.State, f.run.Round, f.run.FailReason, f.run.RejectedHead, f.prompts)
	}
	return f
}

func (f *rejectedFake) reload(t *testing.T) {
	t.Helper()
	run, err := f.s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	f.run = run
}

func (f *rejectedFake) advance(t *testing.T) {
	t.Helper()
	if _, err := f.r.Advance("T-0001", nil, false); err != nil {
		t.Fatal(err)
	}
	f.reload(t)
}

// verdict is the Stop hook of the run's current judge.
func (f *rejectedFake) verdict(t *testing.T, verdict string) {
	t.Helper()
	f.reload(t)
	f.r.Env.Actor = f.run.Judges[len(f.run.Judges)-1]
	msg := "```json\n{\"verdict\": \"" + verdict + "\", \"reasons\": [\"zz the body lacks an evidence link\"], " +
		"\"criteria_assessed\": [{\"id\": 1, \"proven\": true}], \"changes\": [{\"change\": \"x\", \"criterion\": \"x\"}]}\n```"
	in, _ := json.Marshal(map[string]string{"last_assistant_message": msg, "session_id": "zz-judge"})
	var out bytes.Buffer
	if err := f.r.JudgeHook(bytes.NewReader(in), &out); err != nil || out.Len() != 0 {
		t.Fatalf("judge hook: %v %q", err, out.String())
	}
	f.reload(t)
}

// stop is the Stop hook of the task session.
func (f *rejectedFake) stop(t *testing.T) string {
	t.Helper()
	f.r.Env.Actor = rejectAgent
	var out bytes.Buffer
	if err := f.r.GateHook(strings.NewReader(`{"session_id":"zz-task"}`), &out); err != nil {
		t.Fatal(err)
	}
	f.reload(t)
	return out.String()
}

// toJudge advances a gated run until its judge starts: green checks have to settle first.
func (f *rejectedFake) toJudge(t *testing.T) {
	t.Helper()
	for range 3 {
		f.advance(t)
		if f.run.State != Gated {
			break
		}
		if f.run.CI != nil {
			f.run.CI.Polled -= 600
			if f.run.CI.Green != 0 {
				f.run.CI.Green -= 600
			}
			putRuns(t, f.s, f.run)
		}
	}
	if f.run.State != Judging || f.judges != 1 || f.run.JudgeHead != f.head {
		t.Fatalf("no new judge: %s (%s %s), judges %d, judge head %q", f.run.State, f.run.FailReason, f.run.MergeHold, f.judges, f.run.JudgeHead)
	}
}

func TestBodyOnlyFixAfterRejectIsJudgedAgain(t *testing.T) {
	f := rejected(t)
	f.body = rejectedBody("evidence: zz link")
	if out := f.stop(t); out != "" {
		t.Fatalf("blocked: %s", out)
	}
	if f.run.State != Gated || f.run.Head != f.head || f.run.RejectedHead != "" || len(f.events(t, "gate.passed")) != 1 {
		t.Fatalf("after the stop: %s head %q (%s)", f.run.State, f.run.Head, f.run.FailReason)
	}
	f.toJudge(t)
	f.verdict(t, VerdictMerge)
	if v, ok, _ := f.s.LaneVerdict("T-0001", f.head); f.run.State != Judged || !ok || v != "pass" {
		t.Fatalf("new verdict on the same head: %s, lane %q %v", f.run.State, v, ok)
	}
}

func TestBodyOnlyTreeDigestRequiresReadableContents(t *testing.T) {
	f := rejected(t)
	if err := os.WriteFile(filepath.Join(f.run.Worktree, "zz.out"), []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing-target", filepath.Join(f.run.Worktree, "zz-link")); err != nil {
		t.Fatal(err)
	}
	// One unreadable path must not make all other untracked contents disappear
	// from the identity used to reuse a passed gate.
	if digest, ok := f.r.at(f.run).treeDigest(f.run.Worktree); ok {
		t.Fatalf("unhashable contents were accepted as a stable tree: %q", digest)
	}
}

func TestBodyOnlyRejudgeRequiresGateTimeFiles(t *testing.T) {
	for _, kind := range []string{"legacy record", "changed after gate"} {
		t.Run(kind, func(t *testing.T) {
			f := gatedOn(t, Judged)
			var sent string
			f.r.Tools.HC = func(args ...string) (int, string, string) {
				if args[0] == "send" {
					sent = args[2]
				}
				return 0, `{"terminals":[]}`, ""
			}
			if kind == "changed after gate" {
				var ok bool
				f.run.LastGate.WorktreeDigest, ok = f.r.at(f.run).treeDigest(f.run.Worktree)
				if !ok {
					t.Fatal("could not snapshot the gate")
				}
				if err := os.WriteFile(filepath.Join(f.run.Worktree, "zz-after-gate.go"), []byte("package zz\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f.run.Verdicts = []Verdict{{Verdict: VerdictReject, Reasons: []string{"zz body"}}}
			f.r.judged(f.run)
			if f.run.RejectedHead != "" || sent == "" || strings.Contains(sent, "title or body") {
				t.Fatalf("unverified gate-time files permitted reuse: %q %q", f.run.RejectedHead, sent)
			}
		})
	}
}

func TestBodyOnlyTreeDigestTracksUntrackedIdentity(t *testing.T) {
	for _, kind := range []string{"mode", "symlink target"} {
		t.Run(kind, func(t *testing.T) {
			f := rejected(t)
			file := filepath.Join(f.run.Worktree, "zz.out")
			if err := os.WriteFile(file, []byte("same contents\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(f.run.Worktree, "zz-link")
			if kind == "symlink target" {
				if err := os.WriteFile(filepath.Join(f.run.Worktree, "zz-other.out"), []byte("same contents\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("zz.out", link); err != nil {
					t.Fatal(err)
				}
			}
			before, ok := f.r.at(f.run).treeDigest(f.run.Worktree)
			if !ok {
				t.Fatal("could not read initial tree")
			}
			if kind == "mode" {
				if err := os.Chmod(file, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("zz-other.out", link); err != nil {
					t.Fatal(err)
				}
			}
			if after, ok := f.r.at(f.run).treeDigest(f.run.Worktree); ok && after == before {
				t.Fatalf("changed %s reused the old tree identity", kind)
			}
		})
	}
}

// a session that went idle without a Stop hook result is judged again too; a lost one may have died mid-fix, so it is
// resumed and its own stop decides
func TestBodyOnlyFixOfAFinishedSession(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		f := rejected(t)
		f.title = "T-0001: zz change, with evidence"
		stall(f.r, f.run)
		if f.run.State != Gated || f.run.Head != f.head {
			t.Fatalf("%s (%s)", f.run.State, f.run.FailReason)
		}
	})
	t.Run("exited", func(t *testing.T) {
		f := rejected(t)
		f.body = rejectedBody("evidence: zz link")
		if _, err := f.r.Advance("T-0001", nil, true); err != nil {
			t.Fatal(err)
		}
		f.reload(t)
		if f.run.State != Working || f.run.RejectedHead != f.head {
			t.Fatalf("a lost session was judged instead of resumed: %s (%s) %v", f.run.State, f.run.FailReason, f.run.History)
		}
		f.stop(t)
		if f.run.State != Gated || f.run.Head != f.head {
			t.Fatalf("the resumed session's stop: %s (%s)", f.run.State, f.run.FailReason)
		}
	})
}

func TestBodyOnlyRejudgeKeepsTheChecks(t *testing.T) {
	t.Run("same text", func(t *testing.T) {
		f := rejected(t)
		f.stop(t)
		if f.run.State != Working || len(f.events(t, "gate.deferred")) != 1 {
			t.Fatalf("an unchanged submission got a new judge: %s", f.run.State)
		}
	})
	t.Run("bad body", func(t *testing.T) {
		f := rejected(t)
		f.body = "zz"
		if out := f.stop(t); !strings.Contains(out, `"block"`) || !strings.Contains(out, "body:") {
			t.Fatalf("not blocked: %q", out)
		} else if !strings.Contains(out, "hivemill pr body --body -") {
			t.Fatalf("the block does not name the route to fix the body: %q", out)
		}
		if f.run.State != Working || f.run.GateBlocks != 1 {
			t.Fatalf("%s, %d blocks", f.run.State, f.run.GateBlocks)
		}
	})
	t.Run("private term", func(t *testing.T) {
		f := rejected(t)
		if err := f.s.SetFactoryCfg("public_text_repos", f.run.Repo); err != nil {
			t.Fatal(err)
		}
		f.body = rejectedBody("zz-private-term")
		if out := f.stop(t); !strings.Contains(out, "public-text:") || f.run.State != Working {
			t.Fatalf("%s: %q", f.run.State, out)
		}
	})
	t.Run("untracked file", func(t *testing.T) {
		f := rejected(t)
		f.body = rejectedBody("evidence: zz link")
		if err := os.WriteFile(filepath.Join(f.run.Worktree, "zz_test.go"), []byte("package zz\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.stop(t)
		if f.run.State != Working {
			t.Fatalf("judged with an uncommitted new file: %s", f.run.State)
		}
	})
	t.Run("new file in an untracked folder from before the REJECT", func(t *testing.T) {
		dir := ""
		f := rejectedAfter(t, func(f *rejectedFake) {
			dir = filepath.Join(f.run.Worktree, "zz")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "a.out"), []byte("zz\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		f.body = rejectedBody("evidence: zz link")
		if err := os.WriteFile(filepath.Join(dir, "a.out"), []byte("zz edited\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fix.go"), []byte("package zz\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.stop(t)
		if f.run.State != Working {
			t.Fatalf("judged with uncommitted files in an untracked folder: %s", f.run.State)
		}
	})
	t.Run("untracked file from before the REJECT", func(t *testing.T) {
		f := rejectedAfter(t, func(f *rejectedFake) {
			if err := os.WriteFile(filepath.Join(f.run.Worktree, "zz.out"), []byte("zz\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		f.body = rejectedBody("evidence: zz link")
		if out := f.stop(t); out != "" || f.run.State != Gated {
			t.Fatalf("a file the passed gate had blocked the promised re-judge: %s %q", f.run.State, out)
		}
	})
	t.Run("a PR read that fails is undecided", func(t *testing.T) {
		f := rejected(t)
		f.body = rejectedBody("evidence: zz link")
		gh := f.r.Tools.GH
		f.r.Tools.GH = func(in string, args ...string) (int, string, string) {
			if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
				return 1, "", "zz rate limit"
			}
			return gh(in, args...)
		}
		f.run.IdleSince = time.Now().Add(-time.Hour).Format(time.RFC3339)
		f.r.idleWatch(f.run, []Terminal{{Name: f.run.Agent, Status: "idle"}})
		if f.run.State != Working || len(f.prompts) != 2 || !strings.Contains(f.prompts[1], "could not yet decide") || strings.Contains(f.prompts[1], "make no commit") {
			t.Fatalf("a failed read was not undecided: %s (%s) %v", f.run.State, f.run.FailReason, f.prompts)
		}
	})
	t.Run("body file under .hivemill", func(t *testing.T) {
		f := rejected(t)
		f.body = rejectedBody("evidence: zz link")
		if err := os.WriteFile(filepath.Join(f.run.Worktree, ".hivemill", "pr-body.md"), []byte(f.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if out := f.stop(t); out != "" || f.run.State != Gated {
			t.Fatalf("the body file where the prompt puts it blocked the re-judge: %s %q", f.run.State, out)
		}
	})
	t.Run("idle with a bad body after a nudge of an earlier round", func(t *testing.T) {
		f := rejectedAfter(t, func(f *rejectedFake) { f.run.IdleNudges = 1 })
		if f.run.IdleNudges != 0 {
			t.Fatalf("a nudge of round 1 would fail round 2 at its first idle: %d nudges", f.run.IdleNudges)
		}
		f.body = "zz"
		f.run.IdleSince = time.Now().Add(-time.Hour).Format(time.RFC3339)
		f.r.idleWatch(f.run, []Terminal{{Name: f.run.Agent, Status: "idle"}})
		if f.run.State != Working || len(f.prompts) != 2 || !strings.Contains(f.prompts[1], "body:") {
			t.Fatalf("no nudge with the failing check: %s (%s) %v", f.run.State, f.run.FailReason, f.prompts)
		}
	})
	t.Run("stop right after a transcript write", func(t *testing.T) {
		f := rejected(t)
		dir := filepath.Join(f.r.Env.UserHome, ".claude", "projects", "zz")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "zz-task.jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.body = rejectedBody("evidence: zz link")
		f.stop(t)
		if f.run.State != Gated {
			t.Fatalf("the stop's own write read as busy: %s", f.run.State)
		}
	})
	t.Run("the old CI wait ends", func(t *testing.T) {
		f := rejected(t)
		f.run.CI = &CIWait{Head: f.head, Since: 1, Green: 1, Alerted: true}
		f.body = rejectedBody("evidence: zz link")
		f.stop(t)
		if f.run.State != Gated || f.run.CI != nil {
			t.Fatalf("the new judge round kept the old CI wait: %s %+v", f.run.State, f.run.CI)
		}
	})
	t.Run("idle with a bad body", func(t *testing.T) {
		f := rejected(t)
		f.body = "zz"
		stall(f.r, f.run)
		if f.run.State != Failed || !strings.Contains(f.run.FailReason, "body:") {
			t.Fatalf("%s: %q", f.run.State, f.run.FailReason)
		}
	})
	t.Run("no record of the judged head", func(t *testing.T) {
		f := gatedOn(t, Judged)
		var sent string
		f.r.Tools.HC = func(args ...string) (int, string, string) {
			if args[0] == "send" {
				sent = args[2]
			}
			return 0, `{"terminals":[]}`, ""
		}
		f.run.JudgeHead, f.run.Verdicts = strings.Repeat("c", 40), []Verdict{{Verdict: VerdictReject, Reasons: []string{"zz"}}}
		f.r.judged(f.run)
		if f.run.RejectedHead != "" || sent == "" || strings.Contains(sent, "title or body") {
			t.Fatalf("promised a re-judge it cannot do: %q %q", f.run.RejectedHead, sent)
		}
	})
	t.Run("task text changed", func(t *testing.T) {
		f := rejected(t)
		f.body = rejectedBody("evidence: zz link")
		if err := f.s.UpdateTask("T-0001", map[string]any{"acceptance": twoCriteria}); err != nil {
			t.Fatal(err)
		}
		f.stop(t)
		if f.run.State != Working {
			t.Fatalf("the old gate covered a new task text: %s", f.run.State)
		}
	})
}

// A new head never reuses the old record: without findings the stop is deferred, with them the full gate runs.
func TestHeadChangeAfterRejectRunsTheFullGate(t *testing.T) {
	f := rejected(t)
	f.body = rejectedBody("evidence: zz link")
	sh(t, f.run.Worktree, "commit", "-q", "--allow-empty", "-m", "T-0001: zz again")
	f.stop(t)
	stall(f.r, f.run)
	if f.run.State == Gated || len(f.events(t, "gate.passed")) != 0 {
		t.Fatalf("a new head reused the old gate: %s", f.run.State)
	}

	f = rejected(t)
	f.body = rejectedBody("evidence: zz link")
	sh(t, f.run.Worktree, "commit", "-q", "--allow-empty", "-m", "T-0001: zz again")
	if err := os.WriteFile(filepath.Join(f.run.Worktree, ".hivemill", "findings.json"), []byte(`{"findings": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// the full gate refuses what only it checks: no review of this round, no evidence, a head that is not pushed
	if out := f.stop(t); !strings.Contains(out, `"block"`) || !strings.Contains(out, "evidence") || f.run.State != Working {
		t.Fatalf("no full gate: %s %q", f.run.State, out)
	}
}
