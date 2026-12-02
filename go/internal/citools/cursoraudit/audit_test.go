package cursoraudit

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func event(kind string, d any) string {
	b, _ := json.Marshal(d)
	return "[2026-11-10T10:00:00Z] " + kind + " " + string(b) + "\n"
}
func initEvent(id, workspace string) string {
	return event("conversationClassification.init", map[string]any{"conversationId": id, "workspacePath": workspace})
}
func hookEvent(step, status string) string {
	return event("analytics.track", map[string]any{"eventName": "cli.hook.executed", "props": map[string]any{"hookStep": step, "hookSource": "user", "status": status, "failClosed": false}})
}
func shellEvent(cmd string) string {
	return event("logger", map[string]any{"message": "Executing shell command", "metadata": map[string]any{"command": cmd}})
}
func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestHookWindows(t *testing.T) {
	for _, c := range []struct {
		name, body string
		guarded    string
		want       []string
	}{
		{"session start", hookEvent("sessionStart", "success") + shellEvent(words[1]+" SECRET"), "NO", []string{outcomes[0]}},
		{"deny", hookEvent("beforeShellExecution", "denied") + shellEvent("echo hi | "+words[0]+" SECRET"), "yes", []string{outcomes[1]}},
		{"window resets", hookEvent("beforeShellExecution", "success") + shellEvent(words[1]+" SECRET") + shellEvent(words[0]+" SECRET"), "yes", []string{outcomes[2], outcomes[0]}},
		{"deny wins", hookEvent("beforeShellExecution", "denied") + hookEvent("beforeShellExecution", "success") + shellEvent(words[0]+" SECRET"), "yes", []string{outcomes[1]}},
		{"innocent", shellEvent("ls -la && git status"), "NO", []string{}},
		{"malformed", "garbage\n[x] logger {bad}\n" + hookEvent("beforeShellExecution", "success"), "yes", []string{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, logs := t.TempDir(), t.TempDir()
			put(t, filepath.Join(logs, "session-2026-11-10T10-00-00-000Z-111-1.log"), initEvent("c1", "/work/factory")+c.body)
			r := Collect(logs, home, "")
			if len(r.Logs) != 1 {
				t.Fatal(r)
			}
			row := r.Logs[0]
			got := []string{}
			for _, risk := range row.Risky {
				got = append(got, risk.Outcome)
			}
			if row.Guarded != c.guarded || fmt.Sprint(got) != fmt.Sprint(c.want) || row.PID != 111 {
				t.Fatalf("unexpected row: %+v", row)
			}
			for _, args := range [][]string{{"--log-dir", logs}, {"--log-dir", logs, "--json"}} {
				t.Setenv("HOME", home)
				var out, errw strings.Builder
				if code := Main(args, &out, &errw); code != 0 || strings.Contains(out.String()+errw.String(), "SECRET") {
					t.Fatalf("code=%d output=%q error=%q", code, out.String(), errw.String())
				}
			}
		})
	}
}
func TestCollectionAndAgentNames(t *testing.T) {
	home, logs := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	log := func(name, id, workspace string) { put(t, filepath.Join(logs, name), initEvent(id, workspace)) }
	log("session-2026-11-01T08-00-00-000Z-1-1.log", "old", "/work/a")
	log("session-2026-11-03T10-00-00-000Z-2-1.log", "mid", "/work/a")
	log("session-2026-11-10T10-00-00-000Z-3-1.log", "new", "/work/a")
	log("session-2026-11-10T10-00-01-000Z-4-1.log", "helper", "")
	transcript := func(id, body string) {
		put(t, filepath.Join(home, ".cursor", "projects", "proj", "agent-transcripts", id, id+".jsonl"), body)
	}
	rec := func(role, text string) string {
		b, _ := json.Marshal(map[string]any{"role": role, "message": map[string]any{"content": text}})
		return string(b) + "\n"
	}
	transcript("old", rec("user", "You are `old-agent`"))
	transcript("new", rec("assistant", "You are `wrong`")+rec("user", "You are `coder-t-1`")+rec("user", "You are `late`"))
	transcript("mid", rec("user", "hello")+rec("user", "You are `late`"))
	transcript("gone", "")
	r := Collect(logs, home, "2026-11-03")
	if r.Summary.Logs != 3 || r.Summary.Sessions != 2 || r.Summary.Helper != 1 || r.Summary.Gone != 1 || r.Summary.Oldest != "2026-11-03T10:00:00Z" {
		t.Fatalf("summary %+v", r.Summary)
	}
	if len(r.Gone) != 1 || r.Gone[0].Session != "gone" || r.Logs[0].Agent != "?" || r.Logs[1].Agent != "coder-t-1" {
		t.Fatalf("report %+v", r)
	}
	var outputs []string
	for _, date := range []string{"2026-11-3", "2026-11-03"} {
		var out strings.Builder
		if Main([]string{"--log-dir", logs, "--since", date, "--json"}, &out, io.Discard) != 0 {
			t.Fatal("date rejected")
		}
		outputs = append(outputs, out.String())
	}
	if outputs[0] != outputs[1] {
		t.Fatal("unpadded date differs")
	}
	for _, date := range []string{"yesterday", "2026-02-30"} {
		if Main([]string{"--since", date}, io.Discard, io.Discard) != 2 {
			t.Fatal("invalid date accepted")
		}
	}
	// String and block-array content are both supported; only the first user record counts.
	transcript("array", `{"role":"user","message":{"content":[{"text":"You are `+"`array-agent`"+`"}]}}`+"\n")
	if agentName(home, "array") != "array-agent" || agentName(home, "../new") != "?" {
		t.Fatal("agent lookup contract")
	}
}
func TestReportTextAndSchema(t *testing.T) {
	home, logs := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	put(t, filepath.Join(logs, "session-2026-11-10T10-00-00-000Z-1-1.log"), initEvent("c\tx\ry", "/work/a\tb\nc")+shellEvent(words[0]+" SECRET "+words[1])+shellEvent(words[0]+" again"))
	if err := os.MkdirAll(filepath.Join(home, ".cursor", "projects", "pro\tj", "agent-transcripts", "s\nid"), 0700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if Main([]string{"--log-dir", logs}, &out, io.Discard) != 0 {
		t.Fatal("text failed")
	}
	text := out.String()
	for _, want := range []string{"c x y\tsession\tpid=1\t/work/a b c", words[0] + "=yes(2) " + words[1] + "=yes(1)", "outcomes=ran_unguarded=3,blocked_by_hook=0,hook_allowed=0", "pro j\ts id\tlog gone (transcript only)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if len(strings.Split(strings.TrimSpace(text), "\n")) != 3 || !strings.HasSuffix(text, "logs=1 sessions=1 unguarded=1 risky_unguarded=3 helper=0 transcripts_log_gone=1 oldest_log=2026-11-10T10:00:00Z\n") {
		t.Fatal(text)
	}
	out.Reset()
	if Main([]string{"--log-dir", logs, "--json"}, &out, io.Discard) != 0 {
		t.Fatal("json failed")
	}
	var d map[string]any
	if json.Unmarshal([]byte(out.String()), &d) != nil {
		t.Fatal(out.String())
	}
	if len(d) != 3 || len(obj(d["summary"])) != 7 || len(obj(d["logs"].([]any)[0])) != 11 || len(obj(d["transcripts_log_gone"].([]any)[0])) != 3 {
		t.Fatal("schema changed")
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func TestEmptyAndWriteFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, extra := range [][]string{nil, {"--json"}} {
		args := append([]string{"--log-dir", t.TempDir()}, extra...)
		if Main(args, brokenWriter{}, io.Discard) != 2 {
			t.Fatal("write failure accepted")
		}
	}
}
