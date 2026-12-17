package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func trustFixtureHome(t *testing.T, e Env) {
	t.Helper()
	cfg := fmt.Sprintf(`{"projects":{%q:{"hasTrustDialogAccepted":true}}}`, e.Home)
	if err := os.WriteFile(filepath.Join(e.UserHome, ".claude.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
}

const directoryDialog = "Adding a new directory:\n\n/example/verification\n\nThis session hasn't worked here before. Is this a directory you created or one you trust?\n\nNo, start without it\nYes, add it\n"

func TestDirectoryTrustScreens(t *testing.T) {
	for _, screen := range []string{directoryDialog, "Is this a \x1b[1mdirectory\x1b[0m you created\n or one you trust?", "Adding a new directory:\r\n…\nNo, start without it\n❯ Yes, add it"} {
		if !ShowsTrustPrompt(screen) {
			t.Errorf("missed %q", screen)
		}
	}
	for _, screen := range []string{"Adding a new directory: examples", "No, start without it", "Yes, add it", "Welcome to Claude Code"} {
		if ShowsTrustPrompt(screen) {
			t.Errorf("ordinary output matched %q", screen)
		}
	}
}

func readinessFixture(t *testing.T) (*Runner, *SQLite, *fakeHC, *Run, Launch) {
	t.Helper()
	r, s, f := herdrRunner(t)
	r.Poll = time.Millisecond
	r.ReadyWait = 40 * time.Millisecond
	task := herdrTask(t, s)
	l := Launch{Role: "task", Name: "claude-coder-t-0001-a7", Cwd: t.TempDir(), Model: "claude-sonnet-5-5", Effort: "medium", PromptFile: r.Env.Home + "/roles/hivemill/task.md", Kickoff: "do the work"}
	return r, s, f, task, l
}

func assertNoKickoff(t *testing.T, r *Runner, s *SQLite, f *fakeHC, task string) {
	t.Helper()
	for _, verb := range []string{"send", "keys", "type"} {
		if f.count(verb) != 0 {
			t.Errorf("unexpected hc %s", verb)
		}
	}
	if sessions, err := s.Sessions(task); err != nil || len(sessions) != 0 {
		t.Fatalf("sessions=%v err=%v", sessions, err)
	}
	data, err := os.ReadFile(r.Log.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "prompt.sent") || strings.Contains(string(data), "session.started") {
		t.Errorf("false startup event: %s", data)
	}
}

func TestStartupBlocksUntestedPane(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"directory at shell", ErrTrustPrompt}, {"late dialog", ErrTrustPrompt}, {"placed dialog", ErrTrustPrompt},
		{"shell", ErrSessionNotReady}, {"dead", ErrSessionNotReady}, {"busy", ErrSessionNotReady},
		{"wrong pane", ErrSessionNotReady}, {"list unavailable", ErrSessionNotReady}, {"missing", ErrSessionNotReady},
		{"blank", ErrSessionNotReady}, {"read error", ErrSessionNotReady}, {"late read", ErrSessionNotReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, f, task, l := readinessFixture(t)
			if tc.name == "placed dialog" {
				l.Machine = "w1"
			}
			hc := r.Tools.HC
			reads := 0
			r.Tools.HC = func(a ...string) (int, string, string) {
				if a[0] == "read" {
					reads++
					switch tc.name {
					case "directory at shell", "placed dialog":
						return 0, directoryDialog, ""
					case "late dialog":
						if reads > 1 {
							return 0, directoryDialog, ""
						}
					case "blank":
						return 0, " \x1b[0m\r\n", ""
					case "read error":
						return 1, "Welcome", "read failed"
					case "late read":
						if reads == 2 {
							time.Sleep(2 * r.ReadyWait)
						}
					}
				}
				if a[0] == "ls" && f.count("run") > 0 && tc.name == "list unavailable" {
					return 1, "", "unavailable"
				}
				rc, out, err := hc(a...)
				if a[0] == "run" {
					switch tc.name {
					case "directory at shell", "shell":
						f.terms[0].Agent = "sh"
					case "dead":
						f.terms[0].State = "dead"
					case "busy":
						f.terms[0].Status = "working"
					case "wrong pane":
						f.terms[0].Name = "unrelated"
					case "missing":
						f.terms = nil
					}
				}
				return rc, out, err
			}
			sid, err := r.StartSession(task, l)
			if sid != "" || !errors.Is(err, tc.want) {
				t.Fatalf("session=%q err=%v want %v", sid, err, tc.want)
			}
			if f.count("run") != 1 || f.count("kill") != 1 {
				t.Errorf("expected exactly one launch and cleanup")
			}
			if tc.name == "directory at shell" && reads != 1 {
				t.Errorf("prompt was not handled immediately (%d reads)", reads)
			}
			assertNoKickoff(t, r, s, f, task.Task)
		})
	}
}

func TestStartupUntrustedHomeBeforeSpawn(t *testing.T) {
	for _, doc := range []string{"{}", "{", ""} {
		r, s, f, task, l := readinessFixture(t)
		path := filepath.Join(r.Env.UserHome, ".claude.json")
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.StartSession(task, l); !errors.Is(err, ErrTrustPrompt) || !strings.Contains(err.Error(), r.Env.Home) {
			t.Fatalf("got %v", err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != doc || len(f.calls) > 0 {
			t.Fatal("preflight modified trust or contacted Herdr")
		}
		assertNoKickoff(t, r, s, f, task.Task)
	}
}

func TestStartupExistingPane(t *testing.T) {
	for _, screen := range []string{directoryDialog, "", "shell prompt"} {
		r, s, f, task, l := readinessFixture(t)
		f.terms = []Terminal{{Name: l.Name, State: "live", Agent: "claude-code", Status: "idle"}}
		f.screens = map[string]string{l.Name: screen}
		if screen == "shell prompt" {
			f.terms[0].Agent = "sh"
		}
		if _, err := r.StartSession(task, l); err == nil {
			t.Fatal("adopted unknown terminal")
		}
		if f.count("run")+f.count("kill") != 0 {
			t.Fatal("changed a pre-existing pane")
		}
		assertNoKickoff(t, r, s, f, task.Task)
	}
}

func TestStartupVerifiedPane(t *testing.T) {
	for _, status := range []string{"idle", "done"} {
		r, _, f, task, l := readinessFixture(t)
		hc := r.Tools.HC
		first := true
		r.Tools.HC = func(a ...string) (int, string, string) {
			if a[0] == "read" && first {
				first = false
				return 1, "", "starting"
			}
			rc, out, e := hc(a...)
			if a[0] == "run" {
				f.terms[0].Status = status
			}
			return rc, out, e
		}
		if _, err := r.StartSession(task, l); err != nil {
			t.Fatal(err)
		}
		if f.count("send") != 1 || f.count("kill") != 0 {
			t.Error("expected one kickoff, no cleanup")
		}
	}
}

func TestStartupResumeTimeoutDoesNotRelaunch(t *testing.T) {
	r, _, f := bossRunner(t)
	saveTranscript(t, r, "sid-1")
	f.screens = map[string]string{BossName: ""}
	r.BossKeep(time.Now())
	if f.count("run") != 1 || f.count("kill") != 1 {
		t.Fatalf("runs=%d kills=%d", f.count("run"), f.count("kill"))
	}
	noBossInput(t, f)
}
