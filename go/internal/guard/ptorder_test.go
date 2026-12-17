package guard

import (
	"strings"
	"testing"
	"time"
)

// T-0961: PublicText.push refuses a no-push role before any scan; ptGit has a deadline that the env can lower, not raise.
func TestPtPushNoPushRefusesBeforeScan(t *testing.T) {
	pt := &publicText{cwd: "/nonexistent-dir-for-t0961", pcwdOK: true, nopush: true}
	err := pt.push("/nonexistent-dir-for-t0961", true, "origin", []string{"origin", "HEAD:factory/t-1"})
	if err == nil || !isPublicBlock(err) || !strings.Contains(err.Error(), "may not push") {
		t.Fatalf("no-push role: want a PublicBlock 'may not push', got %v", err)
	}
	pt.nopush = false // a coder reaches the scan code: the old "known only at run time" refusal comes first here
	err = pt.push("/nonexistent-dir-for-t0961", true, "origin", []string{"origin", "HEAD:factory/t-1"})
	if err == nil || strings.Contains(err.Error(), "may not push") {
		t.Fatalf("coder: want the scan path, got %v", err)
	}
}

func TestPtGitTimeoutLowerNotRaise(t *testing.T) {
	for val, want := range map[string]time.Duration{
		"1": time.Second, "0.5": 500 * time.Millisecond, "9999": ptGitTimeoutMax, "0": ptGitTimeoutMax, "x": ptGitTimeoutMax, "": ptGitTimeoutMax,
	} {
		t.Setenv("FACTORY_PT_GIT_TIMEOUT", val)
		if got := ptGitTimeout(); got != want {
			t.Errorf("FACTORY_PT_GIT_TIMEOUT=%q: got %v, want %v", val, got, want)
		}
	}
}

// T-2497 (F1 and F2 of T-1161): the frozen-repo check reads the gh repo and verb past global flags and their values,
// and the HQ parse-trouble hint sees a gh write past its flags in every repo-option spelling. Reads, and writes to a
// repo that is not frozen, keep their verdict.
func TestFrozenRepoGhGlobalFlags(t *testing.T) {
	clearTermsEnv(t)
	home := dbHome(t)
	writeExport(t, home, exportDoc{Config: map[string]string{"frozen_repos": "acme/old"}})
	t.Setenv("FACTORY_HOME", home)
	cwd := t.TempDir() // no git repo: only the named repo decides
	for _, c := range []string{
		"gh -R acme/old pr create --title x",
		"gh --hostname h -R acme/old pr create --title x",
		"gh --hostname h --repo acme/old issue create --title x",
		"gh --hostname h --repo=acme/old pr comment 1 --body x",
		"gh --hostname h -Racme/old release create v1",
		"gh -R acme/old --hostname h pr merge 1",
		"gh --color never -R acme/old --hostname h issue comment 1 --body x",
		"gh --hostname h api repos/acme/old/issues -f title=x",
		"gh --color never api repos/acme/old/issues -f title=x",
		"gh --hostname api -R acme/old pr create --title x",
		"gh -Racme/new api -H pr -q create repos/acme/old/issues -f title=x",
		"gh --color never api -H issue -q create repos/acme/old/issues -X POST",
		"gh -q api repos/acme/old/issues -f title=x",
		"gh --hostname api repos/acme/old/issues -f title=x",
		"gh -X api repos/acme/old/issues -f title=x",
	} {
		if err := Check(c, cwd, "coder", false); !isPublicBlock(err) || !strings.Contains(err.Error(), "frozen") {
			t.Errorf("%q: %v, want the frozen-repo refusal", c, err)
		}
	}
	for _, c := range []string{
		"gh --hostname h -R acme/old pr list",
		"gh --hostname h -R acme/old issue view 1",
		"gh --hostname h -R acme/new pr create --title x",
		"gh --hostname h --repo=acme/new issue comment 1 --body x",
		"gh -R acme/new --hostname h pr merge 1",
		"gh --hostname h api repos/acme/old/issues",
		"gh --color never api repos/acme/new/issues -f title=x",
	} {
		if err := Check(c, cwd, "coder", false); err != nil {
			t.Errorf("%q: %v, want allow", c, err)
		}
	}
	// F2: on HQ parse trouble the write hint sees the gh verb past the repo option in each spelling
	pub := dbHome(t)
	writeExport(t, pub, exportDoc{Config: map[string]string{"public_text_repos": "o/r"}})
	t.Setenv("FACTORY_HOME", pub)
	for _, c := range []string{
		"gh -R o/r pr create --title 'x", "gh --repo o/r pr create --title 'x",
		"gh --repo=o/r pr create --title 'x", "gh -Ro/r pr create --title 'x",
		"gh --hostname h -R o/r issue create --title 'x",
	} {
		if err := Check(c, cwd, "", true); !isPublicBlock(err) || !strings.Contains(err.Error(), "cannot be parsed") {
			t.Errorf("hq %q: %v, want the public-text parse refusal", c, err)
		}
	}
	for _, c := range []string{"echo 'unterminated", "gh-like --repo=o/r 'x"} {
		if err := Check(c, cwd, "", true); err != nil {
			t.Errorf("hq %q: %v, want allow", c, err)
		}
	}
}
