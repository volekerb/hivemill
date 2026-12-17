package guard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Section 3 tests: the cases of tests/test_worker_guard_git.py (plus the git cases of test_worker_guard.py and
// test_worker_guard_persist.py), run through Check. The expected exit is the Python one; where the decision reads the
// factory DB (git_push_pin, public text) and the DB file exists, Go delegates to the Python hook, which the tests
// accept as a decision (the delegation itself is tested with the real hook in cmd/worker-guard).

type gitFix struct {
	tmp, home, wt, scratch, link string
}

func newGitFix(t *testing.T) *gitFix {
	t.Helper()
	clearTermsEnv(t)
	unsetEnv(t, PushTaskVar) // a re-filed task's session has it set
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &gitFix{tmp: tmp, home: filepath.Join(tmp, "factory")}
	f.wt = filepath.Join(f.home, "worktrees", "G-007-T-x")
	for _, d := range []string{filepath.Join(f.home, ".git", "worktrees", "G-007-T-x"), filepath.Join(f.home, "roles"), f.wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, f.wt, ".git", "gitdir: "+f.home+"/.git/worktrees/G-007-T-x\n")
	scratch, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.scratch = scratch // outside <tmp>/factory: the worker's scratchpad
	f.link = filepath.Join(scratch, "link")
	if err := os.Symlink(f.home, f.link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmp)
	t.Setenv("FACTORY_AGENT", "coder-t-7")
	t.Setenv("WORKER_GUARD_LIVE_HOME", f.home)
	t.Setenv("WORKER_GUARD_SCRATCH", f.scratch)
	SessionID = ""
	return f
}

// check runs the hook's worker mode for role in cwd.
func (f *gitFix) check(cmd, cwd, role string) error { return Check(cmd, cwd, role, false) }

// blocked asserts a real block (exit 2) that is not a stub of a later section.
func (f *gitFix) blocked(t *testing.T, cmd, cwd, role string) error {
	t.Helper()
	err := f.check(cmd, cwd, role)
	if err == nil || IsDelegate(err) {
		t.Errorf("should block: %q (cwd %s, role %s): err = %v", cmd, cwd, role, err)
	}
	return err
}

// allowed asserts exit 0, or the fail-closed stub of a rule another task owns; never a git/shared-checkout block.
func (f *gitFix) allowed(t *testing.T, cmd, cwd, role string) {
	t.Helper()
	if err := f.check(cmd, cwd, role); err != nil && !IsDelegate(err) {
		t.Errorf("should allow: %q (cwd %s, role %s): %v", cmd, cwd, role, err)
	}
}

func TestGitSharedCheckout(t *testing.T) {
	f := newGitFix(t)
	clone := filepath.Join(f.home, "worktrees", "G-007-T-clone")
	if err := os.MkdirAll(filepath.Join(clone, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// T-0165: a clone under worktrees/ has a .git DIRECTORY but is not the live home
	f.allowed(t, "git commit -m x", clone, "coder")
	f.allowed(t, "git switch -c factory/t-x", clone, "coder")
	f.blocked(t, "git commit -m x", f.home, "coder")

	for _, cmd := range []string{"git commit -m x", "git stash", "git checkout -b foo", "git reset --hard", "git branch -D x",
		"git worktree add ../y"} {
		err := f.blocked(t, cmd, f.home, "coder")
		var gb *GitBlock
		if !errors.As(err, &gb) {
			t.Errorf("%q: err = %T %v, want a GitBlock", cmd, err, err)
			continue
		}
		msg := Explain(err)
		for _, want := range []string{"`" + cmd + "`", "own worktree", "shared checkout ~/factory (branch main)"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%q: stderr %q lacks %q", cmd, msg, want)
			}
		}
	}
	for _, cmd := range []string{"git push origin main", "git merge origin/main", "git rebase main", "git add .", "git pull",
		"git switch x", "git restore f", "git clean -fd", "git tag v1", "git branch newbranch",
		"git branch -m a b", "git config user.name x", "git update-ref -d refs/x", "git gc",
		"git worktree prune", "git frobnicate"} {
		f.blocked(t, cmd, f.home, "coder")
	}
	for _, cmd := range []string{"git log --oneline -5", "git status", "git diff", "git fetch origin", "git branch",
		"git worktree list", "git branch --list", "git branch -a", "git branch -r -v",
		"git remote -v", "git config --get user.name", "git config --list", "git show HEAD",
		"git rev-parse HEAD", "git ls-files", "git blame f", "git grep x", "git --version"} {
		if err := f.check(cmd, f.home, "coder"); err != nil {
			t.Errorf("read-only %q: %v", cmd, err)
		}
	}
	// a subdirectory of the shared checkout is shared
	f.blocked(t, "git commit -m x", filepath.Join(f.home, "roles"), "coder")
	f.blocked(t, "git commit -m x", filepath.Join(f.home, "worktrees"), "coder")
}

func TestGitWithoutOverrideTheRealHomeIsTheTarget(t *testing.T) {
	f := newGitFix(t)
	t.Setenv("WORKER_GUARD_LIVE_HOME", "")
	// the fixture home is not the live home, so the fixture checkout is not guarded
	f.allowed(t, "git commit -m x", f.home, "coder")
}

func TestGitLiveHomeOverrideNamesTheSharedCheckout(t *testing.T) {
	f := newGitFix(t)
	if homes, err := gitHomes(); err != nil || len(homes) != 1 || homes[0] != f.home {
		t.Errorf("gitHomes with WORKER_GUARD_LIVE_HOME = %v, %v; want [%s]", homes, err, f.home)
	}
}

func TestGitArchiveRefused(t *testing.T) {
	f := newGitFix(t)
	h, s := f.home, f.scratch
	rel, _ := filepath.Rel(s, h)
	for _, cmd := range []string{
		"git archive -o " + h + "/x.tar origin/main",
		"git archive --output=" + h + "/x.tar origin/main",
		"git archive -o x.tar origin/main",
		"git archive -o " + s + "/" + rel + "/x.tar origin/main",
		"git archive -o " + f.link + "/x.tar origin/main",
		"git archive -o ~/nowhere/../factory/x.tar origin/main",
		"git archive -o '~' HEAD", "git archive --output=~ HEAD", "git archive -o '~/x' HEAD",
		"git -c tar.foo.command='tee roles/pwn' archive --format=foo HEAD",
		"git --config-env=tar.foo.command=FOO archive --format=foo HEAD",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=tar.foo.command GIT_CONFIG_VALUE_0='tee x' git archive HEAD",
		"GIT_EXEC_PATH=/tmp git archive HEAD",
		"git archive --remote=origin origin/main",
		"git archive --remote origin origin/main",
		"git archive --exec=/bin/true origin/main",
		"git archive --exec /bin/true origin/main",
		"git archive -o $SCRATCH/x.tar origin/main",
		"git archive -o `pwd`/x.tar origin/main",
		"git archive --frobnicate origin/main",
		"git archive -o " + s + "/x.tar",
		"git archive -o " + h + " HEAD", "git archive --output=" + h + " HEAD",
		"git archive -o",
		"git archive origin/main | tar -x -C " + s + "/d", "git archive HEAD -- roles",
		"git archive --format=tar --prefix=p/ -o " + s + "/x.tar origin/main",
		"git archive --output " + s + "/x.tar origin/main",
		"HOME=" + s + " git archive --format=foo HEAD",
		"XDG_CONFIG_HOME=" + s + " git archive --format=foo HEAD",
		"export HOME=" + s + "; git archive --format=foo HEAD",
	} {
		f.blocked(t, cmd, h, "coder")
	}
}

func TestGitArchiveInitSharedFromAnyCwd(t *testing.T) {
	// T-0330: archive -o and git init into the shared checkout are refused from any cwd.
	f := newGitFix(t)
	h, s := f.home, f.scratch
	rel, err := filepath.Rel(s, h)
	if err != nil {
		t.Fatal(err)
	}
	relOut := filepath.Join(rel, "x.tar")
	for _, cmd := range []string{
		"git archive -o " + h + "/x.tar HEAD",
		"git init " + h + "/r",
		"git archive --output=" + h + "/x HEAD",
	} {
		f.blocked(t, cmd, f.wt, "coder")
	}
	for _, cmd := range []string{
		"git archive -o " + h + "/x.tar HEAD",
		"git archive -o $HOME/factory/x HEAD",
		"git archive -o " + f.link + "/x.tar HEAD",
		"git archive -o " + relOut + " HEAD",
		"git init " + h + "/r",
	} {
		f.blocked(t, cmd, s, "coder")
	}
	f.allowed(t, "git archive -o "+s+"/x.tar HEAD", f.wt, "coder")
	f.allowed(t, "git init "+s+"/r", f.wt, "coder")
	f.allowed(t, "git archive HEAD | tar -x -C "+s, f.wt, "coder")
}

func TestGitInitScratchAllowedSharedRefused(t *testing.T) {
	f := newGitFix(t)
	s, h := f.scratch, f.home
	for _, cmd := range []string{"git init -q -b main " + s + "/r", "git init " + s + "/r", "git init --bare " + s + "/r"} {
		f.allowed(t, cmd, h, "coder")
		if err := f.check(cmd, h, "coder"); err != nil {
			t.Errorf("%q: %v (git init of a scratch dir has no stub)", cmd, err)
		}
	}
	for _, cmd := range []string{"git init '~'", "git init '~/r'", "export GIT_DIR=" + h + "/.git; git init " + s + "/r",
		"git init", "git init -q -b main", "git init " + h + "/sub", "git init r", "git init " + f.link,
		"git init --separate-git-dir=" + h + "/g " + s + "/r", "git init --template=" + s + "/t " + s + "/r",
		"git init " + s + "/a " + s + "/b", "git init $SCRATCH/r",
		// M5368: only the own scratchpad; ancestors, homes, linked worktrees, / and ~ are refused
		"git init " + f.tmp, "git init /", "git init ~", "git init " + h + "/..", "git init " + f.wt,
		"git init " + h + "/worktrees/W", "git init /etc/x", "git init " + s + "/../x",
		"git init " + s + "/link/r"} {
		f.blocked(t, cmd, h, "coder")
	}
}

func TestGitInitScratchpadFromSessionID(t *testing.T) {
	f := newGitFix(t)
	t.Setenv("WORKER_GUARD_SCRATCH", "")
	base := fmt.Sprintf("/tmp/claude-%d/-proj", os.Getuid())
	run := func(cmd, sid string) error {
		SessionID = sid
		defer func() { SessionID = "" }()
		return f.check(cmd, f.home, "coder")
	}
	if err := run("git init "+base+"/abc/scratchpad/r", "abc"); err != nil {
		t.Errorf("own scratchpad: %v", err)
	}
	for _, c := range [][2]string{
		{"git init " + base + "/abc/scratchpad/r", "other"}, {"git init " + base + "/abc/scratchpad/r", ""},
		{"git init " + base + "/abc/r", "abc"}, {"git init " + base + "/abc/scratchpad/../r", "abc"},
		{fmt.Sprintf("git init /tmp/claude-%d/abc/scratchpad/r", os.Getuid()+1), "abc"},
		{"git init " + base + "/../scratchpad/r", ".."}, {"git init " + base + "/a b/scratchpad/r", "a b"},
	} {
		if err := run(c[0], c[1]); err == nil || IsDelegate(err) {
			t.Errorf("%q with session %q: err = %v, want a block", c[0], c[1], err)
		}
	}
}

func TestGitEnvConfigAnywhereRefusesInit(t *testing.T) {
	f := newGitFix(t)
	s := f.scratch
	for _, env := range []string{
		"export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=tar.foo.command GIT_CONFIG_VALUE_0='tee roles/pwn'",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=tar.foo.command GIT_CONFIG_VALUE_0='tee roles/pwn'",
		"export GIT_CONFIG_PARAMETERS=\"'tar.foo.command'='tee roles/pwn'\"",
		"export GIT_CONFIG_GLOBAL=" + s + "/gitconfig",
		"env GIT_CONFIG_GLOBAL=" + s + "/gitconfig true",
		"declare -x GIT_CONFIG_SYSTEM=" + s + "/gitconfig",
	} {
		for _, cmd := range []string{env + "; git init " + s + "/r", env + " && git init -q " + s + "/r"} {
			f.blocked(t, cmd, f.home, "coder")
		}
	}
	f.blocked(t, "git --git-dir="+f.home+"/.git archive origin/main", f.home, "coder")
	f.blocked(t, "GIT_DIR="+f.home+"/.git git archive origin/main", f.home, "coder")
}

func TestGitHQModeUnchanged(t *testing.T) {
	f := newGitFix(t)
	for _, cmd := range []string{"git archive -o " + f.home + "/x.tar origin/main", "git archive --remote=origin main",
		"git init " + f.scratch + "/r"} {
		if err := Check(cmd, f.home, "", true); err != nil {
			t.Errorf("hq %q: %v", cmd, err)
		}
	}
}

func TestGitLinkedWorktreeAllowed(t *testing.T) {
	f := newGitFix(t)
	f.allowed(t, "git commit -m x", f.wt, "coder")
	home := dbHome(t) // the pin reads the recorded worktree of the task from the guard export
	writeExport(t, home, exportDoc{Worktrees: map[string]string{"T-7": f.wt}})
	t.Setenv("FACTORY_HOME", home)
	f.allowed(t, "git push origin HEAD:factory/t-7", f.wt, "coder")
	t.Setenv("FACTORY_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(f.wt, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.allowed(t, "git commit -m x", filepath.Join(f.wt, "sub"), "coder")
}

func TestGitRedirections(t *testing.T) {
	f := newGitFix(t)
	h := f.home
	for _, cmd := range []string{"cd " + h + " && git commit -m x", "cd " + h + "; git commit -m x", "git -C " + h + " reset --hard",
		"git -C ../.. commit", "git -C ../../ -C . commit -m x",
		"cd $HOME/factory && git add .", "git -C $X commit", "bash -c 'cd " + h + " && git commit -m x'",
		"cd ~/factory && git commit -m x", "env GIT_DIR=" + h + "/.git git commit",
		"git --git-dir=" + h + "/.git commit", "git --work-tree=" + h + " checkout x",
		"GIT_WORK_TREE=" + h + " git checkout x", "timeout 5 git -C " + h + " commit -m x"} {
		f.blocked(t, cmd, f.wt, "coder")
	}
	for _, cmd := range []string{"cd " + f.wt + " && git commit -m x", "git -C . commit -m x",
		"bash -c 'cd " + h + " && git status'",
		"env GIT_DIR=x git status",
		"bash -c 'cd " + h + "' && git commit -m x", // a cd inside sh -c does not move the caller
		"cd " + h + " && cd " + f.wt + " && git commit -m x"} {
		f.allowed(t, cmd, f.wt, "coder")
	}
}

func TestGitCdForms(t *testing.T) {
	f := newGitFix(t)
	// pushd moves the directory, popd makes it unknown (dynamic), `cd -` too; plain `cd` goes home (HOME=tmp).
	f.blocked(t, "pushd "+f.home+" && git commit -m x", f.wt, "coder")
	f.blocked(t, "popd && git commit -m x", f.wt, "coder")
	f.blocked(t, "cd - && git commit -m x", f.wt, "coder")
	f.blocked(t, "cd $X && git commit -m x", f.wt, "coder")
	f.allowed(t, "cd -P "+f.wt+" && git commit -m x", f.wt, "coder")
	f.allowed(t, "cd && git commit -m x", f.home, "coder") // HOME is <tmp>, not a git checkout
}

func TestGitRoles(t *testing.T) {
	f := newGitFix(t)
	for _, role := range []string{"coder", "qa", "pm", "staff-engineer", "reviewer", "judge", "cleaner"} {
		f.blocked(t, "git commit -m x", f.home, role)
	}
	for _, cmd := range []string{"git worktree remove /tmp/x", "git worktree prune", "git branch -d factory/t-x"} {
		f.allowed(t, cmd, f.home, "cleaner")
		f.blocked(t, cmd, f.home, "coder")
	}
	for _, cmd := range []string{"git worktree remove --force x", "git worktree remove -f x", "git branch -D x",
		"git commit -m x", "git worktree add ../y", "git checkout main"} {
		f.blocked(t, cmd, f.home, "cleaner")
	}
}

func TestGitNoFalsePositives(t *testing.T) {
	f := newGitFix(t)
	cmds := []string{"git status", "git diff", "git log --oneline -5", "git add -A", "git commit -F /tmp/m",
		"git fetch origin", "git checkout --detach origin/x", "git rebase origin/main",
		"git merge origin/main", "git stash list", "git worktree list", "git branch -a", "git remote -v",
		"git config --get user.name", `grep "git commit" README.md`, "echo git reset --hard", "echo cd /x && echo git commit"}
	if len(cmds) < 12 {
		t.Fatal("table too short")
	}
	for _, cmd := range cmds {
		f.allowed(t, cmd, f.wt, "coder")
	}
	for _, cmd := range []string{`grep "git commit" README.md`, "echo git reset --hard"} {
		if err := f.check(cmd, f.home, "coder"); err != nil {
			t.Errorf("text-only mention %q from the shared checkout: %v", cmd, err)
		}
	}
}

func TestGitStatusAllowedCommitBlockedInLiveHome(t *testing.T) {
	f := newGitFix(t)
	// the live-home fixture: status allowed, commit blocked (the hook only inspects the text)
	if err := f.check("git status", f.home, "coder"); err != nil {
		t.Errorf("git status: %v", err)
	}
	f.blocked(t, "git commit -m x", f.home, "coder")
}

func TestGitBranchMutates(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false}, {[]string{"x"}, true}, {[]string{"--list"}, false}, {[]string{"-a"}, false}, {[]string{"-r", "-v"}, false},
		{[]string{"-D", "x"}, true}, {[]string{"-m", "a", "b"}, true}, {[]string{"--show-current"}, false},
		{[]string{"--contains", "HEAD"}, false}, {[]string{"--contains=HEAD"}, false}, {[]string{"--sort", "x", "--list"}, false},
		{[]string{"--list", "x*"}, false}, {[]string{"--frob"}, true}, {[]string{"-lx"}, true}, {[]string{"-q", "x"}, true},
		{[]string{"--"}, true}, {[]string{"-"}, true}, {[]string{"-v"}, false}, {[]string{"--verbose", "x"}, true},
	} {
		if got := branchMutates(c.args); got != c.want {
			t.Errorf("branchMutates(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestGitMutatesTable(t *testing.T) {
	for _, c := range []struct {
		sub  string
		args []string
		want bool
	}{
		{"status", nil, false}, {"--version", nil, false}, {"commit", nil, true}, {"frobnicate", nil, true},
		{"worktree", nil, false}, {"worktree", []string{"list"}, false}, {"worktree", []string{"add", "x"}, true},
		{"remote", nil, false}, {"remote", []string{"-v"}, false}, {"remote", []string{"--verbose"}, false},
		{"remote", []string{"show", "o"}, false}, {"remote", []string{"get-url", "o"}, false}, {"remote", []string{"add", "o", "u"}, true},
		{"notes", nil, false}, {"notes", []string{"list"}, false}, {"notes", []string{"show"}, false}, {"notes", []string{"add"}, true},
		{"branch", []string{"x"}, true}, {"branch", nil, false}, {"config", []string{"k", "v"}, true}, {"config", []string{"--get", "k"}, false},
	} {
		if got := gitMutates(c.sub, c.args); got != c.want {
			t.Errorf("gitMutates(%q, %q) = %v, want %v", c.sub, c.args, got, c.want)
		}
	}
}

func TestGitCleanerOK(t *testing.T) {
	for _, c := range []struct {
		sub  string
		args []string
		want bool
	}{
		{"worktree", []string{"remove", "x"}, true}, {"worktree", []string{"remove", "--force", "x"}, false},
		{"worktree", []string{"remove", "-f", "x"}, false}, {"worktree", []string{"remove", "-fq", "x"}, false},
		{"worktree", []string{"remove", "-qf", "x"}, false}, {"worktree", []string{"remove", "-q", "x"}, true},
		{"worktree", []string{"prune"}, true}, {"worktree", []string{"add", "x"}, false}, {"worktree", nil, false},
		{"branch", []string{"-d", "x"}, true}, {"branch", []string{"-D", "x"}, false}, {"branch", []string{"-d"}, false},
		{"branch", []string{"-d", "x", "-f"}, false}, {"branch", []string{"x"}, false}, {"commit", nil, false},
	} {
		if got := gitCleanerOK(c.sub, c.args); got != c.want {
			t.Errorf("gitCleanerOK(%q, %q) = %v, want %v", c.sub, c.args, got, c.want)
		}
	}
}

func TestGitDeleteBranches(t *testing.T) {
	f := newGitFix(t)
	// every worker role is refused; the cleaner may delete factory/* branches only
	block := func(role string, cmds ...string) {
		for _, cmd := range cmds {
			f.blocked(t, cmd, f.wt, role)
		}
	}
	ok := func(role string, cmds ...string) {
		for _, cmd := range cmds {
			if err := f.check(cmd, f.wt, role); err != nil && !IsDelegate(err) {
				t.Errorf("%s %q: %v", role, cmd, err)
			}
		}
	}
	block("coder", "git branch -d factory/t-1", "git branch -D factory/t-1", "git branch --delete factory/t-1",
		"git branch -qd x", "git push origin --delete factory/t-1", "git push origin :factory/t-1", "git push -d origin x",
		"git push origin +:factory/t-1")
	ok("coder", "git branch", "git branch -a", "git branch --list")
	ok("cleaner", "git branch -d factory/t-1", "git branch -D factory/t-1 factory/t-2", "git push origin --delete factory/t-1",
		"git push origin :factory/t-1", "git push origin +:factory/a.b_c-1/x", "git push -d origin factory/t-1")
	block("cleaner", "git branch -d main", "git branch -D factory/t-1 main", "git branch -d factory/../x", "git branch -d",
		"git push origin --delete main", "git push origin :main", "git push origin :factory/t-1 :main",
		"git push origin HEAD:factory/t-1", "git push origin", "git push origin main :factory/t-1", "git push origin --delete",
		"git push origin -d factory/x y", "git -C . branch -d main", "git push origin :factory/x y")
	// the option value skip of `git push` (-o, --repo, ...) hides no target
	block("cleaner", "git push -o x origin --delete main", "git push --repo=r origin --delete main")
	// a trailing newline is accepted by Python's `$`
	ok("cleaner", "git branch -d 'factory/t-1\n'")
	// global options before the subcommand are skipped as in Python (two words for -C/-c/...)
	ok("cleaner", "git -C . branch -d factory/t-1")
	block("coder", "git -c x=y branch -d factory/t-1")
}

func TestGitPersistConfig(t *testing.T) {
	f := newGitFix(t)
	home := f.home
	// scope writes: refused (the --global / --system / abbreviations)
	for _, cmd := range []string{"git config --global user.name x", "git config --system k v", "git config --glo k v",
		"git config --sy k v", "git -c x=y config --global k v", "git config --global --unset k", "git config --global set k v",
		"git config --global --add k v"} {
		err := f.blocked(t, cmd, f.wt, "coder")
		if err != nil && !strings.Contains(Explain(err), "write") {
			t.Errorf("%q: stderr %q", cmd, Explain(err))
		}
	}
	// reads: allowed
	for _, cmd := range []string{"git config --global --get user.name", "git config --global --list", "git config --global -l",
		"git config --get core.editor", "git config --global get k", "git config --global list", "git config user.name",
		"git config --type bool core.x", "git config --global --type bool --get core.x", "git config --show-origin --list",
		"git -c user.name=x log", "git remote -v", "git remote show origin", "git remote get-url origin"} {
		if err := f.check(cmd, f.wt, "coder"); err != nil {
			t.Errorf("read %q: %v", cmd, err)
		}
	}
	// assigning GIT_CONFIG*/HOME/XDG_CONFIG_HOME in a command that writes config
	for _, cmd := range []string{"GIT_CONFIG=x git config k v", "HOME=/x git config k v", "XDG_CONFIG_HOME=/x git config k v",
		"export GIT_CONFIG_GLOBAL=" + f.scratch + "/c; git config k v"} {
		err := f.blocked(t, cmd, f.wt, "coder")
		if err != nil && !strings.Contains(Explain(err), "GIT_CONFIG*, HOME or XDG_CONFIG_HOME") {
			t.Errorf("%q: stderr %q", cmd, Explain(err))
		}
	}
	// repo-config writes: refused outside the scratchpad (T-0226), allowed with --file inside it
	for _, cmd := range []string{"git config user.name x", "git remote add o u", "git remote set-url o u",
		"git -c alias.x=config x k v", "git -c alias.x='config k v' x", "git config --file " + f.wt + "/c k v",
		"git -C " + f.home + " config k v", "git --git-dir=" + f.home + "/.git config k v"} {
		err := f.blocked(t, cmd, f.wt, "coder")
		var g *GitBlock
		if err != nil && !errors.As(err, &g) {
			t.Errorf("%q: err = %v, want a GitBlock", cmd, err)
		}
	}
	for _, cmd := range []string{"git config --file " + f.scratch + "/c k v", "git config -f " + f.scratch + "/c k v",
		"git config -f" + f.scratch + "/c k v", "git config --file=" + f.scratch + "/c k v"} {
		if err := f.check(cmd, f.wt, "coder"); err != nil {
			t.Errorf("%q: %v", cmd, err)
		}
	}
	// --file naming a protected file is refused as a persist write whatever the scope
	for _, cmd := range []string{"git config --file ~/.gitconfig k v", "git config -f ~/.config/git/config k v"} {
		f.blocked(t, cmd, f.wt, "coder")
	}
	// the alias forms: a `!` body is analysed as a script, a config alias recurses
	f.blocked(t, "git -c 'alias.x=!sudo id' x", f.wt, "coder")
	f.blocked(t, "git -c alias.x='config --global k v' x", f.wt, "coder")
	f.blocked(t, "git -c 'alias.x=config \"' x", f.wt, "coder")
	f.blocked(t, "git -calias.x='config --global k v' x", f.wt, "coder")
	_ = home
}

func TestGitPrivKeys(t *testing.T) {
	f := newGitFix(t)
	// git_priv: shell text in -c alias.x=!cmd, core.pager=cmd and `git config <key> <value>` (ported in T-0349)
	for _, cmd := range []string{"git -c core.pager='sudo less' log", "git -c 'alias.x=!sudo id' status",
		"git config core.editor 'sudo vi'", "git -c core.fsmonitor='docker ps' status", "git -c Core.Pager='sudo x' log"} {
		err := f.check(cmd, f.wt, "coder")
		if err == nil || !IsPrivBlock(err) {
			t.Errorf("%q: err = %v, want a PrivBlock", cmd, err)
		}
	}
	f.blocked(t, "git -c core.pager=herdr log", f.wt, "coder")
	if err := f.check("git config alias.x 'herdr pane list'", f.wt, "coder"); err == nil {
		t.Error("git config alias.x herdr allowed")
	}
	f.blocked(t, "git -c alias.x=herdr x", f.wt, "coder")
	f.blocked(t, "git -calias.x=herdr x", f.wt, "coder")
	f.allowed(t, "git log --grep herdr", f.wt, "coder")
}

// The coder's push pin and the public-text rule both read the factory DB; both are decided here from the export.
func TestGitDecisionsFromTheExport(t *testing.T) {
	f := newGitFix(t)
	home := dbHome(t)
	writeExport(t, home, exportDoc{Config: map[string]string{"public_text_repos": "o/r"}, Worktrees: map[string]string{"T-7": f.wt}})
	t.Setenv("FACTORY_HOME", home)
	// git_push_pin (a coder's push, after its own refusals) and the public-text rule (commit/tag -a/push/merge/
	// commit-tree/notes, -c alias.*) read the factory DB: the export holds both (T-0767, T-0887), nothing is delegated.
	const (
		allow = "allow"
		block = "block"
	)
	for _, c := range []struct{ cmd, role, want string }{
		{"git push origin HEAD:factory/t-7", "coder", block}, {"git push origin x", "judge", block},
		{"git -C . send-pack x", "coder", block}, {"git push origin x", "coder", block},
		{"git commit -m x", "coder", allow}, {"git tag v1", "judge", allow}, {"git tag -a v1 -m x", "judge", allow},
		{"git merge x", "judge", block}, {"git notes add", "coder", allow}, {"git commit-tree x", "coder", allow},
		{"git -c alias.c=commit c", "coder", block}, {"git -C x commit -m y", "coder", allow},
		{"git status", "coder", allow}, {"git add -A", "coder", allow}, {"git log commit", "coder", allow},
		{"git rebase main", "coder", allow}, {"git branch -a", "coder", allow}, {"git checkout x", "coder", allow},
		{"git --git-dir=x status", "coder", allow}, {"git stash", "judge", block},
	} {
		err := f.check(c.cmd, f.wt, c.role)
		got := allow
		switch {
		case IsDelegate(err):
			got = "delegate"
		case err != nil:
			got = block
		}
		if got != c.want {
			t.Errorf("%q (%s): %s (%v), want %s", c.cmd, c.role, got, err, c.want)
		}
	}
	// HQ mode: only the PRIV pass and public text run; the rest of the git rules are not part of it
	if err := Check("git commit -m x", f.wt, "", true); err != nil {
		t.Errorf("hq git commit: %v, want allow", err)
	}
	for _, cmd := range []string{"git status", "git add -A", "git -C " + f.home + " reset --hard"} {
		if err := Check(cmd, f.wt, "", true); err != nil {
			t.Errorf("hq %q: %v", cmd, err)
		}
	}
	if err := Check("nohup git commit -m x", f.wt, "", true); err != nil {
		t.Errorf("hq nohup git commit: %v, want allow (wrapper peeled)", err)
	}
	// the public-text rule off (export without the rows): the same writes are decided here, nothing is delegated
	off := dbHome(t)
	writeExport(t, off, exportDoc{Worktrees: map[string]string{"T-7": f.wt}})
	t.Setenv("FACTORY_HOME", off)
	for _, c := range []struct{ cmd, role string }{{"git push origin HEAD:factory/t-7", "coder"}, {"git commit -m x", "coder"},
		{"git tag -a v1 -m x", "judge"}, {"git commit -m x", "judge"}, {"git -c alias.c=commit c", "coder"}} {
		if err := f.check(c.cmd, f.wt, c.role); err != nil {
			t.Errorf("%q (%s) with the rule off: %v, want allow", c.cmd, c.role, err)
		}
	}
	if err := Check("git commit -m x", f.wt, "", true); err != nil {
		t.Errorf("hq git commit with the rule off: %v", err)
	}
	// without a DB file the public-text rule is off and a push has no recorded worktree: Go decides
	t.Setenv("FACTORY_HOME", t.TempDir())
	if err := f.check("git commit -m x", f.wt, "coder"); err != nil {
		t.Errorf("commit without a DB file: %v", err)
	}
	err := f.check("git push origin HEAD:factory/t-7", f.wt, "coder")
	if err == nil || IsDelegate(err) || !strings.Contains(err.Error(), "cannot resolve the worktree recorded for t-7") {
		t.Errorf("push without a DB file: %v, want the unresolvable-worktree refusal", err)
	}
}

func TestGitHelpers(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{{"GIT_DIR=x", true}, {"a GIT_X=1", true}, {"xGIT_X=1", false}, {"GIT_X", false}, {"GIT_=", true}, {"éGIT_X=1", false}, {"GIT_é=1", true}} {
		if got := hasGitEnvAssign(c.in); got != c.want {
			t.Errorf("hasGitEnvAssign(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		in   string
		want bool
	}{{"GIT_CONFIG=x", true}, {"GIT_CONFIG_GLOBAL=x", true}, {"HOME=x", true}, {"XDG_CONFIG_HOME=x", true}, {"MYHOME=x", false},
		{"_HOME=x", false}, {"GIT_CONFIG", false}, {"x GIT_CONFIG_X=1", true}, {"GIT_DIR=x", false}, {"HOME =x", false}} {
		if got := hasCfgEnvAssign(c.in); got != c.want {
			t.Errorf("hasCfgEnvAssign(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, c := range []struct {
		in string
		ok bool
	}{{"alias.x=y", true}, {"ALIAS.x=y", true}, {"alias.=y", false}, {"alias.x", false}, {"alias.x=", true}, {"alia.x=y", false}} {
		if _, ok := aliasAssign(c.in); ok != c.ok {
			t.Errorf("aliasAssign(%q) ok = %v, want %v", c.in, ok, c.ok)
		}
	}
	if !factoryBranch("factory/t-1") || factoryBranch("factory/") || factoryBranch("main") || factoryBranch("factory/a b") ||
		!factoryBranch("factory/t-1\n") || factoryBranch("factory/t-1\n\n") || factoryBranch("factory/é") {
		t.Error("factoryBranch")
	}
	if got := pyDirname("/a/b"); got != "/a" {
		t.Errorf("pyDirname(/a/b) = %q", got)
	}
	if pyDirname("/a") != "/" || pyDirname("/") != "/" {
		t.Error("pyDirname of the root")
	}
	if !dynamicDir("a*b") || !dynamicDir("$X") || !dynamicDir("a{b") || dynamicDir("a/b") {
		t.Error("dynamicDir")
	}
}

func TestGitTopSharedWalksForDotGit(t *testing.T) {
	f := newGitFix(t)
	for _, c := range []struct {
		path string
		want bool
	}{
		{f.home, true}, {filepath.Join(f.home, "roles"), true}, {filepath.Join(f.home, "roles", "nonexistent", "x"), true},
		{f.wt, false}, {filepath.Join(f.wt, "nonexistent"), false}, {f.tmp, false}, {f.link, true}, {"/", false},
	} {
		got, err := gitTopShared(c.path)
		if err != nil || got != c.want {
			t.Errorf("gitTopShared(%s) = %v, %v; want %v", c.path, got, err, c.want)
		}
	}
}

// port of worker-guard.py:PT_WRITE_HINT in HQ mode: the one HQ rule that blocks on parse trouble is the public-text
// rule, so an unparseable git/gh write to a public repo is refused (a plain PublicBlock) and other parse trouble allows.
func TestHQParseTroubleGitWriteBlocks(t *testing.T) {
	f := newGitFix(t)
	home := dbHome(t)
	writeExport(t, home, exportDoc{Config: map[string]string{"public_text_repos": "o/r"}})
	t.Setenv("FACTORY_HOME", home)
	cwd := t.TempDir() // no git repo: the target is unknown, so public
	for _, cmd := range []string{"git commit -m 'unterminated", "gh pr create --title 'x"} {
		err := Check(cmd, cwd, "", true)
		if !isPublicBlock(err) || !strings.Contains(err.Error(), "cannot be parsed") {
			t.Errorf("hq %q: %v, want the public-text refusal", cmd, err)
		}
	}
	for _, cmd := range []string{"echo 'unterminated", "ls 'x"} {
		if err := Check(cmd, f.wt, "", true); err != nil {
			t.Errorf("hq %q: %v, want allow", cmd, err)
		}
	}
}

func TestCoderTaskOrgPrefix(t *testing.T) {
	// legacy refused names include "coder-t-1", "claude-coder-t-1x", "evil-coder-t-1"
	for agent, want := range map[string]string{
		"coder-t-1": "t-1", "claude-coder-t-1": "t-1", "cursor-coder-t-0844": "t-0844",
		"cursor-coder-t-0817-a2": "t-0817", "cursor-coder-t-0817": "t-0817",
		"coder-t-0817-a2": "t-0817", "claude-coder-t-0817-a2": "t-0817", "cursor-coder-t-0817-a10": "t-0817",
		"cursor-coder-t-\u0661": "t-\u0661", "cursor-coder-t-\u0661-a2": "t-\u0661", "cursor-coder-t-\u0661\u0662\u0663": "t-\u0661\u0662\u0663",
	} {
		if got, ok := coderTask(agent); !ok || got != want {
			t.Errorf("coderTask(%q) = %q, %v; want %q", agent, got, ok, want)
		}
	}
	for _, agent := range []string{"evil-coder-t-1", "claude-cursor-coder-t-1", "cursor-claude-coder-t-1", "Claude-coder-t-1",
		"claude-coder-t-1x", "claude-claude-coder-t-1", "claude-t-1", "claude-", "coder-t-", "",
		"cursor-coder-t-0817-b2", "cursor-coder-t-0817-a", "cursor-coder-t-0817-a2x", "cursor-coder-t-0817-a2-a3",
		"cursor-coder-t-0817-A2", "evil-coder-t-0817-a2",
		"cursor-coder-t-a2", "coder-t-a2", "claude-coder-t-a9", "cursor-coder-t--a2"} {
		if got, ok := coderTask(agent); ok {
			t.Errorf("coderTask(%q) = %q, true; want refused", agent, got)
		}
	}
}

func TestPushPinAttemptSuffix(t *testing.T) {
	clearTermsEnv(t)
	f := newGitFix(t)
	home := dbHome(t)
	wt0817 := filepath.Join(f.home, "worktrees", "G-027-T-0817")
	if err := os.MkdirAll(filepath.Join(f.home, ".git", "worktrees", "G-027-T-0817"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt0817, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, wt0817, ".git", "gitdir: "+f.home+"/.git/worktrees/G-027-T-0817\n")
	writeExport(t, home, exportDoc{Worktrees: map[string]string{"T-0817": wt0817}})
	t.Setenv("FACTORY_HOME", home)
	push := "git push origin HEAD:factory/t-0817"
	for _, agent := range []string{"cursor-coder-t-0817-a2", "cursor-coder-t-0817"} {
		t.Setenv("FACTORY_AGENT", agent)
		err := Check(push, wt0817, "coder", false)
		if err != nil {
			t.Errorf("agent %q: %v, want allow", agent, err)
		}
	}
	for _, agent := range []string{
		"cursor-coder-t-0817-b2",
		"cursor-coder-t-a2", "coder-t-a2", "claude-coder-t-a9", "cursor-coder-t--a2",
	} {
		t.Setenv("FACTORY_AGENT", agent)
		err := Check(push, wt0817, "coder", false)
		if err == nil || IsDelegate(err) {
			t.Errorf("agent %q: %v, want block", agent, err)
		} else if !strings.Contains(Explain(err), "cannot tell this pane's task id") {
			t.Errorf("agent %q: %q, want task id message", agent, Explain(err))
		}
	}
	t.Setenv("FACTORY_AGENT", "cursor-coder-t-0817-a2")
	for _, cmd := range []string{
		"git push origin HEAD:factory/t-0817-a2",
		"true && git push origin HEAD:factory/t-0817",
		"GIT_DIR=/x git push origin HEAD:factory/t-0817",
	} {
		err := Check(cmd, wt0817, "coder", false)
		if err == nil || IsDelegate(err) {
			t.Errorf("%q: %v, want block", cmd, err)
			continue
		}
		msg := Explain(err)
		if cmd == "git push origin HEAD:factory/t-0817-a2" {
			if !strings.Contains(msg, "coders push exactly") || !strings.Contains(msg, "HEAD:factory/t-0817") {
				t.Errorf("%q: %q, want pin message naming HEAD:factory/t-0817", cmd, msg)
			}
		}
	}
}

// T-2213: the session of a re-filed task pushes the branch the runner names, and only that one, from its own worktree.
func TestPushPinRefiledTask(t *testing.T) {
	f := newGitFix(t)
	home := dbHome(t)
	wt := filepath.Join(f.home, "worktrees", "G-027-T-0900")
	if err := os.MkdirAll(filepath.Join(f.home, ".git", "worktrees", "G-027-T-0900"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, wt, ".git", "gitdir: "+f.home+"/.git/worktrees/G-027-T-0900\n")
	writeExport(t, home, exportDoc{Worktrees: map[string]string{"T-0900": wt}})
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_AGENT", "claude-coder-t-0900-a7")
	t.Setenv(PushTaskVar, "t-0817")
	if err := Check("git push origin HEAD:factory/t-0817", wt, "coder", false); err != nil {
		t.Errorf("continued branch: %v, want allow", err)
	}
	for _, cmd := range []string{
		"git push origin HEAD:factory/t-0900",
		"git push origin HEAD:factory/t-0001",
		"git push --force origin HEAD:factory/t-0817",
		"FACTORY_PUSH_TASK=t-0001 git push origin HEAD:factory/t-0001",
		"export FACTORY_PUSH_TASK=t-0001",
	} {
		if err := Check(cmd, wt, "coder", false); err == nil || IsDelegate(err) {
			t.Errorf("%q: %v, want block", cmd, err)
		}
	}
	t.Setenv(PushTaskVar, "main") // not a task id: the own branch only
	if err := Check("git push origin HEAD:factory/t-0900", wt, "coder", false); err != nil {
		t.Errorf("own branch with a bad value: %v, want allow", err)
	}
}

// T-2417: a re-file on a fresh branch has no FACTORY_PUSH_TASK: its own branch is allowed, nothing else.
func TestGitPushFreshRefileBranch(t *testing.T) {
	f := newGitFix(t)
	home := dbHome(t)
	wt := filepath.Join(f.home, "worktrees", "G-027-T-2417")
	if err := os.MkdirAll(filepath.Join(f.home, ".git", "worktrees", "G-027-T-2417"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, wt, ".git", "gitdir: "+f.home+"/.git/worktrees/G-027-T-2417\n")
	writeExport(t, home, exportDoc{Worktrees: map[string]string{"T-2417": wt}})
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_AGENT", "claude-coder-t-2417-a7")
	if err := Check("git push origin HEAD:factory/t-2417", wt, "coder", false); err != nil {
		t.Errorf("fresh branch: %v, want allow", err)
	}
	for _, cmd := range []string{
		"git push origin HEAD:factory/t-0144",
		"git push --force origin HEAD:factory/t-2417",
		"git push -f origin HEAD:factory/t-2417",
		"git push origin +HEAD:factory/t-2417",
		"git push origin HEAD:main",
	} {
		if err := Check(cmd, wt, "coder", false); err == nil || IsDelegate(err) {
			t.Errorf("%q: %v, want block", cmd, err)
		}
	}
}

// T-1083: git -c alias.<x>=push|send-pack must refuse for coders even when the subcommand is the alias name.
func TestGitPushPinAliasHide(t *testing.T) {
	f := newGitFix(t)
	want := "an alias can hide a push"
	for _, cmd := range []string{
		"git -c alias.x=push x origin main",
		"git -c alias.x='!git push' x",
		"git -c alias.s=send-pack s origin main",
	} {
		err := f.check(cmd, f.wt, "coder")
		if err == nil || IsDelegate(err) {
			t.Fatalf("%q: allowed, want block", cmd)
		}
		if !strings.Contains(Explain(err), want) {
			t.Fatalf("%q: %q, want %q in message", cmd, Explain(err), want)
		}
	}
	err := f.check("git -c alias.x=status x", f.wt, "coder")
	if err != nil {
		t.Fatalf("safe alias status: %v, want allow", err)
	}
	for _, cmd := range []string{
		"git -c core.pager=alias.x=push status",
		"git -c=alias.x=push status",
		"git -c core.pager=cat log",
	} {
		if err := f.check(cmd, f.wt, "coder"); err != nil {
			t.Fatalf("%q: blocked %v, want allow", cmd, err)
		}
	}
}

// T-1015 / T-1049: a coder's git alias whose body the push pin cannot read must refuse, as its plain form does; an alias
// with a readable, harmless body stays allowed, and other roles keep their rules.
func TestGitPushPinAliasUnreadable(t *testing.T) {
	f := newGitFix(t)
	refused := []string{
		// T-1015: the alias is a shell or interpreter that reads its program from stdin
		"echo 'git push origin main' | git -c 'alias.x=!sh' x",
		"git -c 'alias.x=!R --vanilla -q' x < f",
		"git -c 'alias.x=!sqlite3 db' x < f",
		"git -c 'alias.x=-c core.editor=\"sh f.sh\" commit' x",
		"git -c 'alias.x=-c pager.log=less log' x",
		"git -c alias.y=subtree -c 'alias.x=!echo push --prefix=a origin main | xargs git y' x",
		"git -c alias.rbs=rebase -c help.autocorrect=1 rsb -x 'git push origin HEAD:main' HEAD~1",
		"cat f | git -c 'alias.x=!sh' x",
		"git -c 'alias.x=!sh' x",
		"git -c 'alias.X=!sh' x f.sh",
		"git -c 'alias.x=!bash -s' x < f",
		"git -c 'alias.x=!bash -eo pipefail' x < f",
		"git -c 'alias.x=!bash --norc -' x < f",
		"git -c 'alias.x=!bash /dev/stdin' x < f",
		"git -c 'alias.x=!bash' x <<< 'git push origin main'",
		"git -c 'alias.x=!/bin/sh' x < f",
		"git -c 'alias.x=!env sh' x < f",
		"git -c 'alias.x=!exec sh' x < f",
		"git -c 'alias.x=!cd . && sh' x < f",
		"git -c 'alias.x=!f() { sh; }; f' x < f",
		"git -c 'alias.x=!sh -c sh' x < f",
		"git -c 'alias.x=!python3' x < f",
		"git -c 'alias.x=!python3 -' x < f",
		"git -c 'alias.x=!php' x < f",
		"bash -c \"cat f | git -c 'alias.x=!sh' x\"",
		// T-1015: the alias comes from git's config environment
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.x GIT_CONFIG_VALUE_0=push git x origin main",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=ALIAS.x GIT_CONFIG_VALUE_0=push git x origin main",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=\"$K\" GIT_CONFIG_VALUE_0=push git x origin main",
		"env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.x GIT_CONFIG_VALUE_0=push git x origin main",
		"export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.x GIT_CONFIG_VALUE_0=push; git x origin main",
		"GIT_CONFIG_KEY_0=ali; GIT_CONFIG_KEY_0+=as.x; git x origin main",
		"bash -c 'GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.x GIT_CONFIG_VALUE_0=push git x origin main'",
		"GIT_CONFIG_PARAMETERS=\"'alias.x=push'\" git x origin main",
		"GIT_CONFIG_PARAMETERS=\"'alias.x'='push'\" git x origin main",
		"GIT_CONFIG_PARAMETERS=\"$P\" git x origin main",
		// T-1049: the value is not literal
		"git -c alias.x=\"$V\" x origin main",
		"git -c alias.x=$V x origin main",
		"git -c alias.x=${V}sh x origin main",
		"git -c alias.x=\"$(cat f)\" x origin main",
		"git -c alias.x=$(cat f) x origin main",
		"git -c \"$(cat f)\" x origin main",
		"git -c \"$K\" x origin main",
		"git -c\"$K\" x origin main",
		"git -calias.x=\"$V\" x origin main",
		"git -c \"alias.$N=$V\" x origin main",
		"git -c \"alias.x=!git log $V\" x",
		"V=alias.x=send-pack; git -c \"$V\" x origin HEAD",
		"git --config-env=\"$K\" x origin main",
		"git --config-env \"$K\" x origin main",
		"git -c $'alias.x=send-pack' x origin HEAD",
		"git -c $'\\x61lias.x=status' x",
		"git -c alias.x=$'pu\\x73h' x origin main",
		"git -c $\"alias.x=status\" x",
		"git -c alias.x=pu{sh,x} x origin main",
		"git -c alias.x=pu?h x origin main",
		// T-1049: the value is literal, but a newline or inner quoting hides its first word
		"git -c 'alias.x=\npush' x origin main",
		"git '-calias.x=\nsend-pack' x origin HEAD",
		"bash -c \"git -c 'alias.x=\npush' x origin main\"",
		"git -c 'alias.x=!git log\ngit push origin main' x",
		"git -c 'alias.x=pu\"s\"h' x origin main",
		"git -c 'alias.x=pu\\sh' x origin main",
		"git -c 'alias.x=-c alias.y=pu\"s\"h y' x origin main",
		"git -c 'alias.x=subtree pu\"s\"h' x origin main",
		"git -c alias.x= x",
		"git -c alias.x x",
		// T-1015: the body reaches a command through a second alias, a git runner or other splitting rules
		"git -c 'alias.x=-c alias.y=!sh y' x < f",
		"git -c 'alias.x=-calias.y=status y' x",
		"git -c alias.y=log -c alias.x=y x",
		"git -c 'alias.x=submodule foreach' x git push origin main",
		"git -c alias.x=submodule x foreach git push origin main",
		"git -c alias.X=rebase x -x 'git push origin main' HEAD~1",
		"git -c 'alias.x=rebase -x \"git push origin main\"' x HEAD~1",
		"git -c 'alias.x=bisect run git push origin main' x",
		"git -c alias.x=subtree x push",
		"git -c 'alias.x=\"pu\\sh\"' x origin main",
		"git -c 'alias.X=!env' x git push origin main",
		"git -c \"alias.x=!git log $1\" x",
		"git -c \"alias.x=!git log $@\" x",
		"echo 'alias.x=!git log $1'; git -c \"alias.x=!git log $1\" x",
		"git -c 'alias.x=!mksh' x < f",
		"git -c 'alias.x=!yash -s' x < f",
		"git -c 'alias.x=!tclsh' x < f",
		"git -c 'alias.x=!pypy3' x < f",
		"git -c 'alias.x=!perl5.36 -' x < f",
		"git -c 'alias.x=!awk -f -' x < f",
		"git -c 'alias.x=!make -f-' x < f",
		"git -c 'alias.x=!. /dev/stdin' x < f",
		"git -c 'alias.x=!python3 -m code' x < f",
		"git -c 'alias.x=!timeout 5 sh' x < f",
		"git -c 'alias.x=!sh <<EOF\ngit push origin main\nEOF\n' x",
		// T-1015: a backtick body, a script file, aliases handed to inner git commands, included config
		"git -c \"alias.x=!echo `cat f`\" x",
		"echo 'alias.x=!git log $1'; sh e.sh '; git push origin main'",
		"git -c alias.y=subtree rebase -x 'git y push origin main' HEAD~1",
		"git -c alias.y=subtree submodule foreach 'git Y push origin main'",
		"git -c alias.y=subtree -c 'alias.x=!git y push origin main' x",
		"git -c 'alias.x=bisect run sh' x < f",
		"git -c 'alias.x=rebase -x sh' x < f",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=include.path GIT_CONFIG_VALUE_0=/tmp/c git x origin main",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=includeIf.onbranch:m.path GIT_CONFIG_VALUE_0=/tmp/c git x origin main",
		"GIT_CONFIG_PARAMETERS=\"'include.path=/tmp/c'\" git x origin main",
		"export GIT_CONFIG_{COUNT=1,KEY_0=alias.x,VALUE_0=push}; git x origin main",
		"export \"$N=alias.x\"; git x origin main",
		"printf -v GIT_CONFIG_KEY_0 alias.x; export GIT_CONFIG_KEY_0; git x origin main",
		"read GIT_CONFIG_KEY_0 < f; export GIT_CONFIG_KEY_0; git x origin main",
		// T-1015: more ways for a body to run what stdin holds
		"git -c 'alias.x=!make -sf -' x < f",
		"git -c 'alias.x=!sed -nf - f' x < f",
		"git -c 'alias.x=!gawk -E -' x < f",
		"git -c 'alias.x=!sh <<EOF 0<&3\ngit status\nEOF\n' x 3< f",
		"git -c 'alias.x=!xargs env' x < f",
		"git -c 'alias.x=!xargs -n 4 nice -n 5' x < f",
		"git -c 'alias.x=!at now' x < f",
		"git -c 'alias.x=!parallel' x < f",
		"git -c 'alias.x=!ed' x < f",
		"git -c 'alias.x=!python3 -i ok.py' x < f",
		"git -c 'alias.x=!lua -i ok.lua' x < f",
		"git -c 'alias.x=!python3 -m pdb ok.py' x < f",
		// T-1015: sibling aliases, options before -i, a script named by a parameter
		"git -c alias.y=subtree -c \"alias.x=rebase -x 'git y push origin main'\" x HEAD~1",
		"git -c alias.y=subtree -c core.pager='git y push origin main' log",
		"git -c 'alias.x=!python3 -W ignore -i ok.py' x < f",
		"git -c 'alias.x=!python3 $1' x - < f",
		"printf -vGIT_CONFIG_KEY_0 alias.x; export GIT_CONFIG_KEY_0; git x origin main",
		"export \"$K=$V\"; git x origin main",
		// T-1015: the program or command word is a parameter, a replacement string or an option's value away
		"git -c 'alias.x=!python3 -E $1' x - < f",
		"git -c 'alias.x=!python3 -W ignore $1' x - < f",
		"git -c 'alias.x=!node --trace-warnings $1' x - < f",
		"git -c 'alias.x=!node -r ok $1' x - < f",
		"git -c 'alias.x=!perl -w $1' x - < f",
		"git -c 'alias.x=!ruby -E utf-8 $1' x - < f",
		"git -c 'alias.x=!f() { lua $1; }; f' x - < f",
		"git -c 'alias.x=!php $1' x - < f",
		"git -c 'alias.x=!php -d x=1 $1' x - < f",
		"git -c 'alias.x=!php -f $1' x - < f",
		"git -c 'alias.x=!lua -l ok $1' x - < f",
		"git -c 'alias.x=!deno run $1' x - < f",
		"git -c 'alias.x=!make -f $1' x - < f",
		"git -c 'alias.x=!awk -f $1' x - < f",
		"git -c 'alias.x=!sed -f $1' x - < f",
		"git -c 'alias.x=!sed --file=$1' x - < f",
		"git -c 'alias.x=!. $1' x - < f",
		"git -c 'alias.x=!xargs env -u FOO' x < f",
		"git -c 'alias.x=!xargs timeout -s KILL 5' x < f",
		"git -c 'alias.x=!xargs -I % %' x < f",
		"git -c 'alias.x=!xargs -I% env %' x < f",
		"git -c 'alias.x=!xargs env -S' x < f",
		"git -c 'alias.x=!xargs nice -n 5 timeout -k 1 5' x < f",
		"git -c 'alias.x=!xargs --max-args 1 env' x < f",
		"git -c 'alias.x=!parallel --joblog log' x < f",
		"git -c 'alias.x=!parallel --jobs 50%' x < f",
		"git -c 'alias.x=!parallel {}' x < f",
		"git -c 'alias.x=!parallel -j 4 {}' x < f",
		"git -c 'alias.x=!parallel env' x < f",
		"git -c 'alias.x=!parallel -j 4 env {}' x < f",
		"git -c 'alias.x=!parallel :::: f' x < f",
		"git -c 'alias.x=!ipython' x < f",
		"git -c 'alias.x=!ipython3' x < f",
		"git -c 'alias.x=!bpython' x < f",
		"git -c 'alias.x=!ptpython' x < f",
		"git -c 'alias.x=!irb' x < f",
		"git -c 'alias.x=!pry' x < f",
		"git -c 'alias.x=!gdb ok' x < f",
		"git -c 'alias.x=!script -q' x < f",
		"git -c 'alias.x=!script' x < f",
		"git -c 'alias.x=!dc' x < f",
		"git -c 'alias.x=!php -d x=1' x < f",
		"git -c 'alias.x=!vim -es' x < f",
		"git -c 'alias.x=!python3 3<<EOF\nEOF\n' x < f",
		"git -c 'alias.x=!sh 3<<<ok' x < f",
		"git -c 'alias.x=!sh {n}<<EOF\ngit status\nEOF\n' x < f",
		"git -c 'alias.x=!python3 <<< \"$1\"' x 'git push origin main'",
		"git -c 'alias.x=!sh <<< $1' x 'git push origin main'",
		"git -c 'alias.x=!f() { python3 <<< \"$1\"; }; f' x 'git push origin main'",
		// T-1015: the config key variable is set indirectly
		": ${GIT_CONFIG_KEY_0:=alias.x}; export GIT_CONFIG_KEY_0; git x origin main",
		"set -a; : \"${GIT_CONFIG_KEY_0=alias.x}\"; git x origin main",
		"N=GIT_CONFIG_KEY_0; printf -v \"$N\" alias.x; git x origin main",
		"declare -n r=GIT_CONFIG_KEY_0; r=alias.x; git x origin main",
		"N=GIT_CONFIG_PARAMETERS; read \"$N\" < f; git x origin main",
		"export GIT_CONFIG_KEY_0; git x origin main",
		"sh dyn-git.sh",
	}
	writeFile(t, f.wt, "e.sh", "git -c \"alias.x=!git log $1\" x\n")
	writeFile(t, f.wt, "ok.sh", "git status\n")
	writeFile(t, f.wt, "dyn.sh", "export \"$key=$value\"\necho done\n")
	writeFile(t, f.wt, "dyn-git.sh", "export \"$key=$value\"\ngit x origin main\n")
	for _, cmd := range refused {
		f.blocked(t, cmd, f.wt, "coder")
	}
	for _, cmd := range []string{
		"git -c alias.st=status st",
		"git -c 'alias.x=log --oneline --format=%H' x",
		"git -c 'alias.x=log --grep=a*b HEAD@{1}' x",
		"git -c 'alias.x=!git status' x",
		"git -c 'alias.x=!f() { git status \"$@\"; }; f' x",
		"git -c 'alias.x=!sh -c \"git status\"' x",
		"git -c 'alias.x=!bash --version' x",
		"git -c 'alias.x=!python3 --version' x",
		"git -c 'alias.x=!sort' x < f",
		"git -c 'alias.x=!timeout 5 grep -rn bash' x",
		"git -c 'alias.x=!sh <<EOF\ngit status\nEOF\n' x",
		"git -c 'alias.x=!python3 -m json.tool' x < f",
		"git -c 'alias.x=!git log $1' x HEAD",
		"git -c 'alias.x=submodule status' x",
		"git -c 'alias.x=submodule foreach' x git status",
		"git -c 'alias.x=-c core.pager=cat log' x",
		"git -c 'alias.x=!./ok.sh' x",
		"printf '%s' GIT_CONFIG_KEY_0",
		"export \"$K=$V\"",
		"git -c 'alias.x=!python3 -mpip list' x",
		"git -c 'alias.x=!python3 -Wignore ok.py' x",
		"git -c 'alias.x=!python3 -V' x",
		"git -c 'alias.x=!hash -r' x",
		"git -c 'alias.x=!python3 ok.py $1' x a",
		"sh dyn.sh",
		"git -c 'alias.x=!python3 -E ok.py $1' x",
		"git -c 'alias.x=!perl -ne print $1' x",
		"git -c 'alias.x=!php ok.php $1' x",
		"git -c 'alias.x=!php -f ok.php' x",
		"git -c 'alias.x=!lua ok.lua $1' x",
		"git -c 'alias.x=!ipython ok.py' x",
		"git -c 'alias.x=!script -c ls log' x",
		"git -c 'alias.x=!make -f ok.mk $1' x",
		"git -c 'alias.x=!sed -n 1p $1' x",
		"git -c 'alias.x=!git ls-files | xargs -n 4 timeout -s KILL 5 wc -l' x",
		"git -c 'alias.x=!git ls-files | xargs grep -n env' x",
		"git -c 'alias.x=!git ls-files | xargs -0 nice -n 5 wc -l' x",
		"git -c 'alias.x=!git ls-files | parallel -j 4 wc -l {}' x",
		"git -c 'alias.x=!vim ok.txt' x",
		"git -c 'alias.x=!sh <<< \"git status\"' x",
		"git -c 'alias.x=!sh ok.sh' x",
		"git -c 'alias.x=!sed -n 1p f' x",
		"git -c 'alias.x=!git ls-files | xargs env LC_ALL=C wc -l' x",
		"git -c alias.y=status rebase -x 'git log' HEAD~1",
		"export \"$N=1\"; git status",
		"git -c core.abbrev=$N log",
		"git -c user.name=\"$N\" commit -m x",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.pager GIT_CONFIG_VALUE_0=cat git log",
		"GIT_CONFIG_PARAMETERS=\"'core.pager=cat'\" git log",
		"git status",
	} {
		if err := f.check(cmd, f.wt, "coder"); err != nil {
			t.Errorf("%q: blocked %v, want allow", cmd, err)
		}
	}
	for _, cmd := range []string{ // the pin is the coder's: these stay as they were for a role without it
		"git -c 'alias.x=!sh' x < f",
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.x GIT_CONFIG_VALUE_0=status git x",
		"git -c 'alias.X=!sh' x $(cat f)", // the case-insensitive match is the coder's too
	} {
		if err := f.check(cmd, f.wt, "lead"); err != nil {
			t.Errorf("lead %q: blocked %v, want allow", cmd, err)
		}
	}
}

// T-1035 / T-1083 / T-1152: xargs git config must match Python (stdin adds args; config expansion refuse on bare git).
func TestXargsGitConfig(t *testing.T) {
	f := newGitFix(t)
	cmd := "echo alias.x push | xargs git config --comment --get"
	direct := "git config --comment --get alias.x"
	for _, role := range []string{"coder", "cleaner", "judge", "director"} {
		f.blocked(t, cmd, f.wt, role)
		f.blocked(t, direct, f.wt, role)
	}
	for _, cmd := range []string{
		cmd,
		"echo alias.y push | xargs git config set --value --get",
		"echo alias.x push | xargs git config --co --get",
		"echo alias.x | xargs git config",
	} {
		f.blocked(t, cmd, f.wt, "coder")
	}
	err := f.check(cmd, f.wt, "cleaner")
	msg := Explain(err)
	if !strings.Contains(msg, "follows a value option") {
		t.Fatalf("cleaner stderr %q, want value-option refusal", msg)
	}
}

// T-1142: gitRunners inspects inner commands of submodule foreach, rebase -x, bisect run, difftool -x (T-0908).
func TestCoderGitRunnersInnerRefused(t *testing.T) {
	f := newGitFix(t)
	push := "git push origin main"
	cases := []struct {
		cmd  string
		want string
	}{
		{"git submodule foreach", "without a command"},
		{"git rebase -x", "without a command"},
		{`git rebase -x '` + push + `' HEAD~1`, "push origin"},
		{"git submodule $S", "subcommand is dynamic"},
		{`git rebase -x 'pytest -q' HEAD~1`, "full suite"},
	}
	for _, c := range cases {
		err := f.check(c.cmd, f.wt, "coder")
		if err == nil || IsDelegate(err) {
			t.Fatalf("%q: allowed, want block", c.cmd)
		}
		msg := Explain(err)
		if !strings.Contains(msg, c.want) {
			t.Fatalf("%q: %q, want substring %q", c.cmd, msg, c.want)
		}
	}
}

func TestCoderGitRunnersControlsAllowed(t *testing.T) {
	f := newGitFix(t)
	for _, cmd := range []string{
		"git submodule foreach 'git status'",
		"git rebase -x ./x.sh HEAD~1",
		"echo f | xargs git bisect good",
	} {
		f.allowed(t, cmd, f.wt, "coder")
	}
}

func TestWholePushFactoryRemoteLiteral(t *testing.T) {
	fac := "https://github.com/acme/widget.git"
	task := "t-1213"
	refTail := " HEAD:factory/" + task
	for _, remote := range []string{fac, "origin"} {
		text := "git push " + remote + refTail
		if _, _, ok := wholePush(text, task, fac); !ok {
			t.Errorf("wholePush(%q) = false, want true", text)
		}
	}
	for _, remote := range []string{fac + "/", fac + "//"} {
		text := "git push " + remote + refTail
		if _, _, ok := wholePush(text, task, fac); ok {
			t.Errorf("wholePush(%q) = true, want false", text)
		}
	}
}

// T-1040: xargs git rebase/difftool must refuse (stdin could supply -x/--exec).
func TestXargsGitRebaseDifftool(t *testing.T) {
	f := newGitFix(t)
	want := "stdin adds arguments"
	for _, cmd := range []string{
		"echo pick | xargs git rebase",
		"echo vimdiff | xargs git difftool",
	} {
		err := f.check(cmd, f.wt, "coder")
		if err == nil || IsDelegate(err) {
			t.Fatalf("%q: allowed, want block", cmd)
		}
		if !strings.Contains(Explain(err), want) {
			t.Fatalf("%q: %q, want %q in message", cmd, Explain(err), want)
		}
	}
}
