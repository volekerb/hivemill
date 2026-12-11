package hm

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestProofWrongReason(t *testing.T) {
	files := SpecFiles("FILES: go/internal/newpkg/new.go")
	for name, c := range map[string]struct {
		rc   int
		out  string
		want bool
	}{
		"not found":      {127, "bash: line 1: zz-tool: command not found\n", true},
		"not executable": {126, "bash: ./x.sh: Permission denied\n", true},
		"syntax":         {2, "bash: -c: line 1: syntax error near unexpected token `)'\n", true},
		"outside module": {1, "go: cannot find main module, but found .git/config in /x\n", true},
		"prefix":         {1, "pattern ./internal/hm/...: directory prefix internal/hm does not contain main module\n", true},
		"no packages":    {1, "go: warning: \"./zz/...\" matched no packages\nno packages to test\n", true},
		"missing path":   {2, "grep: docs/zz.md: No such file or directory\n", true},
		"added by task":  {1, "stat ./internal/newpkg: directory not found\n", false},
		"passes":         {0, "zz: command not found\n", false},
		"fails":          {1, "--- FAIL: TestX\n", false},
		"timeout":        {124, "bash: line 1: zz: command not found\n", false},
	} {
		if got := ProofWrongReason(c.rc, c.out, files) != ""; got != c.want {
			t.Errorf("%s: refused %v, want %v", name, got, c.want)
		}
	}
}

func TestProofWrongReasonAddedScriptAndNoFiles(t *testing.T) {
	files := SpecFiles("FILES: ci/new-check.sh")
	none := SpecFiles("")
	for name, c := range map[string]struct {
		rc    int
		out   string
		files map[string]bool
		want  bool
	}{
		"bash script added":   {127, "bash: ci/new-check.sh: No such file or directory\n", files, false},
		"dot script added":    {127, "bash: line 1: ./ci/new-check.sh: No such file or directory\n", files, false},
		"script not exec":     {126, "bash: ./ci/new-check.sh: Permission denied\n", files, false},
		"other script":        {127, "bash: ci/other.sh: No such file or directory\n", files, true},
		"no files, path":      {127, "bash: ci/other.sh: No such file or directory\n", none, false},
		"no files, 126":       {126, "bash: ./x.sh: Permission denied\n", none, false},
		"no files, grep":      {2, "grep: docs/zz.md: No such file or directory\n", none, false},
		"no files, go pkgs":   {1, "no packages to test\n", none, false},
		"no files, program":   {127, "bash: line 1: zz-tool: command not found\n", none, true},
		"no files, syntax":    {2, "bash: -c: line 1: syntax error near unexpected token `)'\n", none, true},
		"no files, outside":   {1, "go: cannot find main module\n", none, true},
		"files, bare program": {127, "bash: line 1: zz-tool: command not found\n", files, true},
	} {
		if got := ProofWrongReason(c.rc, c.out, c.files) != ""; got != c.want {
			t.Errorf("%s: refused %v, want %v", name, got, c.want)
		}
	}
}

func TestProofDryRunProblems(t *testing.T) {
	dir := t.TempDir()
	acc := "1. a - cmd:zz-no-such-tool --x => exit 0\n2. b - cmd:false => exit 0\n3. c - cmd:true => exit 0\n" +
		"4. d - test:TestSome\n5. e - test:cd . && zz-no-such-tool2\n6. f - manual:eyes"
	var ran []int
	probs := ProofDryRunProblems("", acc, time.Minute, func(c Criterion) (int, string) {
		ran = append(ran, c.ID)
		return DryRunProof(context.Background(), dir, c.Kind, c.Proof, 10*time.Second)
	})
	if len(probs) != 2 || !strings.HasPrefix(probs[0], "criterion 1:") || !strings.HasPrefix(probs[1], "criterion 5:") {
		t.Fatalf("problems: %q", probs)
	}
	if len(ran) != 4 || ran[0] != 1 || ran[3] != 5 {
		t.Errorf("ran %v: only cmd: and shell test: proofs run", ran)
	}
	if ProofDryRunProblems("", acc, 0, nil) != nil {
		t.Error("limit 0 is off")
	}
	// pipefail, as the gate runs a cmd: proof
	if rc, _ := DryRunProof(context.Background(), dir, "cmd", "true | false | true", time.Minute); rc != 1 {
		t.Errorf("cmd: runs with pipefail: exit %d", rc)
	}
	if rc, _ := DryRunProof(context.Background(), dir, "cmd", "sleep 30", 200*time.Millisecond); rc != 124 {
		t.Errorf("a proof over its limit: exit %d, want 124", rc)
	}
}

func TestProofDryRunMissingNodeModules(t *testing.T) {
	out := " WARN  Local package.json exists, but node_modules missing, did you mean to install?\nsh: 1: prisma: command not found\n"
	files := SpecFiles("FILES: apps/web/src/x.ts")
	for _, f := range []map[string]bool{files, SpecFiles("")} {
		if why := ProofWrongReason(127, out, f); why != "" {
			t.Errorf("missing node_modules is not a spec defect: %s", why)
		}
	}
	acc := "1. a - cmd:pnpm build => exit 0"
	probs := ProofDryRunProblems("", acc, time.Minute, func(Criterion) (int, string) { return 127, out })
	if len(probs) != 0 {
		t.Errorf("problems: %q", probs)
	}
}

func TestProofDryRunTypoStillRefused(t *testing.T) {
	out := "sh: 1: zz-no-such-tool: command not found\n"
	for _, f := range []map[string]bool{SpecFiles("FILES: apps/web/src/x.ts"), SpecFiles("")} {
		if ProofWrongReason(127, out, f) == "" {
			t.Error("a typo in the program name must stay refused")
		}
	}
	warn := " WARN  Local package.json exists, but node_modules missing, did you mean to install?\n"
	if ProofWrongReason(2, warn+"bash: -c: line 1: syntax error near unexpected token `)'\n", nil) == "" {
		t.Error("a syntax error stays refused beside the missing node_modules warning")
	}
	acc := "1. a - cmd:pnpm zz-typo => exit 0"
	probs := ProofDryRunProblems("", acc, time.Minute, func(Criterion) (int, string) { return 127, out })
	if len(probs) != 1 {
		t.Errorf("problems: %q", probs)
	}
}

func TestProofDryRunLimitConfig(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 120 * time.Second, "30": 30 * time.Second, "0": 0, "off": 0, "zz": 120 * time.Second} {
		if got := ProofDryRunLimit(func(string) string { return v }); got != want {
			t.Errorf("%q: %v want %v", v, got, want)
		}
	}
}
