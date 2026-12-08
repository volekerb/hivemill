package guard

import (
	"os"
	"path/filepath"
	"testing"
)

// T-2363: task sessions run the guard as coder (roles/hivemill/task.json.in). The bare wrapper name is allowed there;
// when a call with an allowed build such as `heavy pnpm build` is refused, another command in the call is the cause.

func heavyTaskProject(t *testing.T) string {
	t.Helper()
	clearTermsEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeHeavyStub(t, home)
	t.Setenv("PATH", filepath.Join(home, ".local", "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "package.json"), []byte(`{"scripts":{"build":"next build"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return cwd
}

func TestHeavyBareBuildAllowedForTaskSession(t *testing.T) {
	cwd := heavyTaskProject(t)
	for _, cmd := range []string{"heavy pnpm build", "heavy pnpm build > build.log 2>&1",
		"heavy pnpm --filter web build", "timeout 600 heavy pnpm build"} {
		if err := Check(cmd, cwd, "coder", false); err != nil {
			t.Errorf("%q: %s", cmd, Explain(err))
		}
	}
}

func TestHeavyBuildChainRefusedForTheOtherCommand(t *testing.T) {
	cwd := heavyTaskProject(t)
	want := Check("factory res", cwd, "coder", false)
	if want == nil {
		t.Fatal("factory res: allowed")
	}
	for _, cmd := range []string{"factory res; heavy pnpm build", "heavy pnpm build; factory res"} {
		if got := Check(cmd, cwd, "coder", false); got == nil || Explain(got) != Explain(want) {
			t.Errorf("%q: %v, want: %s", cmd, got, Explain(want))
		}
	}
}
