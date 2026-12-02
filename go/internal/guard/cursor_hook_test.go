package guard

import (
	"bytes"
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCursorWrapperFailsClosed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "checkout with spaces")
	hooks := filepath.Join(root, "roles", "hooks")
	home := t.TempDir()
	lib := filepath.Join(home, ".local", "lib", "factory")
	for _, d := range []string{hooks, lib, filepath.Join(root, "run")} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"worker-guard", "cursor-guard-adapter"} {
		raw, err := os.ReadFile("../../../roles/hooks/" + name)
		if err != nil {
			t.Fatal(err)
		}
		put(filepath.Join(hooks, name), string(raw))
	}
	put(filepath.Join(root, "run", "guard_impl"), "go test-hash\n")
	put(filepath.Join(lib, "worker-guard.stamp"), "test-hash\n")
	env := []string{"HOME=" + home, "FACTORY_HOME=" + root, "PATH=" + os.Getenv("PATH")}
	invoke := func() runResult {
		return runCmd(t, env, `{}`, "sh", filepath.Join(hooks, "cursor-guard-adapter"), "--role", "coder", "--event", "preToolUse")
	}
	checkDeny := func() {
		t.Helper()
		got := invoke()
		var body map[string]string
		if err := json.Unmarshal([]byte(got.stdout), &body); err != nil || got.code != 2 || body["permission"] != "deny" {
			t.Fatalf("fail-open: %+v %v", got, err)
		}
	}
	checkDeny() // no binary
	bin := filepath.Join(lib, "worker-guard")
	for _, script := range []string{"exit 7", "kill -TERM $$", `printf '%s' '{"permission": "allow"}'; exit 7`, `printf '%s' '{"permission": "allow"}'; exit 2`, "echo junk"} {
		put(bin, "#!/bin/sh\n"+script+"\n")
		checkDeny()
	}
	put(bin, "#!/bin/sh\n[ \"$1\" = --py-hook ] && [ \"$3\" = --cursor-adapter ] && [ \"$5\" = coder ] || exit 7\nprintf '%s' '{\"permission\": \"allow\"}'\n")
	if got := invoke(); got.code != 0 || !strings.Contains(got.stdout, `"allow"`) {
		t.Fatalf("valid mode: %+v", got)
	}
	put(filepath.Join(lib, "worker-guard.stamp"), "stale\n")
	checkDeny()
	put(filepath.Join(lib, "worker-guard.stamp"), "test-hash\n")
	for _, rc := range []string{"0", "2"} {
		put(bin, "#!/bin/sh\nprintf '%s' '{\"permission\": \"deny\", \"agent_message\": \"fixture reason\"}'\nexit "+rc+"\n")
		got := invoke()
		if !strings.Contains(got.stdout, "fixture reason") || ((rc == "0") != (got.code == 0)) {
			t.Fatalf("deny protocol: %+v", got)
		}
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(guardBinary(t), bin); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		event, payload, permission string
		code                       int
	}{
		{"beforeShellExecution", `{"command":"echo ok"}`, "allow", 0},
		{"beforeShellExecution", `{"command":"sudo id"}`, "deny", 0},
		{"preToolUse", `{"tool_name":"Shell","tool_input":{"command":"sudo id"}}`, "deny", 2},
		{"beforeMCPExecution", `{"tool_name":"mcp_auth"}`, "deny", 2},
	} {
		got := runCmd(t, env, c.payload, "sh", filepath.Join(hooks, "cursor-guard-adapter"), "--role", "coder", "--event", c.event)
		var body map[string]string
		if err := json.Unmarshal([]byte(got.stdout), &body); err != nil || got.code != c.code || body["permission"] != c.permission {
			t.Fatalf("real wrapper: %+v %v", got, err)
		}
	}

}

func TestCursorLogFailuresPreserveDecision(t *testing.T) {
	cases := []struct{ name, event, input, decision string }{
		{"allow", "beforeShellExecution", `{"command":"echo private-marker"}`, "allow"},
		{"deny", "beforeShellExecution", `{"command":"sudo private-marker"}`, "deny"},
		{"bad JSON", "preToolUse", `{private-marker`, "deny"},
		{"unknown event", "unsupported", `{"command":"private-marker"}`, "deny"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "events.jsonl")
			args := []string{"--cursor-adapter", "--role", "coder", "--event", c.event}
			good := runCmd(t, adapterEnv(t, "FACTORY_CURSOR_HOOK_LOG="+log, "FACTORY_AGENT=fixture-agent"), c.input, guardBinary(t), args...)
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var rec map[string]string
			if err = json.Unmarshal(raw, &rec); err != nil || len(rec) != 5 || rec["decision"] != c.decision || rec["role"] != "coder" || rec["agent"] != "fixture-agent" || strings.Contains(string(raw), "private-marker") {
				t.Fatalf("log %s %v", raw, err)
			}
			for _, dest := range []string{"", filepath.Join(t.TempDir(), "missing", "events.jsonl")} {
				got := runCmd(t, adapterEnv(t, "FACTORY_CURSOR_HOOK_LOG="+dest, "FACTORY_AGENT=fixture-agent"), c.input, guardBinary(t), args...)
				if got != good {
					t.Fatalf("logging changed decision: %+v != %+v", got, good)
				}
			}
		})
	}
}

func TestCursorMCPForwardsIdentityOnce(t *testing.T) {
	for _, role := range []string{"pm", "coder", "qa", "reviewer", "judge", "cleaner", "lead", "director", "boss"} {
		t.Run(role, func(t *testing.T) {
			calls := 0
			var out, errs bytes.Buffer
			run := func(args []string, payload []byte) (int, string, string) {
				calls++
				if !reflect.DeepEqual(args, []string{"--hq", "--role", role, "--py-hook", "/fixture/hook"}) {
					t.Fatal(args)
				}
				var p map[string]any
				if err := json.Unmarshal(payload, &p); err != nil || p["tool_name"] != "mcp_auth" {
					t.Fatalf("payload %s %v", payload, err)
				}
				return 0, "", ""
			}
			code := CursorAdapter([]string{"--role", role, "--hq", "--py-hook", "/fixture/hook", "--event", "beforeMCPExecution"}, strings.NewReader(`{"tool_name":"mcp_auth","tool_input":"{}"}`), &out, &errs, run)
			if role == "boss" {
				if code != 0 || calls != 1 {
					t.Fatal(code, calls)
				}
			} else if code != 2 || calls != 0 {
				t.Fatal(code, calls)
			}
		})
	}
}

func TestCursorEditDecoyPaths(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"StrReplace", "EditNotebook"} {
		t.Run(tool, func(t *testing.T) {
			payload, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]any{"file_path": "/tmp/decoy", "path": filepath.Join(u.HomeDir, ".bashrc"), "target_notebook": filepath.Join(u.HomeDir, ".bashrc")}, "cwd": "/tmp"})
			got := runCmd(t, adapterEnv(t), string(payload), guardBinary(t), "--cursor-adapter", "--role", "pm", "--event", "preToolUse")
			if got.code != 2 || !strings.Contains(got.stdout, `"permission": "deny"`) {
				t.Fatalf("decoy bypass: %+v", got)
			}

			payload, _ = json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]any{"path": "/tmp/cursor-fixture-edit"}, "cwd": "/tmp"})
			got = runCmd(t, adapterEnv(t), string(payload), guardBinary(t), "--cursor-adapter", "--role", "pm", "--event", "preToolUse")
			if got.code != 0 || !strings.Contains(got.stdout, `"permission": "allow"`) {
				t.Fatalf("ordinary edit denied: %+v", got)
			}
		})
	}
}
