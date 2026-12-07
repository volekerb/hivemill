package hm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bgLaunch is the transcript line of a background shell's launch, as Claude Code writes it.
func bgLaunch(id string, at time.Time) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"toolUseResult":{"stdout":"","backgroundTaskId":%q}}`,
		at.UTC().Format(time.RFC3339Nano), id)
}

func agentLaunch(id string, at time.Time) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":%q}}`,
		at.UTC().Format(time.RFC3339Nano), id)
}

// skillLaunch is the record of a skill forked into the background, as /code-review writes it.
func skillLaunch(id string, at time.Time) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"toolUseResult":{"success":true,"commandName":"code-review",`+
		`"status":"forked","background":true,"agentId":%q,"result":""}}`, at.UTC().Format(time.RFC3339Nano), id)
}

func monitorLaunch(id string, at time.Time) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"toolUseResult":{"taskId":%q,"timeoutMs":3600000}}`,
		at.UTC().Format(time.RFC3339Nano), id)
}

func bgNotice(id, status string) string {
	return fmt.Sprintf(`<task-notification>\n<task-id>%s</task-id>\n<status>%s</status>\n</task-notification>`, id, status)
}

func bgDone(id, status string) string {
	return fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","content":"%s"}`, bgNotice(id, status))
}

// transcriptRun is a runner and a working run whose task session's transcript holds lines and was last written at.
func transcriptRun(t *testing.T, at time.Time, lines ...string) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s := testRunner(t, "")
	noOpenPR(r)
	_ = s.AddSession(Session{SID: "sid-b", Task: "T-0001", Role: "task", Agent: "a", Started: nowISO()})
	p := filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "sid-b.jsonl")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
	return r, s, &Run{Task: "T-0001", Project: "www", Agent: "a", State: Working}
}

// stalledOn runs one idleWatch pass, one idle spell from "stalled", over a transcript last written an hour ago.
// gateTimeout 0 leaves the project's default.
func stalledOn(t *testing.T, gateTimeout int, lines ...string) *Run {
	t.Helper()
	r, s, run := transcriptRun(t, time.Now().Add(-time.Hour), lines...)
	if gateTimeout > 0 { // the old factory's projects table has no gate columns
		for _, q := range []string{
			`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
			fmt.Sprintf(`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT %d`, gateTimeout),
		} {
			if _, err := s.db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	stall(r, run)
	return run
}

func wantBusy(t *testing.T, name string, run *Run) {
	t.Helper()
	if run.State != Working || run.IdleSince != "" || run.IdleNudges != 1 {
		t.Errorf("%s: run %s idle %q nudges %d (%s)", name, run.State, run.IdleSince, run.IdleNudges, run.FailReason)
	}
}

func TestStallSkipsRunningBackgroundTask(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-20 * time.Minute)
	for name, lines := range map[string][]string{
		"shell":                {bgLaunch("b1", at)},
		"agent":                {agentLaunch("a1", at)},
		"monitor":              {monitorLaunch("m1", at)},
		"forked skill":         {skillLaunch("a1", at)},
		"running notification": {bgLaunch("b1", at), bgDone("b1", "running")},
		"spaced async fields":  {strings.ReplaceAll(agentLaunch("a1", at), "\":", "\": ")},
		"one of two done":      {bgLaunch("b1", at), agentLaunch("a1", at), bgDone("b1", "completed")},
		"news without a status": {bgLaunch("b1", at),
			`{"type":"queue-operation","content":"<task-notification>\n<task-id>b1</task-id>\n</task-notification>"}`},
		"a notification quoted in a tool result": {bgLaunch("b1", at),
			fmt.Sprintf(`{"type":"user","toolUseResult":{"stdout":"%s"}}`, bgNotice("b1", "completed"))},
	} {
		wantBusy(t, name, stalledOn(t, 0, lines...))
	}

	// a clone-mode session's transcript is read on its machine, with a real shell here
	for name, c := range map[string]struct {
		line string
		busy bool
	}{"remote running": {bgLaunch("b1", at), true}, "remote without a job": {"{}", false}} {
		r, _, run := transcriptRun(t, time.Now().Add(-time.Hour), c.line)
		home := r.Env.UserHome
		r.SSH = func(_, _ string, _ time.Duration, command string) (int, string, string) {
			cmd := exec.Command("sh", "-c", command)
			cmd.Env = append(os.Environ(), "HOME="+home)
			out, err := cmd.Output()
			if err != nil {
				return 1, string(out), err.Error()
			}
			return 0, string(out), ""
		}
		run.Machine, run.Mirror = "box", "m"
		if got := r.backgroundBusy(run, time.Now().Add(-15*time.Minute)); got != c.busy {
			t.Errorf("%s: busy %v", name, got)
		}
		p := filepath.Join(home, ".claude", "projects", "p", "sid-b.jsonl")
		_ = os.Chtimes(p, time.Now(), time.Now())
		if !r.backgroundBusy(run, time.Now().Add(-15*time.Minute)) {
			t.Errorf("%s: a fresh remote transcript is not busy", name)
		}
	}

	// any recent transcript write counts as busy
	r, _, run := transcriptRun(t, time.Now(), "{}")
	stall(r, run)
	wantBusy(t, "fresh transcript", run)
}

func TestStallFailsAfterBackgroundTaskCompleted(t *testing.T) {
	t.Parallel()
	at := time.Now().Add(-20 * time.Minute)
	for name, lines := range map[string][]string{
		"task output": {bgLaunch("b1", at), `{"type":"user","toolUseResult":{"retrieval_status":"success","task":{"task_id":"b1","status":"completed"}}}`},
		"shell":       {bgLaunch("b1", at), bgDone("b1", "completed")},
		"failed":      {agentLaunch("a1", at), bgDone("a1", "failed")},
		"attachment": {bgLaunch("b1", at), fmt.Sprintf(
			`{"type":"attachment","attachment":{"type":"queued_command","prompt":"%s"}}`, bgNotice("b1", "completed"))},
		"user message": {bgLaunch("b1", at), fmt.Sprintf(
			`{"type":"user","origin":{"kind":"task-notification"},"message":{"content":"%s"}}`, bgNotice("b1", "killed"))},
		"stopped":           {bgLaunch("b1", at), `{"type":"user","toolUseResult":{"task_id":"b1","task_type":"local_bash"}}`},
		"monitor ended":     {monitorLaunch("m1", at), bgDone("m1", "completed")},
		"forked skill":      {skillLaunch("a1", at), bgDone("a1", "completed")},
		"no background job": {"{}"},
	} {
		if run := stalledOn(t, 0, lines...); run.State != Failed {
			t.Errorf("%s: run %s, want failed", name, run.State)
		}
	}
}

func TestStallIgnoresAnEarlierSessionsJob(t *testing.T) {
	r, s, run := transcriptRun(t, time.Now().Add(-time.Hour), bgLaunch("b1", time.Now().Add(-20*time.Minute)))
	later := time.Now().Add(time.Minute).Format(time.RFC3339)
	_ = s.AddSession(Session{SID: "sid-next", Task: "T-0001", Role: "task", Agent: "a", Started: later})
	if stall(r, run); run.State != Failed {
		t.Errorf("run %s, want failed", run.State)
	}
}

func TestStallBackgroundDoesNotDelayAHungGateHook(t *testing.T) {
	r, _, run := transcriptRun(t, time.Now(), bgLaunch("b1", time.Now()))
	run.HookStarted = time.Now().Add(-gateHookTimeout - time.Minute).Format(time.RFC3339)
	if stall(r, run); run.State != Failed || !strings.HasPrefix(run.FailReason, "gate hook timed out") {
		t.Errorf("run %s (%s), want a hung gate hook", run.State, run.FailReason)
	}
}

func TestStallBackgroundCapAtGateTimeout(t *testing.T) {
	launch := bgLaunch("b1", time.Now().Add(-20*time.Minute))
	wantBusy(t, "younger than the gate timeout", stalledOn(t, 1800, launch))
	if run := stalledOn(t, 600, launch); run.State != Failed {
		t.Errorf("a job older than the gate timeout: run %s, want failed", run.State)
	}
	if run := stalledOn(t, 0, bgLaunch("b1", time.Now().Add(-2*time.Hour))); run.State != Failed {
		t.Errorf("a job older than the default gate timeout: run %s, want failed", run.State)
	}
}

func TestBackgroundObservationIsBounded(t *testing.T) {
	r, _, run := transcriptRun(t, time.Now().Add(-time.Hour), strings.Repeat("x", backgroundReadLimit+1))
	if !r.backgroundBusy(run, time.Now().Add(-15*time.Minute)) || run.BackgroundUnknown == "" {
		t.Fatal("oversized transcript was treated as idle")
	}
	run.BackgroundUnknown = time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	r.backgroundBusy(run, time.Now().Add(-15*time.Minute))
	if run.State != Held {
		t.Fatalf("unobservable run remained %s", run.State)
	}
}

func TestBackgroundRemoteObservationFailure(t *testing.T) {
	for _, out := range []string{"", bgLaunch("b1", time.Now()), strings.Repeat("x", backgroundReadLimit+1)} {
		r, _, run := transcriptRun(t, time.Now().Add(-time.Hour), "{}")
		run.Machine, run.Mirror = "box", "m"
		r.SSH = func(_, _ string, _ time.Duration, cmd string) (int, string, string) {
			if !strings.Contains(cmd, "head -c 8388609") {
				t.Fatal("remote output is not bounded")
			}
			return 0, out, ""
		}
		if !r.backgroundBusy(run, time.Now().Add(-15*time.Minute)) || run.BackgroundUnknown == "" {
			t.Fatal("partial remote output was treated as idle")
		}
		r.SSH = func(_, _ string, _ time.Duration, _ string) (int, string, string) { return 0, "observation-end\n", "" }
		if r.backgroundBusy(run, time.Now().Add(-15*time.Minute)) || run.BackgroundUnknown != "" {
			t.Fatal("complete observation did not clear uncertainty")
		}
	}
}
