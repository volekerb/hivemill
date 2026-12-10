package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGuardBlockDistinctResultsAcrossReload(t *testing.T) {
	r, s := testRunner(t, "")
	run := &Run{Task: "T-0001", Agent: "a", State: Working, Worktree: t.TempDir()}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	write := func(id string) {
		t.Helper()
		line := strings.Replace(toolResult(testDenial, true), `"tool_use_id":"t"`, `"tool_use_id":"`+id+`"`, 1)
		if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	var out strings.Builder
	if _, err := r.answerGuardStop(run, HookInput{TranscriptPath: path}, &out); err != nil {
		t.Fatal(err)
	}
	if !resumed(out.String()) || run.GuardBlocks != 1 {
		t.Fatalf("first: %+v %s", run, &out)
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	run, _ = s.Run(run.Task)
	out.Reset()
	r.answerGuardStop(run, HookInput{TranscriptPath: path}, &out)
	if out.Len() != 0 || run.State != Working || run.GuardBlocks != 1 {
		t.Fatal("reloaded observation was counted twice")
	}
	write("second") // same denial text, different actual tool call
	r.answerGuardStop(run, HookInput{TranscriptPath: path}, &out)
	if run.State != Failed || run.GuardBlocks != 2 || run.FailReason != "guard block: "+testDenial {
		t.Fatalf("second: %+v", run)
	}
}

type failedGuardWriter struct{}

func (failedGuardWriter) Write([]byte) (int, error) { return 0, errors.New("closed hook output") }

func TestGuardBlockFailedDeliveryDoesNotConsumeRetry(t *testing.T) {
	r, run, _ := stoppedOn(t, testDenial, true)
	h := HookInput{LastAssistantMessage: testDenial}
	if _, err := r.answerGuardStop(run, h, failedGuardWriter{}); err == nil {
		t.Fatal("expected output failure")
	}
	if run.GuardBlocks != 0 || run.LastGuardBlock != "" {
		t.Fatal("failed hook output counted")
	}
	r.Tools.HC = func(...string) (int, string, string) { return 1, "", "send failed" }
	r.idleWatch(run, []Terminal{{Name: "a", Status: "idle"}})
	if run.GuardBlocks != 0 || run.LastGuardBlock != "" || run.IdleNudges != 0 {
		t.Fatal("failed send counted")
	}
	r.Tools.HC = func(...string) (int, string, string) { return 0, "", "" }
	run.IdleSince = time.Now().Add(-time.Hour).Format(time.RFC3339)
	r.idleWatch(run, []Terminal{{Name: "a", Status: "idle"}})
	if run.GuardBlocks != 1 || run.State != Working {
		t.Fatal("retry did not deliver remedy")
	}
}

func TestGuardBlockIdentitySurvivesTailMovement(t *testing.T) {
	for _, withID := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "session.jsonl")
		line := toolResult(testDenial, true)
		if !withID {
			line = strings.Replace(line, `"tool_use_id":"t",`, "", 1)
		}
		prefix := strings.Repeat("x", int(transcriptTail)) + "\n"
		if err := os.WriteFile(path, []byte(prefix+line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, id, err := lastToolResult(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString(`{"message":{"content":"still blocked"}}` + "\n")
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		_, _, again, err := lastToolResult(path)
		if err != nil || id == "" || again != id {
			t.Fatalf("identity changed: %q %q %v", id, again, err)
		}
	}
}

func TestGuardBlockRequiresActualDenialMarker(t *testing.T) {
	for _, text := range []string{"PreToolUse:Bash hook error: worker-guard crashed", "worker-guard: blocking diagnostic", "Exit 1\nworker-guard: blocked (x)"} {
		if isGuardBlock(text) {
			t.Errorf("not a denial: %s", text)
		}
	}
	for _, text := range []string{"worker-guard(go): blocked (x)", "PreToolUse:Bash hook error: [worker-guard]: worker-guard: blocked (x)"} {
		if !isGuardBlock(text) {
			t.Errorf("missed denial: %s", text)
		}
	}
}

func TestBlockedMdUsesRemoteWorktree(t *testing.T) {
	r, _ := testRunner(t, "")
	run := &Run{Task: "T-0001", Agent: "a", State: Working, Worktree: "/remote/task", Mirror: t.TempDir(), Machine: "w1"}
	called := false
	r.SSH = func(machine, stdin string, timeout time.Duration, command string) (int, string, string) {
		if machine == "w1" && strings.Contains(command, runMarkerVar) {
			return 0, "", "" // the failed run's process reap
		}
		if machine != "w1" || !strings.Contains(command, "/remote/task/.hivemill/blocked.md") {
			t.Fatalf("unexpected read %s %s", machine, command)
		}
		called = true
		return 0, "# cannot finish without a denied action\n", ""
	}
	if !r.failBlocked(run) || !called || run.State != Failed || run.FailReason != "blocked by policy: cannot finish without a denied action" {
		t.Fatalf("remote block not observed: %+v", run)
	}
}

func TestGuardBlockFallbackThenTranscriptIsOneDenial(t *testing.T) {
	r, _ := testRunner(t, "")
	run := &Run{Task: "T-0001", Agent: "a", State: Working, Worktree: t.TempDir()}
	text := "worker-guard(go): blocked (x)"
	var out strings.Builder
	r.answerGuardStop(run, HookInput{LastAssistantMessage: text}, &out)
	if !resumed(out.String()) {
		t.Fatal("native fallback missing")
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(toolResult(text, true)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	r.answerGuardStop(run, HookInput{TranscriptPath: path}, &out)
	if run.State != Working || run.GuardBlocks != 1 || out.Len() != 0 {
		t.Fatal("transcript discovery counted again")
	}
	// Once linked to the real tool result, the next actual call is still distinct.
	line := strings.Replace(toolResult(text, true), `"tool_use_id":"t"`, `"tool_use_id":"next"`, 1)
	if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.answerGuardStop(run, HookInput{TranscriptPath: path}, &out)
	if run.State != Failed || run.GuardBlocks != 2 {
		t.Fatal("new tool call was not counted")
	}
}
