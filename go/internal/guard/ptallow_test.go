package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-0887 review round 2: the allowlist reads like ci/scrub_scan.py's Allowlist (Unicode \w \d \s, strict UTF-8).

func recordedAllowVerdicts(t *testing.T, file string, cases [][3]string) any {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var result any
	readScannerContract(t, "allowlist_contracts.json", struct {
		File  []byte
		Cases [][3]string
	}{raw, cases}, &result)
	return result
}

func TestAllowlistRegexesAreUnicodeLikePython(t *testing.T) {
	lines := []string{
		`caf.txt:email:^[\w./-]+$  # w in a class`,
		`d.txt:email:^\w+$  # w`,
		`n.txt:email:^\d+$  # d`,
		`s.txt:email:^a\sb$  # s`,
		`W.txt:email:^\W+$  # W`,
		`D.txt:email:^\D+$  # D`,
		`S.txt:email:^a\Sb$  # S`,
		`cw.txt:email:^[\W]+$  # W in a class`,
		`cd.txt:email:^[\D]+$  # D in a class`,
		`cs.txt:email:^[\S]+$  # S in a class`,
		`neg.txt:email:^[^\w]+$  # negated class`,
		`mix.txt:email:^[\w\s]+!$  # w and s together`,
		`lit.txt:email:^[]a]+$  # leading bracket`,
		`legacy.txt:^[\w]+$  # legacy form`,
	}
	file := filepath.Join(t.TempDir(), "allow.txt")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cases [][3]string
	for _, f := range []string{"caf.txt", "d.txt", "n.txt", "s.txt", "W.txt", "D.txt", "S.txt", "cw.txt", "cd.txt", "cs.txt", "neg.txt", "mix.txt", "lit.txt", "legacy.txt"} {
		for _, v := range []string{"café.txt", "abc", "straße", "٣٤", "12", "²", "a b", "a b", "a b", "a　b", "a\x1cb", "a\x0bb", "a\x85b",
			"é", "ǅ", "ⅷ", "日本", "_", "-", "!", "a-b", "é !", "]a]", "à", "éⅠ"} {
			cases = append(cases, [3]string{f, v, "email"})
		}
	}
	want, ok := recordedAllowVerdicts(t, file, cases).([]any)
	if !ok {
		t.Fatalf("python could not load the allowlist: %v", recordedAllowVerdicts(t, file, cases))
	}
	allow, err := loadAllowlist(file)
	if err != nil {
		t.Fatal(err)
	}
	allowed := 0
	for i, c := range cases {
		got := allow.allows(c[0], c[1], c[2])
		if got {
			allowed++
		}
		if got != want[i] {
			t.Errorf("%s %q: go %v, python %v", c[0], c[1], got, want[i])
		}
	}
	if allowed == 0 || allowed == len(cases) {
		t.Errorf("%d of %d cases allowed: the corpus does not separate anything", allowed, len(cases))
	}
}

func TestAllowlistInvalidUTF8FailsLikePython(t *testing.T) {
	for name, raw := range map[string][]byte{
		"start byte":    []byte("a.txt:email:x  # r\xff\n"),
		"continuation":  []byte("# c\n\xe2\x28\xa1\n"),
		"truncated":     []byte("a.txt:email:x  # r \xe2\x82"),
		"surrogate":     []byte("\xed\xa0\x80"),
		"overlong lead": []byte("\xc0\xaf"),
		"four byte cut": []byte("ok\n\xf0\x90\x80"),
		"too large":     []byte("\xf4\x90\x80\x80"),
	} {
		file := filepath.Join(t.TempDir(), "allow.txt")
		if err := os.WriteFile(file, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := loadAllowlist(file)
		if err == nil {
			t.Errorf("%s: invalid UTF-8 loaded", name)
			continue
		}
		if _, usage := err.(*usageError); usage {
			t.Errorf("%s: %v is a usage error; Python's is a crash that fails closed", name, err)
		}
		want := recordedAllowVerdicts(t, file, [][3]string{})
		if want != "error: "+err.Error() {
			t.Errorf("%s: go %q, python %v", name, err.Error(), want)
		}
	}
}

func TestAllowlistRegexNeedingBoundaryFailsClosed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "allow.txt")
	if err := os.WriteFile(file, []byte("a.txt:email:\\bx  # boundary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAllowlist(file); err == nil || !strings.Contains(err.Error(), "bad regex") {
		t.Errorf("a \\b regex must be refused with a bad regex message, got %v", err)
	}
}

func TestAllowlistPOSIXClassRefused(t *testing.T) {
	for _, line := range []string{"a.txt:email:^[[:alpha:]]+$  # posix", "a.txt:email:^[^[:digit:]]+$  # negated posix"} {
		file := filepath.Join(t.TempDir(), "allow.txt")
		if err := os.WriteFile(file, []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAllowlist(file); err == nil || !strings.Contains(err.Error(), "bad regex") {
			t.Errorf("%q must be refused with a bad regex message, got %v", line, err)
		}
	}
}

func TestComplementTablesAreLazy(t *testing.T) {
	before := negInits.Load()
	for _, p := range []string{`^[\w./-]+$`, `^\w+\d\s$`, `^\W+$`, `^\D$`, `^\S$`} {
		if _, err := pyRegexToRE2(p); err != nil {
			t.Fatal(err)
		}
	}
	if n := negInits.Load() - before; n != 0 {
		t.Errorf("%d complement tables built for patterns with no \\W/\\D/\\S inside a class", n)
	}
	for _, c := range []struct{ p, want string }{{`[\W]`, "word"}, {`[\D]`, "digit"}, {`[\S]`, "space"}} {
		b := negInits.Load()
		if _, err := pyRegexToRE2(c.p); err != nil {
			t.Fatal(err)
		}
		if _, err := pyRegexToRE2(c.p); err != nil {
			t.Fatal(err)
		}
		if n := negInits.Load() - b; n > 1 {
			t.Errorf("%s: table built %d times", c.p, n)
		}
	}
}
