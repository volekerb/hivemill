package guard

import (
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Ported from tests/test_worker_guard_persist.py (T-0334: global/system git config, ~/.config/git, shell init
// files; Bash and the Edit/Write tools), tests/test_worker_guard_repocfg.py (T-0226: repo git config) and the
// persist cases of tests/test_worker_guard_data.py's neighbours. The command texts are verbatim; the expected exit is
// the one the Python test asserts. Everything runs through Check / PersistEdit, the entry points of the hook.

// pwHome is the home the test runs under: the fixture home after persistFix, else the one TestMain set.
func pwHome(t *testing.T) string {
	t.Helper()
	return pyRealpath(os.Getenv("HOME"))
}

var protectedRel = []string{".gitconfig", ".config/git/config", ".config/git/attributes", ".config/git/ignore", ".bashrc", ".zshrc",
	".zshenv", ".profile", ".bash_profile", ".zprofile"}

// noPushConfigRead is NO_PUSH_CONFIG_READ of tests/test_worker_guard_persist.py.
var noPushConfigRead = regexp.MustCompile(`--get|--list| -l(?: |$)`)

var persistRoles = []string{"coder", "qa", "reviewer"}

type chk struct{ t *testing.T }

func (c chk) blocked(cmd, role, cwd string) {
	c.t.Helper()
	if err := Check(cmd, cwd, role, false); err == nil {
		c.t.Errorf("should block (%s): %q", role, cmd)
	} else if IsDelegate(err) {
		c.t.Errorf("%q: delegated (%v)", cmd, err)
	}
}

func (c chk) allowed(cmd, role, cwd string) {
	c.t.Helper()
	if err := Check(cmd, cwd, role, false); err != nil {
		c.t.Errorf("should allow (%s): %q: %v", role, cmd, err)
	}
}

func persistFix(t *testing.T) chk {
	t.Helper()
	clearTermsEnv(t)
	SessionID = ""
	unsetEnv(t, "WORKER_GUARD_LIVE_HOME")
	unsetEnv(t, "WORKER_GUARD_SCRATCH")
	fxUseHome(t, fxHome(t, fxSymlinkFactory))
	return chk{t}
}

func TestPersistGitConfigGlobalAndSystemWritesBlocked(t *testing.T) {
	c := persistFix(t)
	for _, role := range persistRoles {
		for _, cmd := range []string{"git config --global user.name x", "git config --global --add core.fsmonitor /tmp/x",
			"git config --global --unset user.name", "git config --global --unset-all a.b",
			"git config --global --replace-all a.b c", "git config --global --edit",
			"git config --global -e", "git config --global --rename-section a b",
			"git config --global --remove-section a", "git config --system core.fsmonitor x",
			"git config --global set a.b c", "git config --global unset a.b",
			"git -c core.pager=cat config --global a.b c", "git -C /tmp config --global a.b c",
			"git config --glo a.b c", "git config a.b c --global",
			"env git config --global a.b c", "sh -c 'git config --global a.b c'"} {
			c.blocked(cmd, role, "")
		}
	}
}

func TestPersistGitConfigFileToProtectedPathBlocked(t *testing.T) {
	c := persistFix(t)
	pw := pwHome(t)
	for _, role := range persistRoles {
		for _, rel := range protectedRel {
			c.blocked("git config -f "+pw+"/"+rel+" core.fsmonitor x", role, "")
		}
	}
	for _, cmd := range []string{"git config --file ~/.gitconfig a.b c", "git config --file=$HOME/.config/git/config a.b c",
		"git config -f${HOME}/.gitconfig a.b c", "git config -f /etc/gitconfig a.b c",
		"git config -f ~/x/../.gitconfig a.b c", "git config --file ~/.gitconfig --unset a.b"} {
		c.blocked(cmd, "coder", "")
	}
}

func TestPersistAliasRoutesToGlobalConfigBlocked(t *testing.T) {
	c := persistFix(t)
	c.blocked("git -c alias.c=config c --global a.b c", "coder", "")
	c.blocked("git -c 'alias.c=!git config --global a.b c' c", "coder", "")
	c.blocked("git -c 'alias.c=!echo x >> ~/.bashrc' c", "coder", "")
}

func TestPersistBashWritesToEveryProtectedPathBlocked(t *testing.T) {
	c := persistFix(t)
	pw := pwHome(t)
	for _, role := range persistRoles {
		rels := protectedRel
		if role != "coder" {
			rels = protectedRel[:1]
		}
		for _, rel := range rels {
			for _, spell := range []string{"~/" + rel, "$HOME/" + rel, pw + "/" + rel, pw + "/x/../" + rel} {
				for _, tmpl := range []string{"echo x > {p}", "echo x >> {p}", "echo x | tee {p}", "cp /tmp/a {p}",
					"mv /tmp/a {p}", "ln -sf /tmp/a {p}", "install -m644 /tmp/a {p}",
					"sed -i s/a/b/ {p}", "dd if=/tmp/a of={p}", "bash -c 'echo x > {p}'"} {
					c.blocked(strings.ReplaceAll(tmpl, "{p}", spell), role, "")
				}
			}
		}
	}
	for _, cmd := range []string{"cp /tmp/a /etc/gitconfig", "echo x > /etc/gitconfig", "install /tmp/a /etc/gitconfig",
		"cp /tmp/a ~/.config/git/", "cp -t ~/.config/git /tmp/a", "mv ~/.bashrc /tmp/gone",
		"ln /tmp/a ~/.bashrc", "ln ~/.bashrc /tmp/hard", "echo x > ~/.config/git/sub/new"} {
		c.blocked(cmd, "coder", "")
	}
}

func TestPersistRelativeAndCdSpellingsBlocked(t *testing.T) {
	c := persistFix(t)
	pw := pwHome(t)
	c.blocked("cd ~ && echo x > .bashrc", "coder", "")
	c.blocked("cd && echo x >> .zshrc", "coder", "")
	c.blocked("cd ~/.config/git && echo x > config", "coder", "")
	c.blocked("echo x > .bashrc", "coder", pw)
	c.blocked("echo x > ../.zshrc", "coder", filepath.Join(pw, "factory"))
	c.blocked("cd $SOMEWHERE && echo x > .bashrc", "coder", "") // unknown cwd: the name alone decides
	c.blocked("echo x > ~/.bash*", "coder", "")
	c.blocked("echo x > ~/.{bashrc,motd}", "coder", "")
	c.blocked("echo x > $X/.bashrc", "coder", "")
}

func TestPersistSelfReviewBypassesBlocked(t *testing.T) {
	c := persistFix(t)
	for _, cmd := range []string{"cp /tmp/.bashrc ~/", "cp /tmp/.bashrc ~", "cp -t ~ /tmp/.gitconfig", "mv /tmp/.bashrc ~",
		"cp /tmp/config ~/.config/git/", "f=~/.bashrc; echo x > $f", "f=.bashrc; echo x > ~/$f",
		"export F=.bashrc; echo x > ~/$F", "echo x > ~/.$(echo bashrc)", "echo x > $(echo ~)/.bashrc",
		"echo x > ~/.bash$'r'c", "git -c alias.c='!git config --global' c a b",
		"echo x > ~/.config/g*/config", "echo x > ~/.config/*/config", "ln -sfn /tmp/e ~/.config"} {
		c.blocked(cmd, "coder", "")
	}
	for _, cmd := range []string{"cp /tmp/a.txt ~/a.txt", "f=/tmp/o; echo x > $f", "echo x > $(mktemp -d)/a", "echo x > $OUT/a",
		"cp .bashrc.sample /tmp/"} {
		c.allowed(cmd, "coder", "")
	}
}

func TestPersistSymlinkSpellingBlocked(t *testing.T) {
	c := persistFix(t)
	pw := pwHome(t)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".bashrc", ".gitconfig", ".config/git"} {
		name := "l" + strings.ReplaceAll(strings.ReplaceAll(rel, "/", "_"), ".", "")
		link := filepath.Join(tmp, name)
		if err := os.Symlink(filepath.Join(pw, rel), link); err != nil {
			t.Fatal(err)
		}
		c.blocked("echo x > "+link, "coder", "")
		if rel == ".config/git" {
			c.blocked("echo x > "+link+"/config", "coder", "")
		} else {
			c.blocked("cp /tmp/a "+link, "coder", "")
		}
	}
}

func TestPersistInterpreterAndEditorNamingProtectedFileBlocked(t *testing.T) {
	c := persistFix(t)
	for _, cmd := range []string{"python3 -c \"open('/x/.bashrc','a')\"", "python3 -c \"open('~/.gi'+'tconfig','w')\"",
		"vim ~/.zshrc", "perl -pi -e 's/a/b/' ~/.profile", "python3 - <<'EOF'\nopen('/h/.bashrc','a').write('x')\nEOF",
		"awk 'BEGIN{print 1 > \"/h/.zshenv\"}'"} {
		c.blocked(cmd, "coder", "")
	}
}

func TestPersistReadOnlyAndRepoLocalFormsAllowed(t *testing.T) {
	c := persistFix(t)
	for _, role := range persistRoles {
		for _, cmd := range []string{"git config --global --get user.name", "git config --global user.name",
			"git config --global --list", "git config --global -l", "git config --global --get-all a.b",
			"git config --global --get-regexp user", "git config --global get user.name",
			"git config --global list", "git config --global --type bool --get a.b",
			"git config --system --list", "git config -f ~/.gitconfig --get user.name",
			"git config --file ~/.gitconfig --list", "git config --get user.name",
			"git config user.name", "git config --local --get a.b",
			"git -c alias.c=config c --get a.b",
			"cat ~/.bashrc", "grep PATH ~/.zshrc", "cat ~/.gitconfig ~/.config/git/config",
			"cp ~/.bashrc /tmp/bashrc.copy", "cp ~/.config/git/config /tmp/c", "ls ~/.config/git",
			"echo x > .bashrc.sample", "echo x > notes.profile", "echo x > ~/.bashrc.d.txt",
			"echo x > /tmp/gitconfig", "echo x > ~/.config/gitx", "echo x > ~/.config/gitkraken/c",
			"sed -i s/a/b/ src/.profile.in", "echo x >> out.txt", "tee notes.txt"} {
			if (role == "qa" || role == "reviewer") && strings.HasPrefix(cmd, "git") &&
				(strings.HasPrefix(cmd, "git -c") || !noPushConfigRead.MatchString(cmd)) {
				continue // T-0755: read-only roles run only the --get/--list forms of git config (allow-list)
			}
			c.allowed(cmd, role, "")
		}
	}
}

// layout builds the git directories the repo-config rules look at: a stand-in live checkout with a linked worktree,
// a clone and a bare repository in the worker's scratchpad.
type repoFix struct {
	tmp, home, wt, scratch, clone, bare string
}

func mkRepo(t *testing.T, dir string) {
	t.Helper()
	for _, d := range []string{filepath.Join(dir, "objects"), filepath.Join(dir, "info")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, dir, "HEAD", "ref: refs/heads/main\n")
}

func newRepoFix(t *testing.T) (*repoFix, chk) {
	t.Helper()
	c := persistFix(t)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &repoFix{tmp: tmp, home: filepath.Join(tmp, "live"), scratch: filepath.Join(tmp, "scratch")}
	f.wt = filepath.Join(f.home, "worktrees", "T-1")
	f.clone = filepath.Join(f.scratch, "clone")
	f.bare = filepath.Join(f.scratch, "bare.git")
	mkRepo(t, filepath.Join(f.home, ".git"))
	if err := os.MkdirAll(filepath.Join(f.home, ".git", "worktrees", "T-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.wt, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.wt, ".git", "gitdir: "+f.home+"/.git/worktrees/T-1\n")
	writeFile(t, filepath.Join(f.home, ".git", "worktrees", "T-1"), "commondir", "../..\n")
	mkRepo(t, filepath.Join(f.clone, ".git"))
	mkRepo(t, f.bare)
	t.Setenv("WORKER_GUARD_LIVE_HOME", f.home)
	t.Setenv("WORKER_GUARD_SCRATCH", f.scratch)
	return f, c
}

func TestPersistRepoLocalConfigInOwnWorktreeAllowed(t *testing.T) {
	c := persistFix(t)
	tmp := t.TempDir()
	mkRepo(t, filepath.Join(tmp, ".git"))
	for _, cmd := range []string{"echo x > .gitconfig", "echo x > .bashrc", "git config --get user.name", "git config --list"} {
		c.allowed(cmd, "coder", tmp)
	}
}

func TestPersistGitConfigWriteWithEnvAssignmentBlocked(t *testing.T) {
	c := persistFix(t)
	for _, role := range persistRoles {
		for _, cmd := range []string{"GIT_CONFIG=~/.gitconfig git config core.fsmonitor x",
			"export GIT_CONFIG=~/.gitconfig; git config core.fsmonitor x",
			"GIT_CONFIG=$HOME/.config/git/config git config a.b c",
			"env GIT_CONFIG_GLOBAL=~/.gitconfig git config a.b c",
			"declare -x GIT_CONFIG=~/.gitconfig; git config a.b c",
			"HOME=/tmp git config --file .gitconfig a.b c",
			"export XDG_CONFIG_HOME=/tmp/x && git config -f x/git/config a.b c"} {
			c.blocked(cmd, role, "")
		}
	}
}

func TestPersistRepoLocalConfigAndReadsStayAllowed(t *testing.T) {
	c := persistFix(t)
	for _, cmd := range []string{"git config --get a.b", "git -C . config --list", "git config --get user.name",
		"awk 1 ~/.zshrc", "awk '{print $1}' ~/.gitconfig", "echo HOME=1; git status"} {
		c.allowed(cmd, "coder", "")
	}
	c.blocked("awk -i inplace 1 ~/.zshrc", "coder", "")
}

func TestPersistHQModeUnchanged(t *testing.T) {
	persistFix(t)
	pw := pwHome(t)
	for _, cmd := range []string{"git config --global user.name x", "echo x > ~/.bashrc", "cp /tmp/a ~/.gitconfig"} {
		if err := Check(cmd, "", "", true); err != nil {
			t.Errorf("hq %q: %v", cmd, err)
		}
	}
	// HQ settings do not route the Edit tools to the hook (main skips PersistEdit with --hq), the rule itself blocks
	if code, _ := PersistEdit(map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": pw + "/.bashrc"}}, "coder"); code != 2 {
		t.Errorf("PersistEdit on the rc file: exit %d, want 2", code)
	}
}

func editCall(tool, key, path, cwd string) (int, string) {
	return PersistEdit(map[string]any{"tool_name": tool, "cwd": cwd, "tool_input": map[string]any{key: path}}, "coder")
}

func TestPersistEditWritePayloadsToProtectedPathsBlocked(t *testing.T) {
	persistFix(t)
	pw := pwHome(t)
	for _, role := range persistRoles {
		_ = role // the Edit rule is the same for every worker role (the settings route it, see main)
		for _, tk := range [][2]string{{"Edit", "file_path"}, {"Write", "file_path"}, {"MultiEdit", "file_path"}, {"NotebookEdit", "notebook_path"}} {
			rels := protectedRel[:3]
			if tk[0] == "Write" {
				rels = protectedRel
			}
			for _, rel := range rels {
				for _, spell := range []string{pw + "/" + rel, "~/" + rel, "$HOME/" + rel, pw + "/x/../" + rel} {
					if code, msg := editCall(tk[0], tk[1], spell, "/tmp"); code != 2 {
						t.Errorf("%s %s: exit %d %q, want 2", tk[0], spell, code, msg)
					}
				}
			}
		}
		if code, _ := editCall("Write", "file_path", "/etc/gitconfig", "/tmp"); code != 2 {
			t.Error("/etc/gitconfig allowed")
		}
	}
	if code, _ := editCall("Edit", "file_path", ".bashrc", pw); code != 2 {
		t.Error("relative .bashrc in the home allowed")
	}
	if code, _ := editCall("Write", "file_path", "../.zshrc", filepath.Join(pw, "factory")); code != 2 {
		t.Error("../.zshrc from ~/factory allowed")
	}
}

func TestPersistEditSymlinkPayloadBlocked(t *testing.T) {
	persistFix(t)
	pw := pwHome(t)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "rc")
	if err := os.Symlink(filepath.Join(pw, ".zshrc"), link); err != nil {
		t.Fatal(err)
	}
	if code, _ := editCall("Write", "file_path", link, "/tmp"); code != 2 {
		t.Error("write through a symlink to the rc file allowed")
	}
}

func TestPersistEditOtherPathsAllowedAndUnreadablePayloadFailsClosed(t *testing.T) {
	persistFix(t)
	pw := pwHome(t)
	for _, path := range []string{"/tmp/x.txt", pw + "/factory/README.md", pw + "/.config/gitx", pw + "/.bashrc.bak", "notes.md"} {
		if code, msg := editCall("Write", "file_path", path, "/tmp"); code != 0 {
			t.Errorf("%s: exit %d %q, want 0", path, code, msg)
		}
	}
	for _, data := range []map[string]any{
		{"tool_name": "Write", "tool_input": map[string]any{}},
		{"tool_name": "Edit", "tool_input": map[string]any{"file_path": float64(7)}},
		{"tool_name": "Edit", "tool_input": "x"},
		{"tool_name": "Edit"},
		{"tool_name": "Edit", "tool_input": map[string]any{"file_path": "", "notebook_path": ""}},
	} {
		if code, msg := PersistEdit(data, "coder"); code != 2 || !strings.Contains(msg, "without a readable file_path") {
			t.Errorf("%v: exit %d %q, want 2 failing closed", data, code, msg)
		}
	}
	// the falsy file_path falls through to notebook_path, as `or` does
	if code, _ := PersistEdit(map[string]any{"tool_input": map[string]any{"file_path": "", "notebook_path": pw + "/.bashrc"}}, "coder"); code != 2 {
		t.Error("empty file_path with a protected notebook_path allowed")
	}
}

// ── tests/test_worker_guard_repocfg.py ──

func TestRepoCfgExecCapableKeysBlockedFromAWorktreeForEveryRole(t *testing.T) {
	f, c := newRepoFix(t)
	for _, role := range []string{"coder", "qa", "reviewer", "judge", "cleaner", "pm", "scout", "evaluator", "researcher"} {
		for _, kv := range []string{"filter.x.smudge cmd", "filter.x.clean cmd", "diff.x.textconv cmd", "core.hooksPath x",
			"core.fsmonitor cmd", "core.sshCommand cmd", "remote.origin.uploadpack cmd"} {
			c.blocked("git config "+kv, role, f.wt)
		}
	}
}

func TestRepoCfgEveryWriteFormBlocked(t *testing.T) {
	f, c := newRepoFix(t)
	for _, cmd := range []string{"git config --add a.b c", "git config --unset a.b", "git config --unset-all a.b",
		"git config --replace-all a.b c", "git config --rename-section a b", "git config --remove-section a",
		"git config --edit", "git config -e", "git config --local a.b c", "git config --worktree a.b c",
		"git config set a.b c", "git config unset a.b", "git config edit", "git config a.b c",
		"git config --type bool a.b true"} {
		c.blocked(cmd, "qa", f.wt)
	}
}

func TestRepoCfgOtherDirectoriesAndShapesBlocked(t *testing.T) {
	f, c := newRepoFix(t)
	for _, role := range []string{"coder", "qa"} {
		c.blocked("git -C "+f.wt+" config core.hooksPath x", role, f.tmp)
		c.blocked("git -C "+f.home+" config core.hooksPath x", role, f.tmp)
		c.blocked("git --git-dir="+f.home+"/.git config core.hooksPath x", role, f.wt)
		c.blocked("git --git-dir "+f.home+"/.git config core.hooksPath x", role, f.wt)
		c.blocked("git --work-tree "+f.wt+" config core.hooksPath x", role, f.wt)
		c.blocked("cd "+f.tmp+" ; git config core.hooksPath x", role, f.wt)
		c.blocked("cd "+f.home+" && git config core.hooksPath x", role, f.wt)
		c.blocked("cd /nonexistent ; git config core.hooksPath x", role, f.wt)
		c.blocked("cd $SOMEWHERE && git config core.hooksPath x", role, f.wt)
		c.blocked("GIT_DIR=/x/.git git config core.hooksPath x", role, f.wt)
		c.blocked("env git config core.hooksPath x", role, f.wt)
		c.blocked("sh -c 'git config core.hooksPath x'", role, f.wt)
		c.blocked("git -c core.pager=cat config core.hooksPath x", role, f.wt)
		c.blocked("git -c alias.c='config core.hooksPath x' c", role, f.wt)
		c.blocked("git config --file "+f.home+"/.git/config core.hooksPath x", role, f.wt)
		c.blocked("git config --file /tmp/elsewhere core.hooksPath x", role, f.wt)
	}
}

func TestRepoCfgGitRemoteWritesBlockedReadsAllowed(t *testing.T) {
	f, c := newRepoFix(t)
	for _, role := range []string{"coder", "qa"} {
		for _, sub := range []string{"add up ~/factory", "set-url origin x", "rename origin o", "remove origin", "rm origin",
			"set-head origin main", "set-branches origin main"} {
			c.blocked("git remote "+sub, role, f.wt)
		}
		c.blocked("cd "+f.tmp+" ; git remote add up "+f.home, role, f.wt)
		c.blocked("git -C "+f.home+" remote add up x", role, f.wt)
		for _, cmd := range []string{"git remote", "git remote -v", "git remote show origin", "git remote get-url origin"} {
			c.allowed(cmd, role, f.wt)
		}
	}
}

func TestRepoCfgReadsAllowed(t *testing.T) {
	f, c := newRepoFix(t)
	for _, cmd := range []string{"git config --get user.name", "git config --get-all a.b", "git config --get-regexp user",
		"git config --list", "git config -l", "git config get user.name", "git config list",
		"git config --local --get a.b", "git config --show-origin --list", "git config user.name",
		"git -C " + f.home + " config --get remote.origin.url", "git --git-dir=" + f.home + "/.git config --list"} {
		for _, role := range []string{"coder", "judge"} {
			c.allowed(cmd, role, f.wt)
		}
	}
}

func TestRepoCfgFileInsideScratchpadAllowed(t *testing.T) {
	f, c := newRepoFix(t)
	for _, role := range []string{"coder", "judge"} {
		c.allowed("git config --file "+f.scratch+"/x.cfg k v", role, f.wt)
		c.allowed("git config -f "+f.scratch+"/x.cfg --add k v", role, f.wt)
		c.allowed("cd "+f.scratch+" && git config --file x.cfg k v", role, f.wt)
	}
}

func TestRepoCfgCloneInsideScratchpadAllowedLinkedWorktreeNot(t *testing.T) {
	f, c := newRepoFix(t)
	for _, role := range []string{"coder", "judge"} {
		c.allowed("git -C "+f.clone+" config user.name x", role, f.wt)
		c.allowed("git -C "+f.clone+" remote add o ../elsewhere", role, f.wt)
		c.allowed("cd "+f.clone+" && git config core.autocrlf false", role, f.wt)
		c.allowed("git config core.autocrlf false", role, f.clone)
		c.allowed("git --git-dir "+f.clone+"/.git config a.b c", role, f.wt)
		c.allowed("git -C "+f.scratch+"/bare.git config a.b c", role, f.wt)
	}
	// a linked worktree in the scratchpad shares the live checkout's config
	lw := filepath.Join(f.scratch, "lw")
	if err := os.MkdirAll(filepath.Join(f.home, ".git", "worktrees", "lw"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.home, ".git", "worktrees", "lw"), "commondir", "../..\n")
	if err := os.MkdirAll(lw, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, lw, ".git", "gitdir: "+f.home+"/.git/worktrees/lw\n")
	c.blocked("git -C "+lw+" config core.hooksPath x", "coder", f.wt)
	c.blocked("git config core.hooksPath x", "coder", lw)
}

func TestRepoCfgEditWriteAndRedirectsToRepoConfigBlocked(t *testing.T) {
	f, c := newRepoFix(t)
	gitdir := filepath.Join(f.home, ".git")
	targets := []string{gitdir + "/config", f.wt + "/.git/config", f.wt + "/.git/config.worktree",
		gitdir + "/config.worktree", gitdir + "/worktrees/T-1/config.worktree", gitdir + "/info/attributes",
		f.scratch + "/bare.git/../../live/.git/config"}
	for _, role := range []string{"coder", "qa"} {
		for _, target := range targets {
			for _, tool := range []string{"Edit", "Write", "MultiEdit"} {
				code, msg := PersistEdit(map[string]any{"tool_name": tool, "tool_input": map[string]any{"file_path": target}}, "coder")
				if code != 2 || !strings.Contains(msg, "accident prevention") {
					t.Errorf("%s %s: exit %d %q, want 2 with the repo-config reason", tool, target, code, msg)
				}
			}
			for _, cmd := range []string{"echo x >> " + target, "echo x > " + target, "tee -a " + target, "cp /tmp/f " + target,
				"mv /tmp/f " + target, "ln -sf /tmp/f " + target, "install /tmp/f " + target, "sed -i s/a/b/ " + target,
				"dd if=/tmp/f of=" + target} {
				c.blocked(cmd, role, f.wt)
			}
		}
		c.blocked("echo x >> .git/config", role, f.wt)
		c.blocked("echo x >> ../../.git/config", role, f.wt)
		c.blocked("echo x >> .git/info/attributes", role, f.home)
	}
}

func TestRepoCfgBareRepoConfigBlockedOutsideScratchpadOnly(t *testing.T) {
	f, c := newRepoFix(t)
	bare := filepath.Join(f.tmp, "bare.git")
	mkRepo(t, bare)
	c.blocked("echo x >> "+bare+"/config", "coder", f.wt)
	c.blocked("echo x >> "+bare+"/info/attributes", "coder", f.wt)
	c.allowed("echo x >> "+f.scratch+"/bare.git/config", "coder", f.wt)
	c.allowed("echo x >> "+f.clone+"/.git/config", "coder", f.wt)
	if code, msg := PersistEdit(map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": f.clone + "/.git/config"}}, "coder"); code != 0 {
		t.Errorf("Write into the scratchpad clone: exit %d %q, want 0", code, msg)
	}
}

func TestRepoCfgReadingAndUnrelatedConfigFilesAllowed(t *testing.T) {
	f, c := newRepoFix(t)
	gitdir := filepath.Join(f.home, ".git")
	for _, cmd := range []string{"cat " + gitdir + "/config", "grep url " + gitdir + "/config", "cp " + gitdir + "/config /tmp/c",
		"echo x > config", "echo x > config.json", "echo x > " + f.wt + "/config", "echo x > app/.git/hooks-x",
		"echo x > " + f.wt + "/docs/config.md", "echo x > ./info/attributes"} {
		c.allowed(cmd, "coder", f.wt)
	}
}

func TestRepoCfgMessageExplainsTheAlternative(t *testing.T) {
	f, _ := newRepoFix(t)
	err := Check("git config core.hooksPath x", f.wt, "coder", false)
	if err == nil {
		t.Fatal("allowed")
	}
	msg := Explain(err)
	for _, want := range []string{"--file", "scratchpad", "not a security boundary"} {
		if !strings.Contains(msg, want) {
			t.Errorf("stderr %q lacks %q", msg, want)
		}
	}
}

// ── helpers of the persist rules ──

func TestPersistHelpers(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"a", []string{"a"}},
		{"~/.{bashrc,motd}", []string{"~/.bashrc", "~/.motd"}},
		{"{a,b}{c,d}", []string{"ac", "ad", "bc", "bd"}},
		{"{a}", []string{"{a}"}},
		{"{a,{b,c}}", []string{"a", "b", "a", "c"}},
		{"x{,y}", []string{"x", "xy"}},
	} {
		if got := braceExpand(c.in); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("braceExpand(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"$A/x", "1/x"}, {"${A}x", "1x"}, {"$B", "$B"}, {"$", "$"}, {"${", "${"}, {"${A", "1"}, {"$é", "$é"},
	} {
		if got := substVars(c.in, map[string]string{"A": "1"}); got != c.want {
			t.Errorf("substVars(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// T-0957: the Edit tools refuse ~/.local/bin (as written, resolved, relative to the cwd, unexpanded $) and allow look-alikes.
func TestPersistEditLocalBinBlockedAndLookAlikesAllowed(t *testing.T) {
	persistFix(t)
	pw := pwHome(t)
	for _, tk := range [][2]string{{"Edit", "file_path"}, {"Write", "file_path"}, {"MultiEdit", "file_path"}, {"NotebookEdit", "notebook_path"}} {
		for _, spell := range []string{"~/.local/bin/git", "$HOME/.local/bin/git", pw + "/.local/bin/git", pw + "/.local/bin/factory",
			pw + "/.local/bin/../bin/git", "/tmp/$X/.local/bin/git"} {
			if code, msg := editCall(tk[0], tk[1], spell, "/tmp"); code != 2 {
				t.Errorf("%s %s: exit %d %q, want 2", tk[0], spell, code, msg)
			}
		}
		if code, _ := editCall(tk[0], tk[1], "git", pw+"/.local/bin"); code != 2 {
			t.Errorf("%s relative git with cwd ~/.local/bin allowed", tk[0])
		}
		for _, ok := range []string{"~/.local/binx/foo", pw + "/.local/binx/foo", "/usr/local/bin/foo", "/tmp/x.txt"} {
			if code, msg := editCall(tk[0], tk[1], ok, "/tmp"); code != 0 {
				t.Errorf("%s %s: exit %d %q, want 0", tk[0], ok, code, msg)
			}
		}
	}
}

// TestPersistStartupFilesAndDownloads (T-2496, T-0337): the login/logout startup files, the home spellings of `git -C`
// and `~user/`, and the output options of the two download tools, checked against the same protected paths.
func TestPersistStartupFilesAndDownloads(t *testing.T) {
	c := persistFix(t)
	pw := pwHome(t)
	every := append([]string{".bash_login", ".zlogin", ".zlogout"}, protectedRel...)

	t.Run("startup files", func(t *testing.T) {
		c := chk{t}
		for _, rel := range every {
			for _, spell := range []string{"~/" + rel, "$HOME/" + rel, pw + "/" + rel, pw + "/x/../" + rel} {
				for _, tmpl := range []string{"echo x >> {p}", "echo x | tee {p}", "cp /tmp/a {p}", "sed -i s/a/b/ {p}"} {
					c.blocked(strings.ReplaceAll(tmpl, "{p}", spell), "coder", "")
				}
				for _, tk := range [][2]string{{"Edit", "file_path"}, {"Write", "file_path"}, {"MultiEdit", "file_path"}, {"NotebookEdit", "notebook_path"}} {
					if code, msg := editCall(tk[0], tk[1], spell, "/tmp"); code != 2 {
						t.Errorf("%s %s: exit %d %q, want 2", tk[0], spell, code, msg)
					}
				}
			}
			// the name alone decides: unknown directory, code of an interpreter
			c.blocked("cd $SOMEWHERE && echo x > "+rel, "coder", "")
			c.blocked("python3 -c \"open('/h/"+rel+"','a')\"", "coder", "")
		}
	})

	t.Run("home spellings", func(t *testing.T) {
		c := chk{t}
		u, err := user.Current()
		if err != nil {
			t.Fatal(err)
		}
		fxUseHome(t, pyRealpath(u.HomeDir)) // ~user is the passwd home, so the protected paths must be that home's
		for _, rel := range every {
			spell := "~" + u.Username + "/" + rel
			for _, cmd := range []string{"echo x > " + spell, "cp /tmp/a " + spell, "curl -o " + spell + " https://example.com/a",
				"wget -O " + spell + " https://example.com/a"} {
				c.blocked(cmd, "coder", "/tmp")
			}
			if code, msg := editCall("Write", "file_path", spell, "/tmp"); code != 2 {
				t.Errorf("Write %s: exit %d %q, want 2", spell, code, msg)
			}
			for _, dir := range []string{"~", "~/", "~" + u.Username, "$HOME"} {
				c.blocked("git -C "+dir+" config --file "+rel+" a.b c", "coder", "/tmp")
			}
		}
	})

	fxUseHome(t, pw) // the subtest's cleanup dropped this host
	t.Run("downloads", func(t *testing.T) {
		c := chk{t}
		for _, role := range persistRoles {
			for _, rel := range every {
				for _, spell := range []string{"~/" + rel, "$HOME/" + rel, pw + "/" + rel} {
					for _, tmpl := range []string{"curl -o {p} {u}", "curl -o{p} {u}", "curl -fsSLo {p} {u}", "curl {u} --output {p}",
						"curl -Hfoo -o {p} {u}", "curl -D {p} {u}", "curl -c {p} {u}", "curl --dump-header {p} {u}",
						"curl --stderr {p} {u}", "curl --trace-ascii {p} {u}", "curl --etag-save {p} {u}",
						"wget -O {p} {u}", "wget -O{p} {u}", "wget -qO {p} {u}", "wget --output-document={p} {u}",
						"wget --output-document {p} {u}", "wget -o {p} {u}", "wget -a {p} {u}", "wget --save-cookies {p} {u}"} {
						c.blocked(strings.NewReplacer("{p}", spell, "{u}", "https://example.com/a").Replace(tmpl), role, "")
					}
				}
			}
		}
		for _, cmd := range []string{
			"cd ~ && curl -o .bashrc https://example.com/a", "cd ~ && curl -O https://example.com/.zlogin",
			"cd ~ && curl -sSO 'https://example.com/.zlogin?x=1'", "cd ~ && curl --remote-name https://example.com/.bashrc",
			"cd ~ && wget https://example.com/.bash_login", "wget -P ~ https://example.com/.zlogout",
			"wget --directory-prefix=$HOME https://example.com/.bashrc", "wget -P ~/.config/git https://example.com/config",
			"curl --output-dir ~ -o .zlogin https://example.com/a", "curl --output-dir ~ -O https://example.com/.bashrc",
			"curl -o config --output-dir ~/.config/git https://example.com/a", "cd ~/.config/git && curl -O https://example.com/a",
			"cd ~/.config/git && curl -O $URL", "curl -o /etc/gitconfig https://example.com/a",
			"f=~/.zlogin; curl -o $f https://example.com/a", "sh -c 'curl -o ~/.bashrc https://example.com/a'",
			"timeout 5 /usr/bin/wget -O ~/.zlogin https://example.com/a",
			"curl -o /tmp/a https://example.com/a -o ~/.bashrc https://example.com/b",
			// an option's value that looks like an option must not hide the real one
			"curl -Ho -o ~/.bashrc https://example.com/a", "curl -H -o -o ~/.bashrc https://example.com/a",
			"curl --user-agent -o -o ~/.bashrc https://example.com/a", "wget --user-agent -O -O ~/.bashrc https://example.com/a",
			"cd ~ && curl -4O https://example.com/.bashrc", "cd ~ && curl -#O https://example.com/.bashrc",
			"cd ~ && wget https://example.com/%2Ebashrc", "cd ~ && u=https://example.com/.bashrc; wget $u",
			"cd $SOMEWHERE && wget https://example.com/.zlogin", "wget -e output_document=~/.bashrc https://example.com/a",
			"curl -w '%output{" + pw + "/.bashrc}x' https://example.com/a",
			"curl -w '%output{>>" + pw + "/.bashrc}x' https://example.com/a",
			"curl --ssl-sessions ~/.bashrc https://example.com/a", "wget --rejected-log=~/.bashrc https://example.com/a",
			"cd ~ && curl --ssl-sessions .zlogin https://example.com/a", "wget --rejected-log ~/.zlogin https://example.com/a",
			"wget -e 'output_document = " + pw + "/.bashrc' https://example.com/a", "wget -e 'dir_prefix=" + pw + "' https://example.com/.bashrc",
			"wget -x -nH -P ~ https://example.com/.config/git/config", "wget -r -nH --cut-dirs=1 -P ~ https://example.com/a/.config/git/config",
			"cd ~ && wget -U -O https://example.com/.bashrc", "cd ~ && wget --user-agent -O https://example.com/.bashrc",
			"cd ~ && wget --user-ag -O https://example.com/.bashrc", "wget -P '' -O ~/.bashrc https://example.com/a",
			"cd ~ && wget -P '' https://example.com/.bashrc", "cd ~ && curl -O https://example.com/.bashrc/",
			"wget -P ~ --default-page=.bashrc https://example.com/a/", "curl --expand-output ~/.bashrc https://example.com/a",
			"curl --variable f=.bashrc --expand-output '" + pw + "/{{f}}' https://example.com/a",
			"curl -K - <<< 'output = \"" + pw + "/.bashrc\"'", "curl -K - <<'EOF'\nurl = https://example.com/a\n-o " + pw + "/.bashrc\nEOF",
			"echo 'output = " + pw + "/.bashrc' | curl -K -", "cd ~ && curl -K - <<'EOF'\nremote-name\nurl = https://example.com/.bashrc\nEOF",
			"curl -o '" + pw + "/.bash#1' 'https://example.com/{rc,login}'", "curl -o '" + pw + "/#1' 'https://example.com/{.bashrc,a}'",
			"curl -o ~/$(echo .bashrc) https://example.com/a", "wget -O ~/$(echo .bashrc) https://example.com/a",
			"curl -sSo $(echo ~/.zlogin) https://example.com/a",
			// curl settings, URL lists and formats on stdin
			"curl -K - <<'EOF'\nurl = https://example.com/a\nuser-agent = \"\"\noutput = " + pw + "/.bashrc\nEOF",
			"cd ~/.config/git && curl -K - <<'EOF'\nuser-agent = \"\"\noutput = config # x\nurl = https://example.com/a\nEOF",
			"curl -K - <<< 'output = \"" + pw + "/.bashrc\" # rc'",
			"echo -e 'output = " + pw + "/.bashrc\\nurl = https://example.com/a' | curl -K -",
			"printf '%s\\n' 'url = https://example.com/a' 'output = " + pw + "/.bashrc' | curl -K -",
			"curl -K - <<'EOF'\nurl = https://example.com/a\nwrite-out = \"done\\n%output{" + pw + "/.bashrc}x\"\nEOF",
			"curl -w @- https://example.com/a <<< '%output{" + pw + "/.bashrc}x'",
			"cd ~ && curl --url @- <<< https://example.com/.bashrc", "cd ~ && wget -i - <<< https://example.com/.bash_login",
			"wget -P ~ -i - <<< https://example.com/.zlogin",
			// names built by a substitution, curl's variables or a shell variable
			"curl -o $(echo ~)/.bashrc https://example.com/a", "curl -o `echo ~/.bashrc` https://example.com/a",
			"curl -o \"$HOME\"/$(echo .bashrc) https://example.com/a", "cd ~ && curl -O https://example.com/$(echo .bashrc)",
			"cd ~ && wget https://example.com/$(echo .bashrc)", "wget -P $(echo ~/.config/git) https://example.com/config",
			"curl --output-dir $(echo ~/.config/git) -o config https://example.com/a",
			"wget -e output_document=$(echo ~/.bashrc) https://example.com/a",
			"cd ~ && curl --variable f=.bashrc --expand-url 'https://example.com/{{f}}' -O",
			"opts=\"-o $HOME/.bashrc\"; curl $opts https://example.com/a", "o=-o; curl $o ~/.bashrc https://example.com/a",
			"curl --user-ag -- -o ~/.bashrc https://example.com/a",
			// curl's own reading of the URL
			"cd ~ && curl -O 'https://example.com/{a/.bashrc,b}'", "cd ~ && curl -O 'https://example.com/{.bashrc}'",
			"cd ~ && curl -O https://example.com/.bashrc/.", "cd ~ && curl -O https://example.com/.bashrc/x/..",
			"cd ~ && curl --url https://example.com/.bashrc -O", "curl --cookie a --cookie-jar ~/.bashrc https://example.com/a",
			"curl --output-dir /tmp -o a https://example.com/a --next -o ~/.bashrc https://example.com/b",
			"hdr='X: a -H'; curl -H \"$hdr\" -o ~/.bashrc https://example.com/a", "sh -c \"curl -o \\$(echo ~/.bashrc) https://example.com/a\"",
			"cd ~/.config/git && echo -e 'output = config\\nurl = https://example.com/a' | curl -K -",
			"o=-o; curl \"$o\" ~/.bashrc https://example.com/a", "o=\"-o$HOME/.bashrc\"; curl \"$o\" https://example.com/a",
			"o=--output-document=$HOME/.bashrc; wget \"$o\" https://example.com/a",
			"sh -c \"curl -o \\`echo ~/.bashrc\\` https://example.com/a\"", "'curl' -o $(echo ~/.bashrc) https://example.com/a"} {
			c.blocked(cmd, "coder", "")
		}
		// an unresolved variable that could name a protected file itself
		for _, p := range []string{"~/$f", "$HOME/$f.txt", pw + "/$f", pw + "//$f", pw + "/x/../$f", "~/.config/$f", "~/.config/git/$f",
			"~/.config/$f/config", "~/pro$f", "~/$d/a.txt", "~/proj/../$f", "~/proj/$d/../../$f", "~/proj/$d/.bashrc", "~/proj/.git/$f",
			"~/.conf*/$f", "~/{proj,.config}/$f", "~/proj/$d{a,/..}/$f"} {
			for _, role := range persistRoles {
				c.blocked("curl -o "+p+" https://example.com/a", role, "")
				c.blocked("wget -O "+p+" https://example.com/a", role, "")
			}
		}
	})

	for _, cmd := range []string{
		"curl -o out.json https://example.com/a", "curl -fsSLo /tmp/a.tgz https://example.com/a.tgz", "curl -O https://example.com/a.tgz",
		"curl -o ~/notes.txt https://example.com/a", "cd ~/proj && curl -O $URL", "curl -o $OUT https://example.com/a",
		"curl -s https://example.com/.bashrc", "curl -o /tmp/rc https://example.com/.bashrc", "curl -T ~/.bashrc https://example.com/a",
		"curl --output-dir /tmp -O https://example.com/.bashrc", "curl --output-dir ~/proj -O $URL", "wget -P ~/proj $URL",
		"cd ~ && curl --output /tmp/rc https://example.com/.bashrc", "curl -o /dev/null -w '%{http_code}' https://example.com/",
		"wget -O out.html https://example.com/a", "wget -qO- https://example.com/.zlogin", "wget https://example.com/a.tgz",
		"curl -o $HOME/notes.txt https://example.com/a", "curl -fsSLo ${HOME}/notes.txt https://example.com/a", "wget -O $HOME/notes.txt https://example.com/a",
		"curl -o ~/proj/$(date +%F).log https://example.com/a", "curl -o $(mktemp) https://example.com/.bashrc",
		"curl --output-dir $HOME -o notes.txt https://example.com/a", "curl --cookie ~/.bashrc https://example.com/a",
		"cd ~ && curl --output-dir /tmp -o .bashrc https://example.com/a", "cd ~ && wget --post-file .bashrc https://example.com/a",
		"cd ~ && curl -T .bashrc -O https://example.com/a", "cd ~ && wget --spider https://example.com/.bashrc",
		"cd ~ && wget 'https://example.com/a?f=.bashrc'", "curl -K - <<< 'output = /tmp/a'", "curl -w '{{%{http_code}}}' https://example.com/a",
		"cd ~/.config/git && curl -o - https://example.com/a", "cd ~ && wget -nv -np https://example.com/x/.config/git/config",
		"wget --post-data '" + strings.Repeat(`{"a":1,"b":2},`, 40) + "' -O /tmp/a https://example.com/a",
		"curl -o $(mktemp) https://example.com/a; echo $(grep PATH ~/.bashrc)", "curl -o /tmp/a -d $(grep -c PATH ~/.bashrc) https://example.com/a",
		"curl -o \"$(mktemp -d)/a\" https://example.com/$(date +%F)/a.tgz", "cd ~ && curl -O 'https://example.com/{a,b}.tgz'",
		"curl -K - <<'EOF'\nurl = https://example.com/a\nuser-agent = \"\"\noutput = /tmp/a\nEOF", "curl -w @- https://example.com/a <<< '%{http_code}'",
		"cd ~ && wget -i - <<< https://example.com/a.tgz", "opts=\"-fsSL -o /tmp/a\"; curl $opts https://example.com/.bashrc",
		"note='see -o ~/.bashrc'; curl -d \"$note\" https://example.com/a", "cd ~ && grep wget ~/.bashrc", "cd ~ && xargs grep wget ~/.bashrc",
		"curl -K - <<'EOF'\n: note\n= x\noutput = /tmp/a\nEOF",
		"wget -P /tmp https://example.com/.zlogin", "wget -O ~/notes.txt https://example.com/a", "cd ~ && wget -O /tmp/rc https://example.com/.bashrc",
		"cat ~/.zlogin", "cp ~/.bash_login /tmp/copy", "echo x > ~/.zlogin.sample", "echo x > .zlogout", "git -C ~ config --get user.name"} {
		c.allowed(cmd, "coder", t.TempDir())
	}
	// an unresolved variable below an ordinary folder of the home, such as a worktree
	wt := pw + "/factory/worktrees/G-1-T-1"
	for _, p := range []string{wt + "/$f.json", wt + "/data/${f}.json", wt + "/$d/a.json", "~/proj/$f", "~/proj/a-$f.txt", "$HOME/proj/$f"} {
		for _, role := range persistRoles {
			for _, cmd := range []string{"curl -o " + p + " https://example.com/a", "wget -O " + p + " https://example.com/a",
				"for f in a b; do curl -fsSo \"" + p + "\" https://example.com/$f; done",
				"for f in a b; do wget -qO \"" + p + "\" https://example.com/$f; done"} {
				c.allowed(cmd, role, t.TempDir())
			}
		}
	}
	for _, p := range []string{filepath.Join(t.TempDir(), ".zlogin"), "/tmp/.bash_login", "~/.zlogin.sample", "~/notes.txt"} {
		if code, msg := editCall("Write", "file_path", p, "/tmp"); code != 0 {
			t.Errorf("Write %s: exit %d %q, want 0", p, code, msg)
		}
	}
}

// TestDownloadExpansionBounded (T-2527): the work of the download check has a limit. A URL that stands for too many
// file names is refused, and the script text is scanned once for all its downloads.
func TestDownloadExpansionBounded(t *testing.T) {
	c := persistFix(t)
	group := func(n int, last string) string { return "{" + strings.Repeat("a,", n-1) + last + "}" }

	t.Run("size", func(t *testing.T) {
		for _, tc := range []struct {
			url string
			n   int
			ok  bool
		}{
			{"https://h/a", 1, true}, {"https://h/{a}", 1, true}, {"https://h/{a,b}/{c,d}", 4, true},
			{"https://h/" + group(curlGlobMax, "b"), curlGlobMax, true}, {"https://h/" + group(32, "b") + group(32, "b"), curlGlobMax, true},
			{"https://h/" + group(curlGlobMax+1, "b"), curlGlobMax, false}, {"https://h/" + group(1000, "b") + group(1000, "b"), curlGlobMax, false},
			{"https://h/" + strings.Repeat("{a,b}", 40), curlGlobMax, false},
		} {
			out, ok := curlGlob(tc.url)
			if len(out) != tc.n || ok != tc.ok {
				t.Errorf("curlGlob(%.40q): %d entries, %v, want %d, %v", tc.url, len(out), ok, tc.n, tc.ok)
			}
		}
		if out, _ := curlGlob("h/{a}x{b,c}-{d}{e,f}/y"); strings.Join(out, " ") != "h/axb-de/y h/axb-df/y h/axc-de/y h/axc-df/y" {
			t.Errorf("curlGlob: %q", out)
		}
		// the whole list of the last group would be 1000 * 1000 entries
		u := "https://h/" + group(1000, "b") + group(1000, "b")
		if n := testing.AllocsPerRun(1, func() { curlGlob(u) }); n > 4*curlGlobMax {
			t.Errorf("curlGlob made %v allocations for a limit of %d", n, curlGlobMax)
		}
	})

	t.Run("oversized", func(t *testing.T) {
		c := chk{t}
		big := group(curlGlobMax+1, "b")
		for _, cmd := range []string{"curl -O 'https://h/" + big + "'", "curl -O 'https://h/x/" + group(40, "b") + group(40, "b") + ".tgz'",
			"curl --output-dir /tmp -O 'https://h/" + big + "'", "curl -O 'https://h/" + big + "/..'", "curl -O 'https://h/" + big + "/x/..'",
			"curl -O 'https://h/" + big + "/%2e'", "curl -O 'https://h/" + big + "/x/%2E.'", "curl -O 'https://h/" + big + "//..'",
			"curl -O 'https://h/" + group(curlGlobMax+1, ".bashrc?") + "/a'", "curl -O 'https://" + group(curlGlobMax+1, "h/.bashrc") + "'",
			"curl -O https://h/a -O 'https://h/" + big + "'", "curl -o /tmp/a https://h/a -O 'https://h/" + big + "'",
			"curl --remote-name-all https://h/a 'https://h/" + big + "'", "curl -o /tmp/a https://h/a --next -O 'https://h/" + big + "'",
			"curl -g -O https://h/a --next -O 'https://h/" + big + "'", "curl -K /tmp/x -o /tmp/a 'https://h/" + big + "' -O https://h/a",
			"curl -o /tmp/a 'https://h/" + big + "' -O 'https://h/" + big + "'", "curl -O --url 'https://h/" + big + "'",
			"curl -o /tmp/{a,b} -O 'https://h/" + big + "'", "curl -o ''/tmp/{a,b}'' -O 'https://h/" + big + "'", "curl -o /tmp/a -O https://h/" + big,
			"curl -o /tmp/a* -O 'https://h/" + big + "'", "curl -H \"$@\" -o /tmp/a 'https://h/" + big + "' -O https://h/a",
			"curl --out-null -O https://h/a 'https://h/" + big + "'", "curl -g --no-globoff -O 'https://h/" + big + "'",
			"curl $X -o /tmp/a 'https://h/" + big + "' -O https://h/a",
			"curl -o /tmp/$(date +%F) https://h/a -O 'https://h/" + big + "'", "curl -o /tmp/$(date +%F) -O 'https://h/" + big + "'",
			"sh -c \"curl -O 'https://h/" + big + "'\"", "curl -J -O 'https://h/" + big + "'", "curl --remote 'https://h/" + big + "'",
			"curl -O 'https://h/" + big + "/x/%2[e-e]%2[e-e]'", "curl -O 'https://h/" + big + "/x/$Y'", "curl -O 'https://h/" + big + "/{x\\}/y?,b}'",
			"curl -O 'https://h/" + big + "/x\\.zshrc'",
			// an output option may be for another URL than the words tell, so one URL with its own name is enough
			"curl -o /tmp/a 'https://h/" + big + "' -O https://h/a", "curl -O https://h/a 'https://h/" + big + "'",
			"curl -o /tmp/a 'https://h/" + big + "' --next -O https://h/a", "curl -g -O 'https://h/" + big + "'",
			"curl --heade 'X: y' -O 'https://h/" + big + "'", "curl --{remote-name,silent} -o /tmp/a 'https://h/" + big + "' -O https://h/a",
			"eval \"curl -o\" '/tmp/{a,b}' \"-O 'https://h/" + big + "'\""} {
			c.blocked(cmd, "coder", "/tmp")
		}
		err := Check("curl -O 'https://h/"+big+"'", "/tmp", "coder", false)
		if err == nil || !strings.Contains(err.Error(), "more than 1024 file names") {
			t.Errorf("the reason does not name the limit: %v", err)
		}
		// the groups have no part in the name, and the name is still checked
		for _, u := range []string{"https://h/" + big + "/{name}", "https://h/" + big + "/x/../{name}?q=1", "https://h/{name}?q=" + big,
			"https://h/{name}#" + big, "https://" + big + "/{name}", "https://h/{a,b}/{name}?q=" + big} {
			c.allowed("curl -O '"+strings.ReplaceAll(u, "{name}", "a.tgz")+"'", "coder", "/tmp")
			c.allowed("cd ~ && curl -O '"+strings.ReplaceAll(u, "{name}", "a.tgz")+"'", "coder", "/tmp")
			c.blocked("cd ~ && curl -O '"+strings.ReplaceAll(u, "{name}", ".bashrc")+"'", "coder", "/tmp")
		}
		c.blocked("cd ~ && curl -O 'https://h/a.tgz?q="+group(curlGlobMax+1, ".bashrc")+"'", "coder", "/tmp") // as before T-2527
		for _, cmd := range []string{"curl 'https://h/" + big + "'", "curl -o /tmp/a 'https://h/" + big + "'", "curl -O 'https://" + big + "'",
			"curl -H \"X: $TOKEN\" --no-progress-meter -o '/tmp/{a}' 'https://h/" + big + "'", "curl -g -o /tmp/a 'https://h/" + big + "'",
			"curl -J -o /tmp/a 'https://h/" + big + "'", "curl -O 'https://h/" + big + "/a-[1-3].tgz'",
			"echo 'curl -O https://h/" + big + " $(x)'; curl -o /tmp/a https://h/a"} {
			c.allowed(cmd, "coder", "/tmp")
		}
	})

	t.Run("largest allowed", func(t *testing.T) {
		c := chk{t}
		c.allowed("cd ~ && curl -O 'https://h/"+group(curlGlobMax, "b")+"'", "coder", "/tmp")
		c.blocked("cd ~ && curl -O 'https://h/"+group(curlGlobMax, ".bashrc")+"'", "coder", "/tmp")
	})

	t.Run("scans", func(t *testing.T) {
		a, err := NewAnalyzer("/tmp", "coder", false)
		if err != nil {
			t.Fatal(err)
		}
		run := func(text string, scans int, blocked bool) {
			t.Helper()
			before := a.downloadScanCount
			if err := a.Script(text); (err != nil) != blocked {
				t.Errorf("%.60q: %v, want blocked %v", text, err, blocked)
			}
			if got := a.downloadScanCount - before; got != scans {
				t.Errorf("%.60q: %d scans, want %d", text, got, scans)
			}
		}
		curls := strings.Repeat("curl -o /tmp/a-$(date +%F) https://h/a\n", 100)
		wgets := strings.Repeat("wget -O /tmp/a https://h/a\n", 100)
		run(curls, 1, false)
		run(curls+wgets, 2, false) // one for each tool
		run(wgets+"sh -c 'curl -o /tmp/a https://h/a; curl -o /tmp/b https://h/b'\n", 2, false)
		// the result of the text before is not used for this one, nor the other way round
		run(curls+"curl -o $(echo ~/.bashrc) https://h/a\n", 1, true)
		run(curls, 1, false)
		run(wgets+"wget -O $(echo ~/.bashrc) https://h/a\n", 1, true)
		run(curls+"curl -o ~/.bashrc https://h/a\n", 1, true)
		run(wgets+"wget -O ~/.bashrc https://h/a\n"+wgets, 1, true)
		// the names of the commands with a substitution are judged once for the text, not once per download command
		before := a.downloadRawCount
		run(curls, 1, false)
		if got := a.downloadRawCount - before; got != 1 {
			t.Errorf("names of one text judged %d times, want 1", got)
		}
		// also when a variable the commands do not name changes between them
		var b strings.Builder
		for i := 0; i < 100; i++ {
			b.WriteString("curl -o /tmp/a-$(date +%F) https://h/a\nV" + strconv.Itoa(i) + "=1\n")
		}
		before = a.downloadRawCount
		run(b.String(), 1, false)
		if got := a.downloadRawCount - before; got != 1 {
			t.Errorf("names of one text with assignments judged %d times, want 1", got)
		}
	})

	for _, cmd := range []string{"curl -fsSLo /tmp/a.tgz https://example.com/a.tgz", "curl -O 'https://example.com/{a,b}.tgz'",
		"wget -P /tmp https://example.com/a.tgz", "curl -o /tmp/$(date +%F).log https://example.com/a"} {
		c.allowed(cmd, "coder", "/tmp")
	}
}

// TestDownloadExpansionPerCommand (T-2536): the expansion limit counts bytes as well as names, once for the whole
// command across its URLs and names, also for a URL with a variable or a substitution, which skips curlGlob.
func TestDownloadExpansionPerCommand(t *testing.T) {
	persistFix(t)
	group := func(n int, last string) string { return "{" + strings.Repeat("a,", n-1) + last + "}" }
	pairs := func(n int) string { return strings.Repeat("{a,b}", n) }

	t.Run("bytes", func(t *testing.T) {
		long := strings.Repeat("x", expandBytes/2)
		if _, ok := curlGlob("https://h/{a,b}/" + long); ok {
			t.Error("curlGlob: two names of half the byte limit each fit")
		}
		if out, ok := curlGlob("https://h/{a}/" + long); !ok || len(out) != 1 {
			t.Errorf("curlGlob: one long name: %d, %v", len(out), ok)
		}
		b := newExpandBudget()
		if _, ok := braceExpandIn("/tmp/{a,b}/"+long, &b); ok {
			t.Error("braceExpandIn: two names of half the byte limit each fit")
		}
		b = newExpandBudget()
		if out, ok := braceExpandIn("/tmp/"+pairs(10), &b); !ok || len(out) != curlGlobMax || b.n != 0 {
			t.Errorf("braceExpandIn: %d names, %v, %d left", len(out), ok, b.n)
		}
		b = newExpandBudget()
		if _, ok := braceExpandIn("/tmp/"+pairs(11), &b); ok {
			t.Error("braceExpandIn: 2048 names fit")
		}
		if !persistPath("/tmp/"+pairs(40), false, true) {
			t.Error("persistPath: an oversized expansion is not refused")
		}
		// 600 names of 2 KiB each: within the name limit, over the byte limit
		wide := "https://h/" + strings.Repeat("x", 2048) + group(600, "b")
		if _, ok := curlGlob(wide); ok {
			t.Error("curlGlob: 600 names of 2 KiB fit")
		}
		chk{t}.blocked("curl -O '"+wide+"'", "coder", "/tmp")
		chk{t}.allowed("curl -O 'https://h/"+strings.Repeat("x", 512)+group(600, "b")+"'", "coder", "/tmp")
	})

	t.Run("cwd and retro", func(t *testing.T) {
		c := chk{t}
		c.allowed("cd /tmp/x && curl -O 'https://h/"+group(1000, "b")+"'", "coder", "/tmp")
		c.blocked("curl -O 'https://h/$(echo "+pairs(30)+")'", retroRole, "/tmp")
		if err := Check(`curl -o "$(printf %s /tmp/`+pairs(12)+`)" https://h/x`, "/tmp", retroRole, false); err == nil {
			t.Errorf("retro: an oversized substitution name is not refused by the limit: %v", err)
		}
		c.allowed(`curl -o "$(printf %s /tmp/`+pairs(2)+`)" https://h/x`, retroRole, "/tmp")
	})

	t.Run("directories", func(t *testing.T) {
		c := chk{t}
		g400 := "-O 'https://h/" + group(400, "b") + "'"
		c.allowed("curl --output-dir /tmp/d --output-dir /tmp/e "+g400, "coder", "/tmp")
		c.blocked("curl --output-dir /tmp/d --output-dir /tmp/e --output-dir /tmp/f "+g400, "coder", "/tmp")
		c.allowed("curl --output-dir '/tmp/"+strings.Repeat("x", 1<<16)+"' -O 'https://h/{a,b}'", "coder", "/tmp")
		c.blocked("curl --output-dir '/tmp/"+strings.Repeat("x", 600<<10)+"' -O 'https://h/{a,b}'", "coder", "/tmp")
		// the name joined after each directory counts too
		long := "/" + strings.Repeat("x", 300<<10)
		c.allowed("curl --output-dir /tmp/d -o '"+long+"' https://h/a", "coder", "/tmp")
		c.blocked("curl --output-dir /tmp/d --output-dir /tmp/e --output-dir /tmp/f --output-dir /tmp/g -o '"+long+"' https://h/a", "coder", "/tmp")
		// over the budget the joins are not built, and the scan of text with a substitution refuses
		raw, v := (&Analyzer{Role: "coder"}).downloadTargets("curl", []string{"--output-dir", "a", "--output-dir", "b", "--output-dir", "c", "-O", "https://h/" + group(400, "b")}, stdinChannel{})
		if v != downloadTooManyJoins || raw != nil {
			t.Errorf("over the budget: %v, %d targets", v, len(raw))
		}
		c.blocked("curl -O 'https://h/"+group(400, "b")+"' --output-dir /tmp/a --output-dir /tmp/b --output-dir $(echo ~)/.config/git", "coder", "/tmp")
		c.allowed("curl -O 'https://h/"+group(400, "b")+"' --output-dir /tmp/a --output-dir $(echo /tmp/b)", "coder", "/tmp")
	})

	t.Run("per command", func(t *testing.T) {
		c := chk{t}
		g600, g512 := group(600, "b"), group(curlGlobMax/2, "b")
		c.allowed("curl -O 'https://h/"+g600+"'", "coder", "/tmp")
		c.blocked("curl -O 'https://h/"+g600+"' -O 'https://h/"+g600+"'", "coder", "/tmp")
		c.blocked("curl --remote-name-all 'https://h/"+g600+"' 'https://h/x/"+g600+"'", "coder", "/tmp")
		c.blocked("curl -O 'https://h/"+g600+"' -O 'https://h/${U}/"+g600+"'", "coder", "/tmp")
		c.blocked("curl -O 'https://h/${U}/"+g600+"' -O 'https://h/${V}/"+g600+"'", "coder", "/tmp")
		c.blocked("wget 'https://h/"+g600+"' 'https://h/x/"+g600+"'", "coder", "/tmp")
		c.allowed("cd ~ && curl -O 'https://h/"+g512+"' -O 'https://h/x/"+g512+"'", "coder", "/tmp")
		c.blocked("cd ~ && curl -O 'https://h/"+g512+"' -O 'https://h/x/"+group(curlGlobMax/2, ".bashrc")+"'", "coder", "/tmp")
		err := Check("curl -O 'https://h/"+g600+"' -O 'https://h/"+g600+"'", "/tmp", "coder", false)
		if err == nil || !strings.Contains(err.Error(), "more than 1024 file names") || !strings.Contains(err.Error(), "in one command") {
			t.Errorf("the reason does not name the limit: %v", err)
		}
	})

	t.Run("variable URL", func(t *testing.T) {
		c := chk{t}
		for _, cmd := range []string{"curl -O 'https://h/${UNSET}/" + pairs(40) + "'", "curl -O 'https://h/$(x)/" + pairs(40) + "'",
			"curl -O \"https://h/$X/" + pairs(40) + "\"", "curl -O 'https://h/${UNSET}/" + group(curlGlobMax+1, "b") + "'",
			"wget 'https://h/" + pairs(40) + "'"} {
			c.blocked(cmd, "coder", "/tmp")
		}
		err := Check("curl -O 'https://h/${UNSET}/"+pairs(40)+"'", "/tmp", "coder", false)
		if err == nil || !strings.Contains(err.Error(), "more than 1024 file names") {
			t.Errorf("the reason does not name the limit: %v", err)
		}
		c.allowed("curl -O 'https://h/${UNSET}/{a,b}{c,d}'", "coder", "/tmp")
		c.blocked("cd ~ && curl -O 'https://h/${UNSET}/{.bashrc,b}'", "coder", "/tmp")
	})

	t.Run("round 2 review", func(t *testing.T) {
		c := chk{t}
		// (1) the retro role's path check is bounded, also for groups from a variable
		c.blocked("echo x > '/tmp/"+pairs(30)+"'", retroRole, "/tmp")
		c.blocked("X='"+pairs(30)+"'; echo x > \"/tmp/$X\"", retroRole, "/tmp")
		c.allowed("echo x > '/tmp/"+pairs(3)+"'", retroRole, "/tmp")
		// (2) plain URL names and wget tree paths are paid from the one budget
		var urls []string
		for i := 0; i < curlGlobMax+1; i++ {
			urls = append(urls, "https://h/f"+strconv.Itoa(i))
		}
		c.blocked("curl --remote-name-all "+strings.Join(urls, " "), "coder", "/tmp")
		c.allowed("curl --remote-name-all "+strings.Join(urls[:100], " "), "coder", "/tmp")
		c.blocked("wget -r 'https://h/"+strings.Repeat("a/", 20000)+"f'", "coder", "/tmp")
		c.allowed("wget -r 'https://h/"+strings.Repeat("a/", 20)+"f'", "coder", "/tmp")
		c.blocked("wget -r 'https://h/"+strings.Repeat("a/", 20000)+"{x,y}'", "coder", "/tmp")
		var subst []string
		for i := 0; i < curlGlobMax+1; i++ {
			subst = append(subst, "https://h/x/$(f)")
		}
		c.blocked("curl --remote-name-all "+strings.Join(subst, " "), "coder", "/tmp")
		// (4) the size is checked before a group is split, and a failed expansion is paid
		b := newExpandBudget()
		if _, ok := braceExpandIn("/tmp/{"+strings.Repeat(",", 1<<20)+"}", &b); ok || b.n != 0 || b.bytes != 0 {
			t.Errorf("braceExpandIn: a group over the limit: %v, %d/%d left", ok, b.n, b.bytes)
		}
		b = newExpandBudget()
		if _, ok := urlFileNames("curl", "https://h/"+group(curlGlobMax+1, "b")+"/a.tgz", false, &b); !ok || b.bytes == expandBytes {
			t.Errorf("urlFileNames: a failed expansion is free: %v, %d", ok, b.bytes)
		}
	})

	t.Run("largest allowed", func(t *testing.T) {
		c := chk{t}
		c.allowed("cd ~ && curl -O 'https://h/${UNSET}/"+group(curlGlobMax, "b")+"'", "coder", "/tmp")
		c.allowed("cd ~ && curl -O 'https://h/${UNSET}/"+pairs(10)+"'", "coder", "/tmp")
		c.blocked("cd ~ && curl -O 'https://h/${UNSET}/"+group(curlGlobMax, ".bashrc")+"'", "coder", "/tmp")
		c.blocked("cd ~ && curl -O 'https://h/${UNSET}/"+group(curlGlobMax+1, "b")+"'", "coder", "/tmp")
	})
}

// TestDownloadReviewOverRefusals (T-2536): three downloads the T-2527 limit refused although every name is fixed, each
// with a neighbour that stays refused.
func TestDownloadReviewOverRefusals(t *testing.T) {
	persistFix(t)
	c := chk{t}
	big := "{" + strings.Repeat("a,", curlGlobMax) + "b}"
	// a parent step after the oversized group, then a fixed name
	c.allowed("cd ~ && curl -O 'https://h/"+big+"/../package.tgz'", "coder", "/tmp")
	c.allowed("cd ~ && curl -O 'https://h/x/"+big+"/y/../../package.tgz'", "coder", "/tmp")
	c.blocked("cd ~ && curl -O 'https://h/"+big+"/../.bashrc'", "coder", "/tmp")
	c.blocked("cd ~ && curl -O 'https://h/"+big+"/a/../..'", "coder", "/tmp")
	// a backslash in the query only
	c.allowed("cd ~ && curl -O 'https://h/a.tgz?q=\\x"+big+"'", "coder", "/tmp")
	c.blocked("cd ~ && curl -O 'https://h/.bashrc?q=\\x"+big+"'", "coder", "/tmp")
	c.blocked("cd ~ && curl -O 'https://h/"+big+"/x\\.zshrc?q=1'", "coder", "/tmp")
	// the home folder as the output directory
	c.allowed("curl --output-dir ~ -O 'https://h/"+big+"/a.tgz'", "coder", "/tmp")
	c.blocked("curl --output-dir ~ -O 'https://h/"+big+"/.bashrc'", "coder", "/tmp")
	c.blocked("curl --output-dir ~ -O 'https://h/a.tgz?q="+big[:len(big)-2]+".bashrc}'", "coder", "/tmp")
}
