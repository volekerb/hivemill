package affected

import (
	"encoding/json"
	"os"
	"reflect"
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

// Frozen AST results exercise syntax independently of the files still in this checkout.
func TestPysrcContracts(t *testing.T) {
	b, err := os.ReadFile("testdata/pysrc.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Source string
		Units        map[string]Unit
		Calls        map[string]int
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 36 {
		t.Fatalf("contracts: %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			units, err := TopUnits(c.Source)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(units, c.Units) {
				t.Fatalf("units: %#v; want %#v", units, c.Units)
			}
			calls, err := CallSites(c.Source)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(calls, c.Calls) {
				t.Fatalf("calls: %#v; want %#v", calls, c.Calls)
			}
		})
	}
}

func TestFnMatch(t *testing.T) {
	cases := []struct {
		path, pat string
		want      bool
	}{
		{"ci/scrub_allowlist.txt", "ci/scrub_*", true},
		{"ci/x/scrub_allowlist.txt", "ci/scrub_*", false},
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
