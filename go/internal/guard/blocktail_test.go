package guard

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// T-2451: a hivemill task session has no lead and no factory CLI, so its block text ends with the blocked.md route.

// blockTailHook runs the hook for payload with FACTORY_ROLE set to factoryRole and returns its exit code and stderr.
func blockTailHook(t *testing.T, factoryRole string, args []string, payload string) (int, string) {
	t.Helper()
	t.Setenv("FACTORY_ROLE", factoryRole)
	var stdout, stderr strings.Builder
	code := HookMain(args, strings.NewReader(payload), &stdout, &stderr)
	return code, stderr.String()
}

func blockTailBash(t *testing.T, cmd string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}, "cwd": "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// assertTaskTail checks that got is want with the factory tail old replaced by the blocked.md route.
func assertTaskTail(t *testing.T, got, want, old string) {
	t.Helper()
	if !strings.HasSuffix(want, old) {
		t.Fatalf("factory text %q does not end with the factory tail %q", want, old)
	}
	if exp := strings.TrimSuffix(want, old) + taskBlockTail; got != exp {
		t.Fatalf("task session text\n got %q\nwant %q", got, exp)
	}
	for _, bad := range []string{"lead", "factory CLI", "factory done"} {
		if strings.Contains(got, bad) {
			t.Fatalf("task session text names %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, ".hivemill/blocked.md") {
		t.Fatalf("task session text lacks the blocked.md route: %q", got)
	}
}

func TestBlockTailExplainFor(t *testing.T) {
	cases := []struct {
		name string
		err  error
		old  string
	}{
		{"block", &Block{Msg: "x"}, factoryTail},
		{"dynamic", &DynamicBlock{Msg: "x"}, ". Workers may not run herdr, and only factory spawn starts Claude " +
			"(lesson M347); use the factory CLI (factory done, factory msg, ...) and ask your lead.\n"},
		{"claude", &ClaudeBlock{Msg: "x"}, ". only factory spawn starts Claude (lesson M347); ask your lead.\n"},
		{"repoprot", &RepoProtBlock{Msg: "x"}, ". Tell your lead if this is wrong.\n"},
		{"other", errors.New("boom"), factoryTail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := Explain(c.err)
			if got := ExplainFor(c.err, false); got != want {
				t.Fatalf("ExplainFor(false) = %q, Explain = %q", got, want)
			}
			assertTaskTail(t, ExplainFor(c.err, true), want, c.old)
		})
	}
	// A text that names neither a lead nor the factory CLI is the same in a task session.
	for _, err := range []error{&PrivBlock{Word: "sudo"}, &PublicBlock{Msg: "x"}} {
		if a, b := Explain(err), ExplainFor(err, true); a != b {
			t.Fatalf("%T: task text %q differs from %q", err, b, a)
		}
	}
}

func TestBlockTailHookTaskSession(t *testing.T) {
	coder := []string{"--role", "coder"}
	for _, payload := range []string{blockTailBash(t, "herdr list"), blockTailBash(t, "systemctl --user restart factory-tick")} {
		oldCode, old := blockTailHook(t, "coder", coder, payload)
		code, got := blockTailHook(t, "task", coder, payload)
		if oldCode != 2 || code != 2 {
			t.Fatalf("%s: exit %d (factory) and %d (task), want 2 and 2", payload, oldCode, code)
		}
		assertTaskTail(t, got, old, factoryTail)
	}
	// A payload the hook cannot read fails closed with the same route.
	_, old := blockTailHook(t, "coder", coder, "not json")
	_, got := blockTailHook(t, "task", coder, "not json")
	assertTaskTail(t, got, old, factoryTail)
}

func TestBlockTailOtherSessionsKeepFactoryTail(t *testing.T) {
	payload := blockTailBash(t, "herdr list")
	for _, c := range []struct {
		factoryRole string
		args        []string
	}{
		{"coder", []string{"--role", "coder"}},
		{"task", []string{"--role", "reviewer"}},
	} {
		code, got := blockTailHook(t, c.factoryRole, c.args, payload)
		if code != 2 || strings.Contains(got, "blocked.md") || !strings.HasSuffix(got, factoryTail) {
			t.Fatalf("FACTORY_ROLE=%s %v: exit %d, text %q; want 2 with the factory tail", c.factoryRole, c.args, code, got)
		}
	}
	t.Setenv("FACTORY_ROLE", "task")
	if HivemillTaskSession("coder", true) || HivemillTaskSession("reviewer", false) || !HivemillTaskSession("coder", false) {
		t.Fatal("only a non-HQ coder with FACTORY_ROLE=task is a hivemill task session")
	}
}
