package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// T-2328: `heavy` is the build-slot wrapper on the worker PATH. The command it runs gets the same analysis as the
// command nohup runs.

var heavyRoles = []string{"worker", "task", "coder"}

func TestHeavyWrapperAllowsBuilds(t *testing.T) {
	clearTermsEnv(t)
	cwd := t.TempDir()
	for _, role := range heavyRoles {
		for _, cmd := range []string{"heavy pnpm build", "heavy npm run build", "heavy npm --prefix bot run build",
			"heavy maestro test x.yaml"} {
			if err := Check(cmd, cwd, role, false); err != nil {
				t.Errorf("%s %q: %s", role, cmd, Explain(err))
			}
		}
	}
}

// T-2361: the bare name is the spelling task sessions are told to type; allowing it opens nothing else.
// Task sessions run the guard as coder (roles/hivemill/task.json.in).
func TestHeavyBareNameAllowedUnrelatedStillRefused(t *testing.T) {
	clearTermsEnv(t)
	cwd := t.TempDir()
	if err := Check("heavy pnpm build", cwd, "coder", false); err != nil {
		t.Errorf("heavy pnpm build: %s", Explain(err))
	}
	for _, cmd := range []string{"kill 123", "heavy kill 123"} {
		if err := Check(cmd, cwd, "coder", false); err == nil {
			t.Errorf("%q: allowed", cmd)
		}
	}
}

// T-2361: the task instructions name the wrapper only in the spelling the guard allows.
func TestTaskRoleHeavySpellingPassesGuard(t *testing.T) {
	clearTermsEnv(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "roles", "hivemill", "task.md"))
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`\S*/heavy\b`).FindString(string(b)); m != "" {
		t.Errorf("task.md names the wrapper by a path (%q), which the guard refuses", m)
	}
	examples := regexp.MustCompile("`(heavy [^`]+)`").FindAllStringSubmatch(string(b), -1)
	if len(examples) == 0 {
		t.Fatal("task.md shows no `heavy <command>` example")
	}
	for _, m := range examples {
		if err := Check(m[1], t.TempDir(), "coder", false); err != nil {
			t.Errorf("%q: %s", m[1], Explain(err))
		}
	}
}

// heavyLikeNohup requires `heavy <cmd>` to be refused with the reason `nohup <cmd>` is refused with.
func heavyLikeNohup(t *testing.T, cmd, cwd, role string, hq bool) {
	t.Helper()
	want := Check("nohup "+cmd, cwd, role, hq)
	got := Check("heavy "+cmd, cwd, role, hq)
	switch {
	case want == nil:
		t.Errorf("%s hq=%v: nohup %q is allowed, nothing to compare", role, hq, cmd)
	case got == nil:
		t.Errorf("%s hq=%v: heavy %q allowed, want: %s", role, hq, cmd, Explain(want))
	case Explain(got) != Explain(want):
		t.Errorf("%s hq=%v: heavy %q: %s, want: %s", role, hq, cmd, Explain(got), Explain(want))
	}
}

func TestHeavyWrapperInspectsWrappedCommand(t *testing.T) {
	clearTermsEnv(t)
	cwd := t.TempDir()
	for _, role := range heavyRoles {
		for _, cmd := range []string{"hc ls", "claude --version", "bash -c 'hc ls'", "env hc ls", "kill 123",
			"herdr server stop"} {
			heavyLikeNohup(t, cmd, cwd, role, false)
		}
	}
	// every herdr command the nohup form of TestHqDeny covers
	for _, e := range hqEntries() {
		if e.word == "herdr" || e.word == "hc" || e.word == "herdr-core" {
			heavyLikeNohup(t, e.word+" "+e.rest, "", "", true)
		}
	}
}

func TestHeavyPathFormAndKillProbeStillRefused(t *testing.T) {
	clearTermsEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeHeavyStub(t, home)
	cwd := t.TempDir()
	for _, role := range heavyRoles {
		for _, cmd := range []string{"~/.local/bin/heavy pnpm build", "kill -0 123", "heavy kill -0 123"} {
			if err := Check(cmd, cwd, role, false); err == nil {
				t.Errorf("%s %q: allowed", role, cmd)
			}
		}
	}
}

// writeHeavyStub writes a build-slot script with the two lines the guard refuses in the path form.
func writeHeavyStub(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/bash\nkill -0 \"$pid\" 2>/dev/null || rm -f \"$slot\"\n\"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "heavy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}
