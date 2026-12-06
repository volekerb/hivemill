package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// T-2268: the runner's own git (RealTools / gitAs, through gitx) must not run code planted in a repository's config or
// hooks, must not reach a non-https transport, and must not follow an inherited GIT_DIR. Ported from the retired
// tests/test_git_hardening.py and tests/test_git_env_hermetic.py; docs/old-chain-deletion-map.md maps each method.

// plantedRepo is a fresh repository with one commit and a marker path that any planted script appends to.
func plantedRepo(t *testing.T) (r *Runner, repo, marker string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// An inherited GIT_ALLOW_PROTOCOL would override protocol.allow, and an inherited GIT_DIR (a hook, `rebase -x`)
	// would point the plain-git setup below at the developer's own repository. t.Setenv registers the restore.
	// Inherited -c settings (GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT) or GIT_TEMPLATE_DIR would break the plain-git controls.
	for _, k := range []string{"GIT_ALLOW_PROTOCOL", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
		"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_TEMPLATE_DIR"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("LC_ALL", "C") // the transport test matches git's English refusal text
	r, _ = testRunner(t, "")
	repo = t.TempDir()
	marker = filepath.Join(t.TempDir(), "marker")
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	return r, repo, marker
}

// plantScript writes an executable that records that it ran, and returns its path.
func plantScript(t *testing.T, path, marker string) string {
	t.Helper()
	writeT(t, path, "#!/bin/sh\necho ran >> '"+marker+"'\n", 0o755)
	return path
}

func assertNotRan(t *testing.T, marker, what string) {
	t.Helper()
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("%s ran", what)
	}
}

// TestRunnerGitSkipsPlantedHookAndFsmonitor ports test_reference_transaction_hook_not_run_by_tick,
// test_fsmonitor_config_is_refused_and_overridden and its control test_hook_runs_without_the_override.
func TestRunnerGitSkipsPlantedHookAndFsmonitor(t *testing.T) {
	r, repo, marker := plantedRepo(t)
	plantScript(t, filepath.Join(repo, ".git", "hooks", "reference-transaction"), marker)
	fsmMarker := marker + "-fsmonitor"
	gitT(t, repo, "config", "core.fsmonitor", plantScript(t, filepath.Join(t.TempDir(), "fsm.sh"), fsmMarker))
	git := RealTools(r.Env).Git
	for _, args := range [][]string{{"update-ref", "refs/heads/zz", "HEAD"}, {"status", "--porcelain"}} {
		if rc, _, errs := git(repo, args...); rc != 0 {
			t.Fatalf("git %v: rc %d: %s", args, rc, errs)
		}
	}
	assertNotRan(t, marker, "planted reference-transaction hook")
	assertNotRan(t, fsmMarker, "planted core.fsmonitor")
	// Controls: plain git does run both planted scripts, so the checks above prove something.
	gitT(t, repo, "update-ref", "refs/heads/zz2", "HEAD")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("control: the planted reference-transaction hook did not run under plain git")
	}
	gitT(t, repo, "status", "--porcelain")
	if _, err := os.Stat(fsmMarker); err != nil {
		t.Fatal("control: the planted core.fsmonitor did not run under plain git")
	}
}

// TestRunnerGitRefusesNonHTTPSTransports ports test_git_protocol_and_proxy_not_executed: a git:// remote with a
// core.gitProxy, an insteadOf that rewrites https to git://, and a local path (the runner's home is live, so the file
// transport is off) are all refused before any proxy runs.
func TestRunnerGitRefusesNonHTTPSTransports(t *testing.T) {
	r, repo, marker := plantedRepo(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitT(t, filepath.Dir(bare), "init", "-q", "--bare", bare)
	gitT(t, repo, "remote", "add", "origin", "git://example.invalid/factory.git")
	gitT(t, repo, "config", "core.gitProxy", plantScript(t, filepath.Join(t.TempDir(), "p.sh"), marker))
	gitT(t, repo, "config", "url.git://example.invalid/.insteadOf", "https://example.invalid/")
	git := RealTools(r.Env).Git
	for _, args := range [][]string{{"fetch", "origin"}, {"ls-remote", "https://example.invalid/x.git"}, {"fetch", bare}} {
		rc, _, errs := git(repo, args...)
		if rc == 0 || !strings.Contains(errs, "not allowed") {
			t.Fatalf("git %v: rc %d, want a protocol refusal: %s", args, rc, errs)
		}
	}
	assertNotRan(t, marker, "core.gitProxy")
	// Control: plain git with the git transport allowed does run the planted proxy.
	ctl := exec.Command("git", "-c", "protocol.allow=always", "ls-remote", "origin")
	ctl.Dir = repo
	_ = ctl.Run() // the proxy speaks no git protocol, so ls-remote fails; only the marker matters
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("control: the planted core.gitProxy did not run under plain git")
	}
}

// TestRunnerCommitForcesSigningOff ports test_commit_gpgsign_is_forced_off: commit.gpgSign=true and a planted
// gpg.program in the repository config neither run nor fail the runner's own commit.
func TestRunnerCommitForcesSigningOff(t *testing.T) {
	r, repo, marker := plantedRepo(t)
	gitT(t, repo, "config", "commit.gpgSign", "true")
	gitT(t, repo, "config", "gpg.program", plantScript(t, filepath.Join(t.TempDir(), "gpg.sh"), marker))
	if rc, _, errs := gitAs(r.Env, "zz@users.noreply.github.com", repo, "commit", "-q", "--allow-empty", "-m", "signed?"); rc != 0 {
		t.Fatalf("commit: rc %d: %s", rc, errs)
	}
	assertNotRan(t, marker, "gpg.program")
}

// TestRunnerGitIgnoresInheritedGitDir ports InheritedGitDirTest and ScrubTest.test_drops_repo_pointing_vars_keeps_identity
// at the runner level: an inherited GIT_DIR / GIT_WORK_TREE never redirects the runner's git to another repository.
func TestRunnerGitIgnoresInheritedGitDir(t *testing.T) {
	r, repo, _ := plantedRepo(t)
	other := t.TempDir()
	gitT(t, other, "init", "-q", "-b", "main")
	before, err := os.ReadFile(filepath.Join(other, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	if rc, _, errs := RealTools(r.Env).Git(repo, "config", "zz.key", "here"); rc != 0 {
		t.Fatalf("git config: rc %d: %s", rc, errs)
	}
	after, err := os.ReadFile(filepath.Join(other, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("inherited GIT_DIR repository was written:\n%s", after)
	}
	own, err := os.ReadFile(filepath.Join(repo, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(own), "key = here") {
		t.Fatal("the runner's git did not write to the repository it was given")
	}
}
