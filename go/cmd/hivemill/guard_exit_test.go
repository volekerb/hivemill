package main

import (
	"bytes"
	"strings"
	"testing"

	"factory/go/internal/guard"
)

// guardRun runs `hivemill guard args...` through Main with stdin and returns the exit code and all output.
func guardRun(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := Main(append([]string{"guard"}, args...), strings.NewReader(stdin), &out, &errs)
	return code, out.String(), errs.String()
}

func guardExitEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("FACTORY_ROLE", "") // never the evaluator home check
	t.Setenv("HIVEMILL_COORDINATOR", "off")
	t.Setenv("FACTORY_HOME", t.TempDir()) // never the developer's live home
	t.Setenv("FACTORY_AGENT", "")
	t.Cleanup(func() { guard.SetLiveHome(""); guard.SetHookPath("") }) // runGuard sets both to this temp home
	return t.TempDir()
}

const (
	blockedBash = `{"tool_name":"Bash","tool_input":{"command":"sudo id"},"cwd":"/tmp"}`
	allowedBash = `{"tool_name":"Bash","tool_input":{"command":"echo ok"},"cwd":"/tmp"}`
)

// Hook mode: a PreToolUse payload on stdin. A blocked command exits 2 and says "blocked"; an allowed one exits 0.
func TestGuardBlockedExitHookMode(t *testing.T) {
	home := guardExitEnv(t)
	for _, mode := range [][]string{{"--role", "coder"}, {"--hq"}} {
		args := append([]string{"--home", home}, mode...)
		if code, _, errs := guardRun(t, blockedBash, args...); code == 0 || !strings.Contains(errs, "blocked") {
			t.Errorf("%v blocked: exit %d, stderr %q; want non-zero and blocked", mode, code, errs)
		}
		if code, _, errs := guardRun(t, allowedBash, args...); code != 0 {
			t.Errorf("%v allowed: exit %d, stderr %q; want 0", mode, code, errs)
		}
	}
}

// By hand: no hook JSON on stdin, the command as arguments only, or no arguments at all. Each blocks with non-zero.
func TestGuardBlockedExitByHand(t *testing.T) {
	home := guardExitEnv(t)
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{"", []string{"--home", home, "--role", "coder"}},
		{"", []string{"--home", home, "--role", "coder", "sudo", "id"}},
		{"", []string{"--home", home, "--role", "coder", "--", "sudo id"}},
		{"sudo id\n", []string{"--home", home, "--role", "coder"}},
		{"sudo id\n", []string{"--home", home, "--hq"}},
		{`"sudo id"`, []string{"--home", home, "--role", "coder"}},
		{"", nil}, // no --home: the usage error blocks
		{blockedBash, []string{"--role", "coder"}}, // no --home: the usage error blocks
	} {
		if code, _, errs := guardRun(t, c.stdin, c.args...); code == 0 || !strings.Contains(errs, "block") {
			t.Errorf("%q %v: exit %d, stderr %q; want non-zero and a block", c.stdin, c.args, code, errs)
		}
	}
}

// The Cursor adapter mode run by hand through `hivemill guard`: its beforeShellExecution deny exited 0 (T-2332). Now
// every deny exits 2 with the Cursor answer unchanged on stdout, and an allow still exits 0.
func TestGuardBlockedExitCursorAnswer(t *testing.T) {
	home := guardExitEnv(t)
	for _, event := range []string{"beforeShellExecution", "preToolUse"} {
		payload := `{"command":"sudo id","cwd":"/tmp"}`
		if event == "preToolUse" {
			payload = `{"tool_name":"Shell","tool_input":{"command":"sudo id"},"cwd":"/tmp"}`
		}
		args := []string{"--home", home, "--cursor-adapter", "--role", "coder", "--event", event}
		code, out, errs := guardRun(t, payload, args...)
		if code != 2 || !strings.HasPrefix(out, `{"permission": "deny"`) || !strings.Contains(out+errs, "blocked") {
			t.Errorf("%s deny: exit %d, stdout %q, stderr %q; want 2 and the deny answer", event, code, out, errs)
		}
	}
	code, out, errs := guardRun(t, `{"command":"echo ok","cwd":"/tmp"}`,
		"--home", home, "--cursor-adapter", "--role", "coder", "--event", "beforeShellExecution")
	if code != 0 || strings.TrimSpace(out) != `{"permission": "allow"}` {
		t.Errorf("allow: exit %d, stdout %q, stderr %q; want 0 and the allow answer", code, out, errs)
	}
}

func TestGuardBlockedExitCursorDenyParse(t *testing.T) {
	for in, want := range map[string]bool{
		`{"permission": "deny", "agent_message": "x"}` + "\n":            true,
		`{"permission": "deny", "agent_message": "x"}` + "\nmore text\n": true,
		`{"permission": "allow"}` + "\n":                                 false,
		"":                                                               false,
		"usage: x\n":                                                     false,
		`{"hookSpecificOutput": {}}`:                                     false,
	} {
		if got := cursorDeny([]byte(in)); got != want {
			t.Errorf("cursorDeny(%q) = %v, want %v", in, got, want)
		}
	}
}

// A mode flag HookMain would not read (not first, not right after a leading --py-hook PATH) fell back to Claude hook
// mode, where a Cursor payload without tool_name was allowed with exit 0. Such a call now blocks with exit 2.
func TestGuardBlockedExitMisplacedMode(t *testing.T) {
	home := guardExitEnv(t)
	py := home + "/roles/hooks/worker-guard"
	cursorBlocked := `{"command":"sudo id","cwd":"/tmp"}`
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{cursorBlocked, []string{"--role", "coder", "--cursor-adapter", "--event", "beforeShellExecution"}},
		{cursorBlocked, []string{"--py-hook", py, "--role", "coder", "--cursor-adapter", "--event", "beforeShellExecution"}},
		{cursorBlocked, []string{"--role", "coder", "--py-hook", py, "--cursor-adapter", "--event", "beforeShellExecution"}},
		{blockedBash, []string{"--role", "coder", "--boss-inbox"}},
		{blockedBash, []string{"--hq", "--boss-inbox"}},
	} {
		code, out, errs := guardRun(t, c.stdin, append([]string{"--home", home}, c.args...)...)
		if code != 2 || !strings.Contains(errs, "blocked") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2 and blocked", c.args, code, out, errs)
		}
	}
	// HookMain has no end of options, so a mode flag after `--` or a spelling of one falls back to Claude hook mode too.
	for _, args := range [][]string{
		{"--role", "coder", "--", "--cursor-adapter", "--event", "beforeShellExecution"},
		{"--", "--cursor-adapter"},
		{"--cursor-adapter=1", "--event", "beforeShellExecution"},
	} {
		code, out, errs := guardRun(t, cursorBlocked, append([]string{"--home", home}, args...)...)
		if code != 2 || !strings.Contains(errs, "blocked") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2 and blocked", args, code, out, errs)
		}
	}
}

// A Cursor payload (a command, no tool_name) without --cursor-adapter was allowed unjudged in Claude hook mode.
func TestGuardBlockedExitCursorPayloadNoMode(t *testing.T) {
	home := guardExitEnv(t)
	for _, mode := range [][]string{{"--role", "coder"}, {"--hq"}} {
		args := append([]string{"--home", home}, mode...)
		code, out, errs := guardRun(t, `{"command":"sudo id","cwd":"/tmp"}`, args...)
		if code != 2 || !strings.Contains(errs, "blocked") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2 and blocked", mode, code, out, errs)
		}
	}
}

func TestGuardBlockedExitMisplacedModeParse(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"--cursor-adapter", "--role", "coder"}, false},
		{[]string{"--py-hook", "/p", "--cursor-adapter", "--role", "coder"}, false},
		{[]string{"--py-hook", "/p", "--boss-inbox"}, false},
		{[]string{"--py-hook", "/p", "--role", "coder"}, false},
		{[]string{"--role", "coder", "--", "x"}, false},
		{[]string{"--role", "coder", "--", "x", "--boss-inbox"}, true},
		{[]string{"--cursor-adapter=1", "--role", "coder"}, true},
		{[]string{"--py-hook", "/p", "--boss-inbox=x"}, true},
		{[]string{"--py-hook", "/p", "--role", "coder", "--cursor-adapter"}, true},
		{[]string{"--role", "coder", "--boss-inbox"}, true},
		{[]string{"--cursor-adapter", "--boss-inbox"}, true},
	} {
		if got := misplacedMode(c.args); got != c.want {
			t.Errorf("misplacedMode(%v) = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestGuardBlockedExitCursorDenyParseCase(t *testing.T) {
	for in, want := range map[string]bool{
		`{"Permission": "deny"}`: false, // not the adapter's answer
	} {
		if got := cursorDeny([]byte(in)); got != want {
			t.Errorf("cursorDeny(%q) = %v, want %v", in, got, want)
		}
	}
}
