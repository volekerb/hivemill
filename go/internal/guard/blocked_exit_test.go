package guard

import (
	"bytes"
	"strings"
	"testing"
)

// T-2332: every blocked verdict of the guard entry point exits non-zero and says "blocked", in hook mode and when run
// by hand; an allowed command exits 0.

// Hook mode: a PreToolUse payload on stdin, the role as arguments.
func TestHookMainBlockedExitHookMode(t *testing.T) {
	factoryFix(t, "")
	t.Cleanup(func() { SetHookPath("") }) // the --py-hook case sets it
	for _, args := range [][]string{{"--role", "coder"}, {"--hq"}, {"--py-hook", "/nonexistent/worker-guard", "--role", "coder"}} {
		for _, c := range []struct {
			payload string
			blocked bool
			hq      bool // the verdict holds for --hq too
		}{
			{`{"tool_name":"Bash","tool_input":{"command":"sudo id"},"cwd":"/tmp"}`, true, true},
			{`{"tool_name":"Bash","tool_input":{"command":"pkill claude"},"cwd":"/tmp"}`, true, false},
			{`{"tool_name":"Bash","tool_input":{"command":"echo ok"},"cwd":"/tmp"}`, false, true},
		} {
			if args[0] == "--hq" && !c.hq {
				continue
			}
			var out, errs bytes.Buffer
			code := HookMain(args, strings.NewReader(c.payload), &out, &errs)
			switch {
			case c.blocked && (code == 0 || !strings.Contains(errs.String(), "blocked")):
				t.Errorf("%v %s: exit %d, stderr %q; want non-zero and blocked", args, c.payload, code, errs.String())
			case !c.blocked && code != 0:
				t.Errorf("%v %s: exit %d, stderr %q; want 0", args, c.payload, code, errs.String())
			}
		}
	}
}

// By hand: no hook JSON on stdin (empty, a typed command line, a non-object), or the command as arguments only.
func TestHookMainBlockedExitByHand(t *testing.T) {
	factoryFix(t, "")
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{"", nil},
		{"", []string{"--role", "coder"}},
		{"", []string{"--role", "coder", "sudo", "id"}},
		{"", []string{"--role", "coder", "--", "sudo id"}},
		{"sudo id\n", []string{"--role", "coder"}},
		{`"sudo id"`, []string{"--role", "coder"}},
		{`["sudo", "id"]`, []string{"--hq"}},
	} {
		var out, errs bytes.Buffer
		if code := HookMain(c.args, strings.NewReader(c.stdin), &out, &errs); code == 0 || !strings.Contains(errs.String(), "blocked") {
			t.Errorf("%q %v: exit %d, stderr %q; want non-zero and blocked", c.stdin, c.args, code, errs.String())
		}
	}
}

// The Cursor adapter mode: a deny the guard reaches in preToolUse exits 2 with "blocked" in the answer; an allow is 0.
func TestHookMainBlockedExitCursorPreToolUse(t *testing.T) {
	factoryFix(t, "")
	args := []string{"--cursor-adapter", "--role", "coder", "--event", "preToolUse"}
	var out, errs bytes.Buffer
	code := HookMain(args, strings.NewReader(`{"tool_name":"Shell","tool_input":{"command":"sudo id"},"cwd":"/tmp"}`), &out, &errs)
	if code == 0 || !strings.Contains(out.String(), `"deny"`) || !strings.Contains(out.String(), "blocked") {
		t.Errorf("deny: exit %d, stdout %q; want non-zero and a blocked deny", code, out.String())
	}
	out.Reset()
	code = HookMain(args, strings.NewReader(`{"tool_name":"Shell","tool_input":{"command":"echo ok"},"cwd":"/tmp"}`), &out, &errs)
	if code != 0 || !strings.Contains(out.String(), `"allow"`) {
		t.Errorf("allow: exit %d, stdout %q; want 0 and allow", code, out.String())
	}
}
