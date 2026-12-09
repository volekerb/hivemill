package hm

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mergedPRURL = "https://github.com/zz-test/www/pull/1"

// mergedPRFixture is a working run whose PR (a fake gh) is in the given state, with findings written.
func mergedPRFixture(t *testing.T, state string) (*Runner, *SQLite, *Run, *int) {
	t.Helper()
	r, s := testRunner(t, "claude-task-t-0001")
	prompts := 0
	gh := r.Tools.GH
	r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			return 0, fmt.Sprintf(`{"number":1,"state":%q,"headRefOid":%q,"mergedAt":"2026-12-09T10:00:00Z","url":%q}`,
				state, strings.Repeat("a", 40), mergedPRURL), ""
		}
		return gh(dir, args...)
	}
	send := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if len(args) > 0 && args[0] == "send" {
			prompts++
			return 0, "", ""
		}
		return send(args...)
	}
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: t.TempDir(),
		Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Working, Round: 2, PRURL: mergedPRURL}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(run.Worktree, ".hivemill"), 0o755)
	_ = os.WriteFile(filepath.Join(run.Worktree, ".hivemill", "findings.json"), []byte(`{"findings": []}`), 0o600)
	return r, s, run, &prompts
}

// A run whose PR merged outside the runner records the task done and starts no round.
func TestMergedPRNoNewRound(t *testing.T) {
	r, s, run, prompts := mergedPRFixture(t, "MERGED")
	r.resume(run, "fix this")
	got, _ := s.Run("T-0001")
	if got.State != Merged || got.Outcome != "merged" || got.Round != 2 || *prompts != 0 {
		t.Errorf("state %s outcome %s round %d prompts %d", got.State, got.Outcome, got.Round, *prompts)
	}
}

// A PR that is still open starts the round as before.
func TestOpenPRStartsRound(t *testing.T) {
	r, _, run, prompts := mergedPRFixture(t, "OPEN")
	r.resume(run, "fix this")
	if run.State != Working || run.Round != 3 || *prompts != 1 {
		t.Errorf("state %s round %d prompts %d", run.State, run.Round, *prompts)
	}
}

// The gate on a MERGED PR ends the run as done and gives the session no block.
func TestGateMergedPRRecordsDone(t *testing.T) {
	r, s, _, _ := mergedPRFixture(t, "MERGED")
	var out strings.Builder
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &out); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Run("T-0001")
	if got.State != Merged || got.Outcome != "merged" || out.String() != "" {
		t.Errorf("state %s outcome %s out %q", got.State, got.Outcome, out.String())
	}
}

// A CLOSED PR that never merged is still a block.
func TestGateClosedPRStillBlocks(t *testing.T) {
	r, s, _, _ := mergedPRFixture(t, "CLOSED")
	var out strings.Builder
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &out); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Run("T-0001")
	if got.State == Merged || !strings.Contains(out.String(), "the PR is CLOSED") {
		t.Errorf("state %s out %q", got.State, out.String())
	}
}

// A merged PR ends the run even before the session wrote findings; an eval run is never marked merged here.
func TestMergedPRNoFindingsAndEval(t *testing.T) {
	r, s, run, _ := mergedPRFixture(t, "MERGED")
	_ = os.Remove(filepath.Join(run.Worktree, ".hivemill", "findings.json"))
	if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Run("T-0001"); got.State != Merged {
		t.Errorf("state %s", got.State)
	}
	r2, _, run2, _ := mergedPRFixture(t, "MERGED")
	run2.Eval = true
	if r2.mergedNoRound(run2) || run2.State == Merged {
		t.Errorf("eval run ended as merged: %s", run2.State)
	}
}
