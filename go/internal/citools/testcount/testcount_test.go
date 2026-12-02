package testcount

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// treeWith writes a tree with tests/ modules (name -> source) and returns its root.
func treeWith(t *testing.T, mods map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, src := range mods {
		if err := os.WriteFile(filepath.Join(dir, "tests", name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func goTree(t *testing.T, goSrc string) string {
	tree := treeWith(t, map[string]string{"test_poison.py": "raise RuntimeError('Python must not run')\n"})
	gd := filepath.Join(tree, "go")
	if err := os.MkdirAll(gd, 0755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(gd, "go.mod"), []byte("module fixture\n\ngo 1.21\n"), 0644)
	os.WriteFile(filepath.Join(gd, "x_test.go"), []byte(goSrc), 0644)
	return tree
}

const goTests = `package fixture

import "testing"

func TestOne(t *testing.T)   {}
func TestTwo(t *testing.T)   {}
func TestThree(t *testing.T) {}
func FuzzParse(f *testing.F) { f.Add("a"); f.Fuzz(func(t *testing.T, s string) {}) }
func BenchmarkX(b *testing.B) {}
func helperTestNot(t *testing.T) {}
`

func TestCountReportsGoTests(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not found: the Go test count needs `go test -list`")
	}
	tree := goTree(t, goTests)
	gso, gse, gcode := runGo(Main, "count", tree)
	if gcode != 0 {
		t.Fatalf("exit %d: %s", gcode, gse)
	}
	want := "4\n" // 3 tests and 1 fuzz target; the benchmark and the helper do not count
	if gso != want {
		t.Errorf("output %q, want %q", gso, want)
	}
	if out, _, rc := runGo(Main, "count", filepath.Join(tree, "go")); rc != 0 || out != "4\n" {
		t.Fatalf("root module: %d %q", rc, out)
	}
	// Without a Go module the count is zero; Python files are never imported.
	plain := treeWith(t, map[string]string{"test_poison.py": "raise RuntimeError('must not run')\n"})
	if out, _, _ := runGo(Main, "count", plain); out != "0\n" {
		t.Errorf("no go dir: %q", out)
	}
}

func TestCountGoFailsOnBrokenModule(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not found")
	}
	tree := goTree(t, "package fixture\n\nfunc broken( {\n")
	out, se, code := runGo(Main, "count", tree)
	if code != 2 || out != "" || !strings.Contains(se, "go test -list failed") {
		t.Errorf("a Go module that does not build must fail the count: exit %d %q %q", code, out, se)
	}
}

func TestCheckExpectedOutcomes(t *testing.T) {
	dir := t.TempDir()
	bodies := map[string]string{
		"none":        "nothing special\n",
		"bypass":      "text\ntests-removed: moved to go\nmore\n",
		"indented":    "  TESTS-REMOVED:   spaced reason  \n",
		"empty":       "tests-removed:\n",
		"inline only": "see tests-removed: not at line start\n",
		// Whitespace-only reasons must not pass (G8).
		"nbsp only":      "tests-removed:\u00a0\u00a0\n",
		"space nbsp":     "tests-removed:  \u00a0\n",
		"ideographic":    "tests-removed:\u3000reason\n",
		"em space only":  "tests-removed: \u2003 \n",
		"fs only":        "tests-removed:\x1c\n",
		"vt only":        "tests-removed:\x0b\n",
		"nel only":       "tests-removed: \u0085\n",
		"unicode reason": "tests-removed: \u00e9t\u00e9 \u2003\n",
	}
	for name, body := range bodies {
		for _, nums := range [][2]string{{"10", "10"}, {"10", "12"}, {"10", "9"}, {"0", "0"}} {
			t.Run(name+"/"+nums[0]+"-"+nums[1], func(t *testing.T) {
				bf := filepath.Join(dir, "body.txt")
				os.WriteFile(bf, []byte(body), 0o644)
				gso, _, gcode := runGo(Main, "check", "--base", nums[0], "--pr", nums[1], "--body-file", bf)
				base, _ := strconv.Atoi(nums[0])
				pr, _ := strconv.Atoi(nums[1])
				allowed := name == "bypass" || name == "indented" || name == "unicode reason"
				want := 1
				if pr >= base || allowed {
					want = 0
				}
				if gcode != want {
					t.Errorf("exit %d, want %d: %s", gcode, want, gso)
				}
			})
		}
	}
	// an unreadable body file counts as an empty body
	gso, _, gcode := runGo(Main, "check", "--base", "5", "--pr", "4", "--body-file", filepath.Join(dir, "absent"))
	if gcode != 1 {
		t.Errorf("absent body: exit %d %q", gcode, gso)
	}
}

// A reason made only of non-ASCII whitespace is no reason: the gate must still fail (Python's \S is Unicode).
func TestBypassRejectsUnicodeWhitespaceReason(t *testing.T) {
	dir := t.TempDir()
	bf := filepath.Join(dir, "body.txt")
	for _, empty := range []string{"tests-removed:\u00a0\u00a0\n", "tests-removed:  \u00a0\n", "tests-removed: \u2003\n", "tests-removed:\x1c\n", "tests-removed:\x0b\n"} {
		os.WriteFile(bf, []byte(empty), 0o644)
		if _, _, code := runGo(Main, "check", "--base", "10", "--pr", "9", "--body-file", bf); code != 1 {
			t.Errorf("body %q: exit %d, want 1 (no reason given)", empty, code)
		}
	}
	os.WriteFile(bf, []byte("tests-removed:\u00e9\n"), 0o644)
	if _, _, code := runGo(Main, "check", "--base", "10", "--pr", "9", "--body-file", bf); code != 0 {
		t.Errorf("a real non-ASCII reason must pass: exit %d", code)
	}
}

// A drop in Go tests fails the gate on its own, and the bypass line covers it (r2).
func TestCheckGoCount(t *testing.T) {
	dir := t.TempDir()
	bf := filepath.Join(dir, "body.txt")
	os.WriteFile(bf, []byte("no bypass\n"), 0o644)
	out, _, code := runGo(Main, "check", "--base", "10", "--pr", "10", "--base-go", "8", "--pr-go", "7", "--body-file", bf)
	if code != 1 || !strings.Contains(out, "go test count dropped from 8 to 7") {
		t.Errorf("go drop: exit %d %q, want 1", code, out)
	}
	out, _, code = runGo(Main, "check", "--base", "10", "--pr", "10", "--base-go", "8", "--pr-go", "9", "--body-file", bf)
	if code != 0 || !strings.Contains(out, "go-base=8 go-pr=9") {
		t.Errorf("go growth: exit %d %q, want 0", code, out)
	}
	os.WriteFile(bf, []byte("tests-removed: ported\n"), 0o644)
	if _, _, code = runGo(Main, "check", "--base", "10", "--pr", "10", "--base-go", "8", "--pr-go", "7", "--body-file", bf); code != 0 {
		t.Errorf("bypass line must allow the go drop: exit %d", code)
	}
	if _, _, code = runGo(Main, "check", "--base", "10", "--pr", "10", "--base-go", "8", "--body-file", bf); code != 2 {
		t.Errorf("--base-go without --pr-go: exit %d, want 2", code)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"count"}, {"count", ".", "--python-only"}, {"check", "--base", "-1", "--pr", "0", "--body-file", "missing"}, {"check", "--base", "1"}} {
		if _, _, code := runGo(Main, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestCountRejectsInvalidPaths(t *testing.T) {
	for _, kind := range []string{"missing", "file", "loop", "dangling-module", "module-directory", "nested-file"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := root
			var err error
			switch kind {
			case "missing":
				path = filepath.Join(root, "HEAD")
			case "file":
				path = filepath.Join(root, "file")
				err = os.WriteFile(path, []byte("not a directory"), 0600)
			case "loop":
				path = filepath.Join(root, "loop")
				err = os.Symlink("loop", path)
			case "dangling-module":
				err = os.Symlink("missing", filepath.Join(root, "go.mod"))
			case "module-directory":
				err = os.Mkdir(filepath.Join(root, "go.mod"), 0700)
			case "nested-file":
				err = os.WriteFile(filepath.Join(root, "go"), []byte("not a directory"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			out, errs, code := runGo(Main, "count", path)
			if code != 2 || out != "" || errs == "" {
				t.Fatalf("invalid input produced count evidence: exit=%d stdout=%q stderr=%q", code, out, errs)
			}
		})
	}
}
