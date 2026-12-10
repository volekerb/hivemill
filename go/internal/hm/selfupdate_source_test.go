package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// suRemotes makes the fix's git report these remotes (name -> url) and records the fetches.
func suRemotes(f *suFix, remotes map[string]string, fetched *[]string) {
	inner := f.r.Tools.Git
	f.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		switch args[0] {
		case "remote":
			if len(args) == 1 {
				var names []string
				for n := range remotes {
					names = append(names, n)
				}
				return 0, strings.Join(names, "\n") + "\n", ""
			}
			if u, ok := remotes[args[2]]; ok {
				return 0, u + "\n", ""
			}
			return 2, "", "no such remote"
		case "fetch":
			if fetched != nil {
				*fetched = append(*fetched, strings.Join(args, " "))
			}
		case "rev-list":
			if args[1] != "--count" {
				if !strings.HasSuffix(args[len(args)-1], "/main") {
					return 1, "", "bad ref"
				}
			}
		}
		return inner(repo, args...)
	}
}

func TestSelfUpdateSourceFindsHivemillRemoteOffMain(t *testing.T) {
	f := newSuFix(t, suOld)
	var fetched []string
	suRemotes(f, map[string]string{
		"origin":   "https://github.com/someone/elsewhere.git",
		"upstream": "https://github.com/volekerb/hivemill.git",
	}, &fetched)
	remote, slug, err := f.r.suSource()
	if err != nil || remote != "upstream" || slug != "volekerb/hivemill" {
		t.Fatalf("suSource = %q %q %v", remote, slug, err)
	}
	target, _, err := f.r.suResolve(f.bin)
	if err != nil || target != suMid {
		t.Fatalf("suResolve = %q %v", target, err)
	}
	if len(fetched) != 1 || fetched[0] != "fetch upstream main" {
		t.Fatalf("fetched %v, want fetch upstream main", fetched)
	}
}

func TestSelfUpdateSourceNotTrackingReportedInHealth(t *testing.T) {
	f := newSuFix(t, suOld)
	var fetched []string
	suRemotes(f, map[string]string{"origin": "https://github.com/someone/elsewhere.git"}, &fetched)
	if _, _, err := f.r.suResolve(f.bin); !errors.Is(err, errSuNoSource) {
		t.Fatalf("suResolve err = %v, want no source", err)
	}
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib}); !errors.Is(err, errSuNoSource) {
		t.Fatalf("SelfUpdate err = %v", err)
	}
	if len(fetched) != 0 {
		t.Fatalf("fetched %v: the update must do nothing", fetched)
	}
	if b, _ := os.ReadFile(filepath.Join(f.state, "build.json")); !strings.Contains(string(b), suOld) {
		t.Fatalf("build.json changed: %s", b)
	}
	now := time.Now()
	f.r.Store = (func() *SQLite { _, s := testRunner(t, ""); return s })()
	b := f.r.SelfBuild(now)
	if !b.NoSource {
		t.Fatalf("SelfBuild = %+v", b)
	}
	line := b.Line()
	for _, want := range []string{"update source not tracking main", "no remote of", "add the hivemill repo as a remote", "reinstall from a clone"} {
		if !strings.Contains(line, want) {
			t.Errorf("line lacks %q: %s", want, line)
		}
	}
	a := f.r.buildBehindAlert([]BuildState{b}, "", nil)
	if a == nil || strings.Count(a.Text, "add the hivemill repo as a remote") != 1 || !strings.Contains(a.Text, "not tracking main") {
		t.Fatalf("alert = %+v", a)
	}
	// not a git checkout at all
	f.r.Tools.Git = func(string, ...string) (int, string, string) { return 128, "", "fatal: not a git repository" }
	if _, _, err := f.r.suSource(); !errors.Is(err, errSuNoSource) || !strings.Contains(err.Error(), "not a git checkout") {
		t.Fatalf("non-git err = %v", err)
	}
}

func TestSelfUpdateSourceTrackingMainUnchanged(t *testing.T) {
	f := newSuFix(t, suOld)
	var fetched []string
	suRemotes(f, map[string]string{"origin": "https://github.com/volekerb/hivemill.git"}, &fetched)
	target, installed, err := f.r.suResolve(f.bin)
	if err != nil || target != suMid || installed != suOld {
		t.Fatalf("suResolve = %q %q %v", target, installed, err)
	}
	if len(fetched) != 1 || fetched[0] != "fetch origin main" {
		t.Fatalf("fetched %v", fetched)
	}
	f.r.Store = (func() *SQLite { _, s := testRunner(t, ""); return s })()
	if b := f.r.SelfBuild(time.Now()); b.NoSource {
		t.Fatalf("tracking install reported not tracking: %+v", b)
	}
}
