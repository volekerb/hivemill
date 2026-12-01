package affected

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAffectedBadArgs(t *testing.T) {
	f := newFixture(t)
	_, _, code := runGo(Main, "--root", f.dir)
	if code != 2 {
		t.Errorf("missing --base: exit %d, want 2", code)
	}
	_, _, code = runGo(Main, "--root", f.dir, "--base", "HEAD", "--list", "--run")
	if code != 2 {
		t.Errorf("--list with --run: exit %d, want 2", code)
	}
	_, _, code = runGo(Main, "--root", f.dir, "--base", "HEAD", "--budget", "0")
	if code != 2 {
		t.Errorf("--budget 0: exit %d, want 2", code)
	}
}

// pysrcDump prints, for each file named on the command line, the top-level units and call-site counts as the Python
// ast reports them (ci/affected.py top_units and call_sites).
const pysrcDump = `import json, sys, importlib.util
spec = importlib.util.spec_from_file_location("affected_ref", sys.argv[1])
aff = importlib.util.module_from_spec(spec)
spec.loader.exec_module(aff)
out = {}
for p in sys.argv[2:]:
    src = open(p, encoding="utf-8").read()
    try:
        units = aff.top_units(src)
        calls = aff.call_sites(src)
    except (SyntaxError, ValueError):
        out[p] = None
        continue
    out[p] = {"units": {k: [v[0], v[1], v[2]] for k, v in units.items()}, "calls": calls}
json.dump(out, sys.stdout)
`

func TestPysrcParityOnRepoSources(t *testing.T) {
	script := needPython(t, "ci/affected.py")
	root := repoRoot(t)
	var files []string
	for _, dir := range []string{"bin", "ci", "roles/hooks", "web", "scout", "tests", "plugins"} {
		_ = filepath.Walk(filepath.Join(root, dir), func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && strings.HasSuffix(p, ".py") && info.Size() < 3_000_000 {
				files = append(files, p)
			}
			return nil
		})
	}
	if len(files) == 0 {
		t.Skip("no Python sources found under the repo root")
	}
	sort.Strings(files)
	so, se, code := pyRun(t, root, append([]string{"-c", pysrcDump, script}, files...)...)
	if code != 0 {
		t.Fatalf("python reference failed: %s", se)
	}
	var ref map[string]*struct {
		Units map[string][3]any `json:"units"`
		Calls map[string]int    `json:"calls"`
	}
	if err := json.Unmarshal([]byte(so), &ref); err != nil {
		t.Fatalf("bad reference JSON: %v", err)
	}
	bad := 0
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		want := ref[p]
		units, uerr := TopUnits(string(raw))
		calls, cerr := CallSites(string(raw))
		if want == nil {
			continue // Python rejects it; the lexer may accept grammar errors, which is documented
		}
		if uerr != nil || cerr != nil {
			t.Errorf("%s: python parses it, go does not: %v %v", p, uerr, cerr)
			bad++
			continue
		}
		if len(units) != len(want.Units) {
			t.Errorf("%s: %d units, python %d", p, len(units), len(want.Units))
			bad++
			continue
		}
		for k, wu := range want.Units {
			u, ok := units[k]
			if !ok || float64(u.Start) != wu[0].(float64) || float64(u.End) != wu[1].(float64) || u.Text != wu[2].(string) {
				t.Errorf("%s: unit %q differs (go %+v, python %v)", p, k, u.Start, wu[:2])
				bad++
				break
			}
		}
		for k, n := range want.Calls {
			if calls[k] != n {
				t.Errorf("%s: call sites of %q: go %d, python %d", p, k, calls[k], n)
				bad++
				break
			}
		}
		for k, n := range calls {
			if want.Calls[k] != n {
				t.Errorf("%s: call sites of %q: go %d, python %d", p, k, n, want.Calls[k])
				bad++
				break
			}
		}
		if bad > 10 {
			t.Fatal("too many differences; stopping")
		}
	}
	t.Logf("compared %d Python files against ast", len(files))
}

func TestFnMatch(t *testing.T) {
	cases := []struct {
		path, pat string
		want      bool
	}{
		{"ci/scrub_scan.py", "ci/scrub_*", true},
		{"ci/x/scrub_scan.py", "ci/scrub_*", false},
		{"roles/hooks/a/b.py", "roles/hooks/*", true}, // `*` crosses `/`, like fnmatch
		{"roles/x-settings.json", "roles/*settings*", true},
		{".github/workflows/t.yml", ".github/*", true},
		{"a.py", "?.py", true},
		{"ab.py", "?.py", false},
		{"a1.py", "a[0-9].py", true},
		{"ax.py", "a[!0-9].py", true},
		{"a1.py", "a[!0-9].py", false},
	}
	for _, c := range cases {
		if got := FnMatch(c.path, c.pat); got != c.want {
			t.Errorf("FnMatch(%q, %q) = %v, want %v", c.path, c.pat, got, c.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{"x = 'abc\n", "x = (1,\n", "x = \"\"\"abc\n", "y = 1)\n"} {
		if _, err := TopUnits(src); err == nil {
			t.Errorf("TopUnits(%q) = nil error, want a parse error", src)
		}
	}
}
