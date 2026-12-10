package hm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	suOld = "1111111111111111111111111111111111111111"
	suMid = "2222222222222222222222222222222222222222"
	suNew = "3333333333333333333333333333333333333333"
)

type suFix struct {
	r        *Runner
	bin, lib string
	state    string
	calls    []string
	runs     string // gh run list output
	buildRC  int
	smokeOut string
	smokeRC  int
	instVer  string
}

func newSuFix(t *testing.T, installed string) *suFix {
	t.Helper()
	f := &suFix{smokeRC: 0, instVer: installed}
	if installed == "" {
		f.instVer = strings.Repeat("0", 40)
	}
	home, uh := t.TempDir(), t.TempDir()
	f.bin, f.lib = filepath.Join(uh, "bin"), filepath.Join(uh, "lib")
	os.MkdirAll(f.bin, 0o755)
	os.MkdirAll(f.lib, 0o755)
	os.WriteFile(filepath.Join(f.bin, "hivemill"), []byte("old-hm"), 0o755)
	os.WriteFile(filepath.Join(f.lib, "worker-guard"), []byte("old-guard"), 0o755)
	e := Env{Home: home, UserHome: uh}
	f.state = e.StateDir()
	os.MkdirAll(f.state, 0o755)
	if installed != "" {
		os.WriteFile(filepath.Join(f.state, "build.json"), []byte(`{"installed":"`+installed+`"}`), 0o644)
	}
	f.runs = `[{"status":"completed","conclusion":"failure","headSha":"` + suNew + `"},{"status":"completed","conclusion":"success","headSha":"` + suMid + `"},{"status":"completed","conclusion":"success","headSha":"` + suOld + `"}]`
	f.smokeOut = "hivemill dev (git " + suMid[:12] + ")"
	suFindGo = func(*Runner) (string, error) { return "/fake/go", nil }
	t.Cleanup(func() { suFindGo = func(r *Runner) (string, error) { return r.findGo() } })
	f.r = &Runner{Env: e, Tools: Tools{
		Git: func(repo string, args ...string) (int, string, string) {
			f.calls = append(f.calls, "git "+strings.Join(args, " "))
			switch args[0] {
			case "fetch":
				return 0, "", ""
			case "remote":
				if len(args) == 1 {
					return 0, "origin\n", ""
				}
				return 0, "https://github.com/zz-test/hivemill.git\n", ""
			case "rev-list":
				if args[1] == "--count" {
					return 0, "2\n", ""
				}
				return 0, suNew + "\n" + suMid + "\n" + suOld + "\n", ""
			case "merge-base": // --is-ancestor TARGET INSTALLED
				if args[2] == args[3] || (args[2] == suOld && args[3] == suMid) {
					return 0, "", ""
				}
				return 1, "", ""
			case "rev-parse":
				return 0, "treehash\n", ""
			case "worktree":
				if args[1] == "add" {
					os.MkdirAll(args[3], 0o755)
				}
				return 0, "", ""
			}
			return 1, "", "unexpected"
		},
		GH: func(_ string, args ...string) (int, string, string) { return 0, f.runs, "" },
		Sh: func(dir string, _ time.Duration, env []string, argv ...string) (int, string) {
			f.calls = append(f.calls, "sh "+strings.Join(argv, " "))
			if len(argv) > 1 && argv[1] == "build" {
				if f.buildRC != 0 {
					return f.buildRC, "boom"
				}
				for i, a := range argv {
					if a == "-o" {
						os.WriteFile(argv[i+1], []byte("new-"+filepath.Base(argv[i+1])), 0o755)
					}
				}
				return 0, ""
			}
			if strings.HasPrefix(argv[0], f.bin) { // the installed binary
				return 0, "hivemill dev (git " + f.instVer[:12] + ")"
			}
			return f.smokeRC, f.smokeOut
		},
	}}
	return f
}

func (f *suFix) installedBytes(t *testing.T) (string, string) {
	a, _ := os.ReadFile(filepath.Join(f.bin, "hivemill"))
	b, _ := os.ReadFile(filepath.Join(f.lib, "worker-guard"))
	return string(a), string(b)
}

func TestSelfUpdateInstalls(t *testing.T) {
	f := newSuFix(t, suOld)
	var out bytes.Buffer
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Out: &out}); err != nil {
		t.Fatal(err)
	}
	a, b := f.installedBytes(t)
	if !strings.HasPrefix(a, "new-") || !strings.HasPrefix(b, "new-") {
		t.Fatalf("binaries not swapped: %q %q", a, b)
	}
	if p, _ := os.ReadFile(filepath.Join(f.state, "builds", "previous", "hivemill")); string(p) != "old-hm" {
		t.Fatalf("previous hivemill = %q", p)
	}
	if p, _ := os.ReadFile(filepath.Join(f.state, "builds", "previous", "worker-guard")); string(p) != "old-guard" {
		t.Fatalf("previous guard = %q", p)
	}
	raw, err := os.ReadFile(filepath.Join(f.state, "build.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"installed": "` + suMid + `"`, `"previous": "` + suOld + `"`, `"pending_restart": true`, `"at":`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("build.json lacks %s: %s", want, raw)
		}
	}
	// up to date: nothing changes
	g := newSuFix(t, suMid)
	before, _ := os.ReadFile(filepath.Join(g.state, "build.json"))
	out.Reset()
	if err := g.r.SelfUpdate(SelfUpdateOpts{BinDir: g.bin, LibDir: g.lib, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "up to date") {
		t.Fatalf("output %q", out.String())
	}
	a, b = g.installedBytes(t)
	after, _ := os.ReadFile(filepath.Join(g.state, "build.json"))
	if a != "old-hm" || b != "old-guard" || string(before) != string(after) {
		t.Fatal("an up-to-date home changed")
	}
	for _, c := range g.calls {
		if strings.Contains(c, "worktree") || strings.Contains(c, " build ") {
			t.Fatalf("up to date still built: %s", c)
		}
	}
}

func TestSelfUpdateRefuses(t *testing.T) {
	// the red newest commit is never picked: the target is the green one behind it (smoke checks suMid, not suNew)
	f := newSuFix(t, suOld)
	f.smokeOut = "hivemill dev (git " + suNew[:12] + ")" // a binary of the red commit fails the smoke
	err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib})
	if err == nil || !strings.Contains(err.Error(), "smoke") {
		t.Fatalf("want smoke failure, got %v", err)
	}
	if a, b := f.installedBytes(t); a != "old-hm" || b != "old-guard" {
		t.Fatal("failed smoke changed the install")
	}
	if _, err := os.Stat(filepath.Join(f.state, "build.json")); err != nil {
		t.Fatal("build.json removed")
	}
	if raw, _ := os.ReadFile(filepath.Join(f.state, "build.json")); strings.Contains(string(raw), suMid) {
		t.Fatal("build.json moved on a failed smoke")
	}

	g := newSuFix(t, suOld)
	g.buildRC = 2
	err = g.r.SelfUpdate(SelfUpdateOpts{BinDir: g.bin, LibDir: g.lib})
	if err == nil || !strings.Contains(err.Error(), "build") {
		t.Fatalf("want build failure, got %v", err)
	}
	if a, b := g.installedBytes(t); a != "old-hm" || b != "old-guard" {
		t.Fatal("failed build changed the install")
	}

	// no commit with a passed CI: nothing to pick
	h := newSuFix(t, suOld)
	h.runs = `[{"status":"completed","conclusion":"failure","headSha":"` + suNew + `"},{"status":"in_progress","conclusion":"","headSha":"` + suMid + `"}]`
	err = h.r.SelfUpdate(SelfUpdateOpts{BinDir: h.bin, LibDir: h.lib})
	if err == nil || !strings.Contains(err.Error(), "pick") {
		t.Fatalf("want pick failure, got %v", err)
	}

	// a failed fetch
	k := newSuFix(t, suOld)
	git := k.r.Tools.Git
	k.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "fetch" {
			return 1, "", "offline"
		}
		return git(repo, args...)
	}
	err = k.r.SelfUpdate(SelfUpdateOpts{BinDir: k.bin, LibDir: k.lib})
	if err == nil || !strings.Contains(err.Error(), "fetch") {
		t.Fatalf("want fetch failure, got %v", err)
	}
	if a, _ := k.installedBytes(t); a != "old-hm" {
		t.Fatal("failed fetch changed the install")
	}
}

func TestSelfUpdateCheck(t *testing.T) {
	f := newSuFix(t, suOld)
	var out bytes.Buffer
	if err := f.r.SelfUpdate(SelfUpdateOpts{Check: true, BinDir: f.bin, LibDir: f.lib, Out: &out}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"installed " + suOld[:12], "target " + suMid[:12], "commits behind 2"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q: %s", want, out.String())
		}
	}
	if a, b := f.installedBytes(t); a != "old-hm" || b != "old-guard" {
		t.Fatal("--check changed the install")
	}
	if _, err := os.Stat(filepath.Join(f.state, "builds")); err == nil {
		t.Fatal("--check built something")
	}
}

// A runner whose gate is local has no tests.yml push runs: the green head of its own main CI is the commit to install.
func TestSelfUpdatePicksLocalMainCIGreen(t *testing.T) {
	f := newSuFix(t, suOld)
	f.runs = `[]`
	if _, _, err := f.r.suResolve(f.bin); err == nil || !strings.Contains(err.Error(), "no recent main commit") {
		t.Fatalf("no push run and no local green: err = %v", err)
	}
	write := func(m mainCI) {
		t.Helper()
		if err := f.r.saveMainCI(&m); err != nil {
			t.Fatal(err)
		}
	}
	write(mainCI{Project: "other", Slug: "zz-test/else", Green: suNew}) // another repo's green head is not ours
	if _, _, err := f.r.suResolve(f.bin); err == nil {
		t.Fatal("the green head of another repo was picked")
	}
	write(mainCI{Project: "factory", Slug: "ZZ-Test/hivemill", Green: suMid})
	target, _, err := f.r.suResolve(f.bin)
	if err != nil || target != suMid {
		t.Fatalf("target = %q, %v; want the local green head", target, err)
	}
	// a failed push run of the same head decides before the local record
	f.runs = `[{"status":"completed","conclusion":"failure","headSha":"` + suMid + `"}]`
	if _, _, err := f.r.suResolve(f.bin); err == nil {
		t.Fatal("a head with a failed push run was picked")
	}
	// gh cannot be read: the local green head still serves
	f.r.Tools.GH = func(string, ...string) (int, string, string) { return 1, "", "no network" }
	if target, _, err := f.r.suResolve(f.bin); err != nil || target != suMid {
		t.Fatalf("gh down: target = %q, %v", target, err)
	}
}
