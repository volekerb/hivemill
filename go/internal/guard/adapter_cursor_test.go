package guard

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// G-048 P2a: the Cursor adapter and boss-inbox modes of the worker-guard binary. The Python references are
// roles/hooks/cursor-guard-adapter.py (tests/test_cursor_guard_adapter.py, test_cursor_pilot.py, test_cursor_mcp.py)
// and the retired Python boss inbox hook; its native contracts are retained below.

type adapterCase struct {
	Name       string  `json:"name"`
	Role       *string `json:"role"`
	HQ         bool    `json:"hq"`
	Event      *string `json:"event"`
	Stdin      string  `json:"stdin"`
	Permission *string `json:"permission"`
	Exit       *int    `json:"exit"`
}

func loadAdapterCases(t *testing.T) []adapterCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/adapter/cursor_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	var cases []adapterCase
	if err := json.Unmarshal(bytes.ReplaceAll(raw, []byte("__HOME__"), []byte(u.HomeDir)), &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func (c adapterCase) args() []string {
	var a []string
	if c.Role != nil {
		a = append(a, "--role", *c.Role)
	}
	if c.HQ {
		a = append(a, "--hq")
	}
	if c.Event != nil {
		a = append(a, "--event", *c.Event)
	}
	return a
}

var (
	binOnce sync.Once
	binPath string
	binErr  error
)

// guardBinary builds cmd/worker-guard once per test run (offline, stdlib only).
func guardBinary(t *testing.T) string {
	t.Helper()
	binOnce.Do(func() {
		binPath = filepath.Join(testBinDir, "wg")
		cmd := exec.Command("go", "build", "-o", binPath, "../../cmd/worker-guard")
		cmd.Env = append(os.Environ(), "GOPROXY=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			binErr = &buildError{err, string(out)}
		}
	})
	if binErr != nil {
		t.Fatalf("building worker-guard: %v", binErr)
	}
	return binPath
}

type buildError struct {
	err error
	out string
}

func (b *buildError) Error() string { return b.err.Error() + ": " + b.out }

type runResult struct {
	stdout, stderr string
	code           int
}

func runCmd(t *testing.T, env []string, stdin string, name string, args ...string) runResult {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return runResult{so.String(), se.String(), code}
}

func adapterEnv(t *testing.T, extra ...string) []string {
	t.Helper()
	return append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "FACTORY_HOME=" + t.TempDir()}, extra...)
}

// Outcomes through the real binary: item 3 (blocked and allowed) and item 4 (malformed input fails closed).
func TestCursorAdapterOutcomes(t *testing.T) {
	bin := guardBinary(t)
	for _, c := range loadAdapterCases(t) {
		if c.Permission == nil {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			r := runCmd(t, adapterEnv(t), c.Stdin, bin, append([]string{"--cursor-adapter"}, c.args()...)...)
			lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
			var body map[string]any
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &body); err != nil {
				t.Fatalf("stdout %q is not a JSON answer: %v", r.stdout, err)
			}
			if body["permission"] != *c.Permission || r.code != *c.Exit {
				t.Errorf("got %v exit %d, want %s exit %d (stderr %q)", body["permission"], r.code, *c.Permission, *c.Exit, r.stderr)
			}
			if *c.Permission == "deny" && body["agent_message"] == "" {
				t.Errorf("deny without a reason: %q", r.stdout)
			}
		})
	}
}

// Verify the decision log independently of another implementation.
func TestCursorAdapterDecisionLog(t *testing.T) {
	log := filepath.Join(t.TempDir(), "decisions.log")
	runCmd(t, adapterEnv(t, "FACTORY_CURSOR_HOOK_LOG="+log, "FACTORY_AGENT=a1", "FACTORY_ROLE=coder"), `{"command":"git push origin main","cwd":"/tmp"}`, guardBinary(t), "--cursor-adapter", "--role", "coder", "--event", "beforeShellExecution")
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]string
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse("2006-01-02T15:04:05-07:00", rec["ts"]); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"agent": "a1", "role": "coder", "event": "beforeShellExecution", "decision": "deny"} {
		if rec[k] != want {
			t.Errorf("%s=%q want %q", k, rec[k], want)
		}
	}
	if len(rec) != 5 {
		t.Errorf("unexpected log fields: %v", rec)
	}
}

// Arguments the Python adapter refuses (argparse) are exit 2 here too, never an allow.
func TestCursorAdapterBadArgsExit2(t *testing.T) {
	bin := guardBinary(t)
	for _, args := range [][]string{{"--bogus"}, {"--role"}, {"--event"}} {
		r := runCmd(t, adapterEnv(t), `{"command":"git status"}`, bin, append([]string{"--cursor-adapter"}, args...)...)
		if r.code != 2 || strings.Contains(r.stdout, "allow") {
			t.Errorf("%v: exit %d stdout %q", args, r.code, r.stdout)
		}
	}
}

// A flag-looking token is never an option value (argparse): "--role --hq" is exit 2 like the Python adapter, while
// a plain value, a negative number and "--role=--hq" still parse.
func TestCursorAdapterFlagValues(t *testing.T) {
	bin := guardBinary(t)
	in := `{"command":"git status","hook_event_name":"beforeShellExecution"}`
	for i, args := range [][]string{
		{"--role", "--hq"}, {"--event", "--hq"}, {"--py-hook", "--role"}, {"--role", "-x"},
		{"--role", "coder"}, {"--role", "-1"}, {"--role=--hq"}, {"--role", "-"},
	} {
		env := adapterEnv(t)
		want := 0
		if i < 4 {
			want = 2
		}
		got := runCmd(t, env, in, bin, append([]string{"--cursor-adapter"}, args...)...)
		if got.code != want {
			t.Errorf("%v: exit %d want %d: %s", args, got.code, want, got.stdout)
		}
		if want == 0 && !strings.Contains(got.stdout, `"permission": "allow"`) {
			t.Errorf("%v: not allowed: %s", args, got.stdout)
		}
	}
	r := runCmd(t, adapterEnv(t), in, bin, "--cursor-adapter", "--role", "--hq")
	if r.code != 2 {
		t.Errorf("--role --hq: exit %d, want 2", r.code)
	}
}

// Deliberate tightening: the Python adapter's json.loads accepts NaN and Infinity, Go's decoder does not, so the Go
// mode denies such a payload (exit 2, fail closed). Cursor never sends these.
func TestCursorAdapterNaNInfinityDeniedDeliberateTightening(t *testing.T) {
	bin := guardBinary(t)
	for _, in := range []string{`{"command":"git status","x":NaN}`, `{"command":"git status","x":-Infinity}`} {
		r := runCmd(t, adapterEnv(t), in, bin, "--cursor-adapter", "--event", "beforeShellExecution")
		if r.code != 2 || strings.Contains(r.stdout, `"allow"`) {
			t.Errorf("%s: exit %d stdout %q", in, r.code, r.stdout)
		}
	}
}

// Exercise the real Go hook with explicit message, failure and truncation outcomes.
func TestBossInboxOutcomes(t *testing.T) {
	bin := guardBinary(t)
	long := strings.Repeat("é✓ line of mail\n", 700)
	cases := []struct{ name, script, want string }{
		{"empty output", "exit 0", ""},
		{"inbox empty", "echo 'inbox empty'", ""},
		{"one message", "echo 'M1 from director: hi'", "M1 from director: hi"},
		{"padded message", "printf '\\n\\n  M1 hi  \\n\\n'", "M1 hi"},
		{"crlf", "printf 'a\\r\\nb\\r\\n'", "a\nb"},
		{"long output truncated", "printf '%s' '" + long + "'", strings.TrimSpace(long)},
		{"exactly at the limit", "head -c 7871 /dev/zero | tr '\\0' x", strings.Repeat("x", 7871)},
		{"one over the limit", "head -c 7872 /dev/zero | tr '\\0' x", strings.Repeat("x", 7872)},
		{"unicode", "echo 'привет ✓ 𝄞'", "привет ✓ 𝄞"},
		{"factory fails with output", "echo 'M1 hi'; exit 3", ""},
		{"factory fails silently", "exit 1", ""},
		{"invalid utf-8", "printf '\\377\\376'", ""},
		{"stderr only", "echo oops >&2", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "hivemill"), []byte("#!/bin/sh\n"+c.script+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
			for _, stdin := range []string{"", `{"prompt":"hi"}`, "not json \xff"} {
				got := runCmd(t, env, stdin, bin, "--boss-inbox")
				if got.code != 0 {
					t.Fatalf("exit %d: %s", got.code, got.stderr)
				}
				if c.want == "" {
					if got.stdout != "" {
						t.Errorf("expected silence: %s", got.stdout)
					}
					continue
				}
				var body struct {
					Hook struct {
						Event   string `json:"hookEventName"`
						Context string `json:"additionalContext"`
					} `json:"hookSpecificOutput"`
				}
				if err := json.Unmarshal([]byte(got.stdout), &body); err != nil {
					t.Fatal(err)
				}
				expected := "Factory inbox (read automatically with this owner message; act on it and report in this same reply):\n" + c.want
				if chars := []rune(expected); len(chars) > 8000 {
					expected = string(chars[:8000]) + "\n(truncated; run hivemill inbox --all)"
				}
				if body.Hook.Event != "UserPromptSubmit" || body.Hook.Context != expected {
					t.Errorf("unexpected context for %q: %s", stdin, got.stdout)
				}
			}
		})
	}
	got := runCmd(t, []string{"PATH=" + t.TempDir()}, "", bin, "--boss-inbox")
	if got.code != 0 || got.stdout != "" {
		t.Errorf("missing factory: exit %d %q", got.code, got.stdout)
	}
}

// Without the Python reference: the boss-inbox answer has the UserPromptSubmit shape and the truncation tail.
func TestBossInboxShape(t *testing.T) {
	var out bytes.Buffer
	run := func() ([]byte, int, error) { return []byte(strings.Repeat("x", 9000)), 0, nil }
	if code := BossInbox(strings.NewReader("junk"), &out, run); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var body struct {
		H struct {
			Name string `json:"hookEventName"`
			Ctx  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.H.Name != "UserPromptSubmit" || !strings.HasPrefix(body.H.Ctx, bossInboxHeader+"\n") || !strings.HasSuffix(body.H.Ctx, bossInboxTail) {
		t.Errorf("unexpected answer %q", out.String())
	}
	out.Reset()
	for _, run := range []InboxRunner{
		func() ([]byte, int, error) { return nil, 0, os.ErrNotExist },
		func() ([]byte, int, error) { return []byte("x"), 1, nil },
		func() ([]byte, int, error) { return []byte(" inbox empty\n"), 0, nil },
	} {
		if code := BossInbox(strings.NewReader(""), &out, run); code != 0 || out.Len() != 0 {
			t.Errorf("exit %d output %q, want silent 0", code, out.String())
		}
	}
}
