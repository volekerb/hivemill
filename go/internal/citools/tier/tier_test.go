package tier

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func baseFixture(t *testing.T) *fixture {
	f := newFixture(t)
	for name, text := range map[string]string{
		"go/x.go": "package x\n", "roles/role.md": "# role\n", "roles/hooks/h.sh": "echo\n",
		".github/workflows/t.yml": "name: t\n", "ci/gate.sh": "echo\n",
		"docs/a.md": "# a\n[b](b.md)\n", "docs/b.md": "# b\n", "README.md": "hi\n",
	} {
		f.write(name, text)
	}
	f.commit("base")
	return f
}

func TestNativeTierPlans(t *testing.T) {
	for _, c := range []struct{ path, text, tier, mode string }{
		{"docs/a.md", "# changed\n", "docs", "docs"},
		{"README.md", "changed\n", "docs", "docs"},
		{"go/x.go", "package x\n// changed\n", "normal", "full"},
		{"go/prompt.md", "instructions\n", "normal", "full"},
		{"roles/role.md", "instructions\n", "normal", "full"},
		{"docs/tool.sh", "echo changed\n", "normal", "full"},
		{"roles/hooks/h.sh", "echo changed\n", "risky", "full"},
		{".github/workflows/t.yml", "name: changed\n", "risky", "full"},
		{"ci/gate.sh", "echo changed\n", "risky", "full"},
		{"newdir/a.txt", "new\n", "risky", "full"},
		{"go/boundary.go", strings.Repeat("// line\n", 600), "normal", "full"},
		{"go/large.go", strings.Repeat("// line\n", 601), "risky", "full"},
		{"docs/blob.bin", "\x00binary\x00", "risky", "full"},
		{"", "", "normal", "full"},
	} {
		t.Run(c.path, func(t *testing.T) {
			f := baseFixture(t)
			base := f.git("rev-parse", "HEAD")
			if c.path != "" {
				f.write(c.path, c.text)
			}
			head := f.commit("head")
			out, errs, rc := runGo(Main, "classify", "--root", f.dir, "--base", base, "--head", head)
			kv := parseKV(out)
			goRun := "true"
			if c.mode == "docs" {
				goRun = "false"
			}
			if rc != 0 || kv["tier"] != c.tier || kv["mode"] != c.mode || kv["go"] != goRun || kv["modules"] != "" {
				t.Fatalf("rc=%d out=%s err=%s", rc, out, errs)
			}
		})
	}
}

func parseKV(s string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestTierDocsCheckProblems(t *testing.T) {
	f := baseFixture(t)
	base := f.git("rev-parse", "HEAD")
	f.write("docs/bad.md", "# bad\n[missing](nope.md)\n[ok](b.md#x)\n[web](https://x.invalid/a)\n```\n[in fence](zzz.md)\n```\n~~~\nopen fence\n")
	f.write("docs/bad2.md", "```\nnever closed\n[x](y.md)\n")
	head := f.commit("head")
	full := []string{"docs-check", "--root", f.dir, "--base", base, "--head", head}
	gso, gse, gcode := runGo(Main, full...)
	if gso != "docs-check: FAILED\n" {
		t.Errorf("unexpected stdout: %s", gso)
	}
	if gcode != 1 || !strings.Contains(gse, "link target nope.md does not exist") || !strings.Contains(gse, "unbalanced code fence") {
		t.Errorf("docs-check did not report the problems: exit %d %q", gcode, gse)
	}
}

// Python's lstrip() and \s are Unicode: a fence indented with NBSP still counts, and a link target ends at NBSP.
func TestTierDocsCheckUnicodeWhitespace(t *testing.T) {
	f := baseFixture(t)
	base := f.git("rev-parse", "HEAD")
	f.write("docs/nbsp-fence.md", "# a\n\u00a0```\n[x](gone.md)\n")
	f.write("docs/ideographic-fence.md", "# a\n\u3000~~~\ntext\n\u3000~~~\n[y](gone2.md)\n")
	f.write("docs/fs-fence.md", "# a\n\x1c```\nopen\n")
	f.write("docs/nbsp-link.md", "# a\n[z](nope.md\u00a0tail)\n[w](b.md\u2003x)\n")
	f.write("docs/dotless.md", "# a\n[v](\u0131tem.md)\n[u](\u0130tem:x)\n")
	head := f.commit("head")
	full := []string{"docs-check", "--root", f.dir, "--base", base, "--head", head}
	gso, gse, gcode := runGo(Main, full...)
	if gso != "docs-check: FAILED\n" {
		t.Errorf("unexpected stdout: %s", gso)
	}
	if gcode != 1 {
		t.Fatalf("expected doc errors, exit %d", gcode)
	}
	for _, want := range []string{"nbsp-fence.md: unbalanced code fence", "fs-fence.md: unbalanced code fence", "nope.md does not exist", "gone2.md does not exist"} {
		if !strings.Contains(gse, want) {
			t.Errorf("stderr lacks %q: %q", want, gse)
		}
	}
	if strings.Contains(gse, "ideographic-fence.md: unbalanced") {
		t.Errorf("a balanced fence indented with U+3000 was reported: %q", gse)
	}
}

func TestTierOutputFiles(t *testing.T) {
	f := baseFixture(t)
	base := f.git("rev-parse", "HEAD")
	f.write("go/x.go", "package x\n// changed\n")
	head := f.commit("head")
	dir := t.TempDir()
	only, gh := filepath.Join(dir, "only"), filepath.Join(dir, "output")
	t.Setenv("GITHUB_OUTPUT", gh)
	out, errs, rc := runGo(Main, "classify", "--root", f.dir, "--base", base, "--head", head, "--only-file", only, "--github-output")
	if rc != 0 {
		t.Fatal(errs)
	}
	selection, err := os.ReadFile(only)
	if err != nil || len(selection) != 0 {
		t.Fatalf("obsolete selection: %q %v", selection, err)
	}
	output, err := os.ReadFile(gh)
	if err != nil || string(output) != out || parseKV(out)["go"] != "true" {
		t.Fatalf("output: %q %v", output, err)
	}
}

// An undecidable diff gets the whole suite, never a skip (r1).
func TestTierFallbackIsFull(t *testing.T) {
	f := baseFixture(t)
	so, se, code := runGo(Main, "classify", "--root", f.dir, "--base", "no-such-ref", "--head", "HEAD")
	if code != 0 {
		t.Fatalf("exit %d, want 0 with a full-suite fallback", code)
	}
	for _, want := range []string{"tier=risky", "mode=full", "go=true", "reason=classifier error"} {
		if !strings.Contains(so, want) {
			t.Errorf("output %q lacks %q", so, want)
		}
	}
	if !strings.Contains(se, "::warning::ci_tier could not classify") {
		t.Errorf("stderr %q lacks the warning", se)
	}
}

func TestTierUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"classify"}, {"classify", "--base"}} {
		if _, _, code := runGo(Main, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	f := baseFixture(t)
	if _, _, code := runGo(Main, "docs-check", "--root", f.dir, "--base", "HEAD", "--github-output"); code != 2 {
		t.Errorf("docs-check with a classify-only flag: exit %d, want 2", code)
	}
}

// ci-tier runs from the BASE commit in CI: the documented build set (go.mod, go.sum, cmd/ci-tier and the two packages
// it imports) must build on its own and give the same answer as the native command.
func TestBuildFromBaseSubset(t *testing.T) {
	goDir := filepath.Join(repoRoot(t), "go")
	build := t.TempDir()
	for _, rel := range []string{"go.mod", "go.sum", "cmd/ci-tier", "internal/citools/affected", "internal/citools/tier"} {
		copyTree(t, filepath.Join(goDir, rel), filepath.Join(build, rel))
	}
	bin := filepath.Join(t.TempDir(), "ci-tier")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/ci-tier")
	cmd.Dir = build
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the base-commit build set does not build: %v\n%s", err, out)
	}
	f := baseFixture(t)
	base := f.git("rev-parse", "HEAD")
	f.write("roles/hooks/h.sh", "echo 2\n")
	head := f.commit("head")
	args := []string{"classify", "--root", f.dir, "--base", base, "--head", head}
	pso, _, _ := runGo(Main, args...)
	out, err := exec.Command(bin, args...).Output()
	if err != nil || string(out) != pso || !strings.Contains(pso, "tier=risky") {
		t.Errorf("built binary: %q (%v), expected %q", out, err, pso)
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}
