package main

import (
	"bytes"
	"strings"
	"testing"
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
		{"", nil},
		{blockedBash, []string{"--role", "coder"}},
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
		if code != 2 || !strings.HasPrefix(out, `{"permission": "deny", "agent_message": "worker-guard: blocked`) ||
			!strings.Contains(out+errs, "blocked") {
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
		`{"permission": "deny", "agent_message": "x"}` + "\n": true,
		`{"permission": "allow"}` + "\n":                      false,
		"":                                                    false,
		"usage: x\n":                                          false,
		`{"hookSpecificOutput": {}}`:                          false,
	} {
		if got := cursorDeny([]byte(in)); got != want {
			t.Errorf("cursorDeny(%q) = %v, want %v", in, got, want)
		}
	}
}
