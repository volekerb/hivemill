package guard

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"factory/go/internal/shlex"
)

// Section 3 of the port: the git rules (shared-checkout protection, mutating subcommands, git config/persist
// keys, repo-config writes, branch deletion, the coder's push pin, the cleaner exceptions).

// SessionID is worker-guard.py:SESSION_ID, the hook payload's session_id; "" is Python's None. main sets it
// before Check, as Python's main does.
var SessionID string

// SharedAdvice is worker-guard.py:SHARED_ADVICE.
const sharedAdvice = "workers never change the shared checkout ~/factory (branch main); work in your own worktree " +
	"(your cwd under ~/factory/worktrees/)"

// GitBlock is worker-guard.py:GitBlock, a Block (same stderr text, swallowed in the same places).
type GitBlock struct{ Msg string }

func (b *GitBlock) Error() string { return b.Msg }

// Unwrap lets errors.As(&Block) see a GitBlock, as isinstance(e, Block) does.
func (b *GitBlock) Unwrap() error { return &Block{Msg: b.Msg} }

func gitBlockf(msg string) error { return &GitBlock{Msg: msg} }

// factoryBranch is worker-guard.py:FACTORY_BRANCH.match(s): ^factory/[A-Za-z0-9._/-]+$ ($ also matches before
// one trailing newline).
func factoryBranch(s string) bool {
	s = trimOneNL(s)
	if !strings.HasPrefix(s, "factory/") || len(s) == len("factory/") {
		return false
	}
	for i := len("factory/"); i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '/' || c == '-') {
			return false
		}
	}
	return true
}

// trimOneNL drops one trailing "\n": the part of a Python `$` that the end of the string does not already cover.
func trimOneNL(s string) string { return strings.TrimSuffix(s, "\n") }

func isASCIILetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }

// dashLetters is re.match(r"^-[A-Za-z]*[<chars>][A-Za-z]*$", a): a short-option bundle containing one of chars.
func dashLetters(a, chars string) bool {
	a = trimOneNL(a)
	if !strings.HasPrefix(a, "-") {
		return false
	}
	hit := false
	for i := 1; i < len(a); i++ {
		if !isASCIILetter(a[i]) {
			return false
		}
		if strings.IndexByte(chars, a[i]) >= 0 {
			hit = true
		}
	}
	return hit
}

// gitHomes is a port of Analyzer.git_homes: the shared checkout(s). WORKER_GUARD_LIVE_HOME replaces them (tests
// only: the hook's own env, which a worker cannot change from inside a command).
func gitHomes() ([]string, error) {
	if o := os.Getenv("WORKER_GUARD_LIVE_HOME"); o != "" {
		return []string{pyRealpath(o)}, nil
	}
	return liveHomes()
}

// inScratchpad is a port of worker-guard.py:in_scratchpad. WORKER_GUARD_SCRATCH (the hook's own env, tests only)
// names the scratchpad instead.
func inScratchpad(path string) bool {
	if o := os.Getenv("WORKER_GUARD_SCRATCH"); o != "" {
		return Under(path, pyRealpath(o))
	}
	sid := SessionID
	if sid == "" || sid == "." || sid == ".." {
		return false
	}
	for _, r := range sid {
		if !isWord(r) && r != '.' && r != '-' {
			return false
		}
	}
	// Callers canonicalize paths; /tmp may itself be a symlink (as on macOS).
	base := pyRealpath("/tmp") + "/claude-" + strconv.Itoa(os.Getuid()) + "/"
	rest, ok := strings.CutPrefix(path, base)
	parts := strings.Split(rest, "/")
	return ok && len(parts) >= 3 && parts[1] == sid && parts[2] == "scratchpad" &&
		parts[0] != "" && parts[0] != "." && parts[0] != ".."
}

// dynamicDir is a port of Analyzer.dynamic_dir.
func dynamicDir(path string) bool { return strings.ContainsAny(path, "$`*?[{") }

// gitCd is a port of Analyzer.git_cd: track the directory for the shared-checkout git rule.
func (a *Analyzer) gitCd(name string, rest []string) {
	if name == "popd" {
		a.gdyn = true
		return
	}
	var args []string
	for _, x := range rest {
		if !strings.HasPrefix(x, "-") || x == "-" {
			args = append(args, x)
		}
	}
	if len(args) == 0 {
		a.gcwd, a.gdyn = expandUser("~"), false
		return
	}
	a.gcwd, a.gdyn = gitJoin(a.gcwd, a.gdyn, args[0])
}

// gitJoin is a port of Analyzer.git_join.
func gitJoin(cwd string, dyn bool, path string) (string, bool) {
	if path == "-" || dynamicDir(path) {
		return cwd, true
	}
	return pyJoin(cwd, expandUser(path)), false
}

// gitTopShared is a port of Analyzer.git_top_shared: walk up from realpath(path) to the first ancestor holding
// .git: a FILE is a linked worktree (not shared), a DIRECTORY is a main checkout (shared when it is the live
// home). No git is run.
func gitTopShared(path string) (bool, error) {
	homes, err := gitHomes()
	if err != nil {
		return false, err
	}
	p := pyRealpath(path)
	for {
		g := pyJoin(p, ".git")
		if fi, err := os.Stat(g); err == nil {
			if fi.IsDir() {
				for _, h := range homes {
					if p == h {
						return true, nil
					}
				}
				return false, nil
			}
			if fi.Mode().IsRegular() {
				return false, nil
			}
		}
		parent := pyDirname(p)
		if parent == p {
			return false, nil
		}
		p = parent
	}
}

// pyDirname is os.path.dirname for a normalised absolute path.
func pyDirname(p string) string {
	i := strings.LastIndexByte(p, '/') + 1
	head := p[:i]
	if head != "" && strings.Trim(head, "/") != "" {
		head = strings.TrimRight(head, "/")
	}
	return head
}

// gitIsShared is a port of Analyzer.git_is_shared.
func gitIsShared(cwd string, dyn bool, gitDir, workTree string) (bool, error) {
	if (gitDir != "" && dynamicDir(gitDir)) || (workTree != "" && dynamicDir(workTree)) {
		return true, nil
	}
	if gitDir != "" {
		gd := pyRealpath(pyJoin(cwd, expandUser(gitDir)))
		homes, err := gitHomes()
		if err != nil {
			return false, err
		}
		for _, h := range homes {
			top := pyJoin(h, ".git")
			if Under(gd, top) && !Under(gd, pyJoin(top, "worktrees")) {
				return true, nil
			}
		}
	}
	if workTree != "" {
		return gitTopShared(pyJoin(cwd, expandUser(workTree)))
	}
	if dyn {
		return true, nil
	}
	return gitTopShared(cwd)
}

// hasGitEnvAssign is re.search(r"\bGIT_\w*=", text).
func hasGitEnvAssign(text string) bool {
	for i := 0; i+4 <= len(text); i++ {
		if text[i:i+4] != "GIT_" || wordBefore(text, i) {
			continue
		}
		j := i + 4
		for j < len(text) {
			r, n := utf8.DecodeRuneInString(text[j:])
			if !isWord(r) {
				break
			}
			j += n
		}
		if j < len(text) && text[j] == '=' {
			return true
		}
	}
	return false
}

// hasCfgEnvAssign is worker-guard.py:CFG_ENV_ASSIGN.search(text): (?<![\w])(?:GIT_CONFIG\w*|HOME|XDG_CONFIG_HOME)=
func hasCfgEnvAssign(text string) bool {
	for i := 0; i < len(text); i++ {
		if wordBefore(text, i) {
			continue
		}
		s := text[i:]
		switch {
		case strings.HasPrefix(s, "HOME="), strings.HasPrefix(s, "XDG_CONFIG_HOME="):
			return true
		case strings.HasPrefix(s, "GIT_CONFIG"):
			j := len("GIT_CONFIG")
			for j < len(s) {
				r, n := utf8.DecodeRuneInString(s[j:])
				if !isWord(r) {
					break
				}
				j += n
			}
			if j < len(s) && s[j] == '=' {
				return true
			}
		}
	}
	return false
}

// gitShared is a port of Analyzer.git_shared: a worker runs no mutating git where the effective directory belongs
// to the shared main checkout. Unknown subcommands count as mutating.
func (a *Analyzer) gitShared(words, assigns []string) error {
	rest := words[1:]
	cwd, dyn := a.gcwd, a.gdyn
	gitDir, workTree := "", ""
	for _, x := range assigns {
		if strings.HasPrefix(x, "GIT_DIR=") {
			gitDir = x[len("GIT_DIR="):]
		} else if strings.HasPrefix(x, "GIT_WORK_TREE=") {
			workTree = x[len("GIT_WORK_TREE="):]
		}
	}
	cfg := hasGitEnvAssign(a.text)
	for _, x := range assigns {
		if strings.HasPrefix(x[:strings.IndexByte(x+"=", '=')], "GIT_") {
			cfg = true
		}
	}
	i := 0
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		o := rest[i]
		cfg = cfg || o == "-c" || o == "--config-env" || strings.HasPrefix(o, "-c") ||
			strings.HasPrefix(o, "--config-env=") || strings.HasPrefix(o, "--exec-path")
		if in(GitValueOpts, o) && i+1 < len(rest) {
			switch o {
			case "-C":
				cwd, dyn = gitJoin(cwd, dyn, rest[i+1])
			case "--git-dir":
				gitDir = rest[i+1]
			case "--work-tree":
				workTree = rest[i+1]
			}
			i += 2
			continue
		}
		if strings.HasPrefix(o, "--git-dir=") {
			gitDir = o[len("--git-dir="):]
		} else if strings.HasPrefix(o, "--work-tree=") {
			workTree = o[len("--work-tree="):]
		}
		i++
	}
	if i >= len(rest) {
		return nil
	}
	sub, args := rest[i], rest[i+1:]
	if !a.HQ && (sub == "archive" || sub == "init") && gitAnyCwdSharedTargets(sub, args, cwd, dyn) {
		shown := strings.Join(append([]string{"git", sub}, args...), " ")
		if r := []rune(shown); len(r) > 80 {
			shown = string(r[:80])
		}
		return gitBlockf("`" + shown + "`: " + sharedAdvice)
	}
	if !gitMutates(sub, args) {
		return nil
	}
	shared, err := gitIsShared(cwd, dyn, gitDir, workTree)
	if err != nil {
		return err
	}
	if !shared {
		return nil
	}
	if sub == "init" && !(cfg || gitDir != "" || workTree != "") && gitOutsideShared(args, cwd, dyn) {
		return nil // M5368: init of a scratch dir
	}
	if a.Role == "cleaner" && gitCleanerOK(sub, args) {
		return nil
	}
	shown := strings.Join(append([]string{"git", sub}, args...), " ")
	if r := []rune(shown); len(r) > 80 {
		shown = string(r[:80])
	}
	return gitBlockf("`" + shown + "`: " + sharedAdvice)
}

// gitInitPaths is a port of Analyzer.git_init_paths.
func gitInitPaths(args []string, dyn bool) []string {
	if dyn {
		return nil
	}
	var out []string
	k := 0
	for k < len(args) {
		x := args[k]
		k++
		if x == "--" {
			out = append(out, args[k:]...)
			break
		}
		name, eq := x, false
		if j := strings.IndexByte(x, '='); j >= 0 {
			name, eq = x[:j], true
		}
		switch {
		case x == "-q" || x == "--quiet" || x == "--bare":
		case name == "-b" || name == "--initial-branch":
			if !eq {
				if k >= len(args) {
					return nil
				}
				k++
			}
		case strings.HasPrefix(x, "-") && x != "-":
			return nil // --separate-git-dir, --template, an unknown option
		default:
			out = append(out, x)
		}
	}
	for len(out) > 0 && (out[len(out)-1] == "+" || out[len(out)-1] == ";" || out[len(out)-1] == `\;`) {
		out = out[:len(out)-1]
	}
	if len(out) > 1 {
		return nil
	}
	if len(out) == 0 {
		return []string{"."}
	}
	return out
}

// gitPathWritesShared is a port of Analyzer.git_path_writes_shared.
func gitPathWritesShared(target, cwd string, dyn bool) (bool, error) {
	if dyn && !strings.HasPrefix(target, "/") {
		return true, nil
	}
	if target == "{}" || target == "{:}" { // find -exec placeholder, not a shell brace expansion
		return false, nil
	}
	if target == "" || dynamicDir(target) || tildeUnres(target, true) {
		return true, nil
	}
	resolved := tildeExpand(target, cwd, true)
	path := resolved
	if !strings.HasPrefix(path, "/") {
		path = pyRealpath(pyJoin(cwd, resolved))
	} else {
		path = pyRealpath(path)
	}
	if inScratchpad(path) {
		return false, nil
	}
	return gitTopShared(path)
}

// gitAnyCwdSharedTargets is a port of Analyzer.git_any_cwd_shared_targets (T-0330).
func gitAnyCwdSharedTargets(sub string, args []string, cwd string, dyn bool) bool {
	switch sub {
	case "archive":
		outs := optValues(args, "o", "--output")
		if len(outs) == 0 {
			return false
		}
		for _, t := range outs {
			hit, err := gitPathWritesShared(t, cwd, dyn)
			if err != nil || hit {
				return true
			}
		}
		return false
	case "init":
		paths := gitInitPaths(args, dyn)
		if paths == nil {
			return true
		}
		for _, p := range paths {
			hit, err := gitPathWritesShared(p, cwd, dyn)
			if err != nil || hit {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// gitOutsideShared is a port of Analyzer.git_outside_shared: `git init` is allowed in a shared checkout's cwd
// only for exactly one literal directory inside the worker's own scratchpad. An option or path not understood is
// unsafe.
func gitOutsideShared(args []string, cwd string, dyn bool) bool {
	paths := gitInitPaths(args, dyn)
	if paths == nil || len(paths) != 1 || paths[0] == "." {
		return false
	}
	target := paths[0]
	path := target
	if !strings.HasPrefix(path, "/") {
		path = pyJoin(cwd, target)
	}
	return inScratchpad(pyRealpath(path)) // M5368: only the worker's own scratchpad
}

// branchMutates is a port of Analyzer.branch_mutates.
func branchMutates(args []string) bool {
	listing, positional := false, false
	k := 0
	for k < len(args) {
		x := args[k]
		k++
		switch {
		case strings.HasPrefix(x, "--"):
			n := x
			if j := strings.IndexByte(x, '='); j >= 0 {
				n = x[:j]
			}
			switch {
			case in(BranchListLong, n):
				listing = true
			case in(BranchValueLong, n):
				listing = true
				if !strings.Contains(x, "=") {
					k++
				}
			case !in(BranchPlainLong, n):
				return true
			}
		case strings.HasPrefix(x, "-") && len(x) > 1:
			for _, r := range x[1:] {
				if !strings.ContainsRune("larviq", r) {
					return true
				}
				if strings.ContainsRune("lar", r) {
					listing = true
				}
			}
		default:
			positional = true
		}
	}
	return positional && !listing
}

// gitMutates is a port of Analyzer.git_mutates.
func gitMutates(sub string, args []string) bool {
	if in(GitReadOnly, sub) || strings.HasPrefix(sub, "-") { // `git --version`, `git --help`
		return false
	}
	first, has := "", len(args) > 0
	if has {
		first = args[0]
	}
	switch sub {
	case "branch":
		return branchMutates(args)
	case "worktree":
		return has && first != "list"
	case "config":
		return configMutates(args)
	case "remote":
		return has && first != "-v" && first != "--verbose" && first != "show" && first != "get-url"
	case "notes":
		return has && first != "list" && first != "show"
	}
	return true
}

// gitCleanerOK is a port of Analyzer.git_cleaner_ok: the cleaner's hand-removal of stray worktrees:
// worktree remove (no --force), worktree prune, branch -d.
func gitCleanerOK(sub string, args []string) bool {
	first := ""
	if len(args) > 0 {
		first = args[0]
	}
	if sub == "worktree" && first == "remove" {
		for _, x := range args[1:] {
			if x == "--force" || shortFlagHas(x, 'f') {
				return false
			}
		}
		return true
	}
	if sub == "worktree" && first == "prune" {
		return true
	}
	if sub == "branch" {
		if first != "-d" || len(args) < 2 {
			return false
		}
		for _, x := range args[1:] {
			if strings.HasPrefix(x, "-") {
				return false
			}
		}
		return true
	}
	return false
}

// shortFlagHas is re.match(r"^-[A-Za-z]*<c>", a): c within the leading run of ASCII letters after one dash.
func shortFlagHas(a string, c byte) bool {
	if !strings.HasPrefix(a, "-") {
		return false
	}
	for i := 1; i < len(a) && isASCIILetter(a[i]); i++ {
		if a[i] == c {
			return true
		}
	}
	return false
}

// gitDelete is a port of Analyzer.git_delete: branch deletion (T-0057). Every worker role is refused; the cleaner
// may delete only factory/* branches (local `git branch -d/-D/--delete`, remote `git push <remote> --delete|-d|:<ref>`);
// its other pushes are refused.
func (a *Analyzer) gitDelete(rest []string) error {
	i := 0
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		switch rest[i] {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path":
			i += 2
		default:
			i++
		}
	}
	if i >= len(rest) || (rest[i] != "branch" && rest[i] != "push") {
		return nil
	}
	sub, args := rest[i], rest[i+1:]
	var targets []string
	if sub == "branch" {
		found := false
		for _, x := range args {
			if dashLetters(x, "dD") || x == "--delete" {
				found = true
			}
		}
		if !found {
			return nil
		}
		for _, x := range args {
			if !strings.HasPrefix(x, "-") {
				targets = append(targets, x)
			}
		}
	} else {
		var pos []string
		for k := 0; k < len(args); {
			x := args[k]
			switch x {
			case "-o", "--push-option", "--repo", "--receive-pack", "--exec":
				k += 2
				continue
			}
			if !strings.HasPrefix(x, "-") {
				pos = append(pos, x)
			}
			k++
		}
		flag := false
		for _, x := range args {
			if dashLetters(x, "d") || x == "--delete" {
				flag = true
			}
		}
		colon := false
		var tail []string
		if len(pos) > 1 {
			tail = pos[1:]
		}
		for _, x := range tail {
			if strings.HasPrefix(x, ":") || strings.HasPrefix(x, "+:") {
				colon = true
			}
		}
		if !flag && !colon {
			if a.Role == "cleaner" {
				return blockf("the cleaner may only delete factory/* branches (git push is refused)")
			}
			return nil
		}
		targets = tail
		if !flag {
			for _, x := range targets {
				if !strings.HasPrefix(x, ":") && !strings.HasPrefix(x, "+:") {
					return blockf("git push mixing deletes and pushes")
				}
			}
			for k, x := range targets {
				targets[k] = strings.TrimLeft(x, "+:")
			}
		}
	}
	if a.Role == "cleaner" && len(targets) > 0 {
		ok := true
		for _, t := range targets {
			if !factoryBranch(t) || strings.Contains(t, "..") {
				ok = false
			}
		}
		if ok {
			return nil
		}
	}
	return blockf("branch deletion is refused (the cleaner may delete only factory/<x> branches, every target " +
		"must match; other roles never)")
}

// gitPersist is a port of Analyzer.git_persist (T-0334): `git config --global|--system|-f <protected file>` writes,
// also behind `git -c ... config` and an alias. Read-only forms (`--global --get`, `--global --list`) and repo-local
// writes stay allowed (repo-local ones only inside the scratchpad, T-0226: repoCfgRefuse).
func (a *Analyzer) gitPersist(rest []string, depth int) error {
	type aliasDef struct{ name, body string }
	var aliases []aliasDef
	var persistOpts []string
	i := 0
	cwd, cwdOK := a.ccwd, a.ccwdKnown
	var gitDir, workTree *string
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		o := rest[i]
		rawTok := o
		val, hasVal := "", false
		if in(GitValueOpts, o) && i+1 < len(rest) {
			val, hasVal, i = rest[i+1], true, i+2
		} else {
			if strings.HasPrefix(o, "-c") && !strings.HasPrefix(o, "--") && len(o) > 2 {
				val, hasVal, o = o[2:], true, "-c"
			} else if strings.HasPrefix(o, "--git-dir=") || strings.HasPrefix(o, "--work-tree=") {
				j := strings.IndexByte(o, '=')
				o, val, hasVal = o[:j], o[j+1:], true
			}
			i++
		}
		switch {
		case o == "-c" && hasVal && val != "":
			if body, ok := aliasAssign(val); ok {
				name, b := body, ""
				if j := strings.IndexByte(body, '='); j >= 0 {
					name, b = body[:j], body[j+1:]
				}
				aliases = append(aliases, aliasDef{name, b})
			}
		case o == "-C" && hasVal:
			persistOpts = append(persistOpts, "-C", val)
			if cwdOK {
				if dynamicDir(val) {
					cwdOK = false
				} else {
					cwd = pyJoin(cwd, expandUser(val))
				}
			}
		case o == "--git-dir":
			if strings.Contains(rawTok, "=") {
				persistOpts = append(persistOpts, rawTok)
			} else {
				persistOpts = append(persistOpts, "--git-dir")
				if hasVal {
					persistOpts = append(persistOpts, val)
				}
			}
			if hasVal {
				v := val
				gitDir = &v
			} else {
				gitDir = nil
			}
		case o == "--work-tree":
			if strings.Contains(rawTok, "=") {
				persistOpts = append(persistOpts, rawTok)
			} else {
				persistOpts = append(persistOpts, "--work-tree")
				if hasVal {
					persistOpts = append(persistOpts, val)
				}
			}
			if hasVal {
				v := val
				workTree = &v
			} else {
				workTree = nil
			}
		}
	}
	for _, al := range aliases {
		var used []string
		if i < len(rest) && rest[i] == al.name {
			used = rest[i+1:]
		}
		if strings.HasPrefix(al.body, "!") {
			parts := []string{al.body[1:]}
			for _, u := range used {
				parts = append(parts, shlex.Quote(u))
			}
			if err := a.script(strings.Join(parts, " "), depth+1); err != nil {
				return err
			}
			continue
		}
		words, err := shlex.Split(al.body)
		if err != nil {
			return blockf("cannot parse git alias (" + err.Error() + ")")
		}
		if len(words) > 0 && words[0] == "config" {
			next := append(append(append(persistOpts, "config"), words[1:]...), used...)
			if err := a.gitPersist(next, depth); err != nil {
				return err
			}
		} else if len(words) > 0 && words[0] == "remote" {
			next := append(append(append(persistOpts, "remote"), words[1:]...), used...)
			if err := a.gitPersist(next, depth); err != nil {
				return err
			}
		}
	}
	if i < len(rest) && rest[i] == "remote" {
		remoteArgs := rest[i+1:]
		if !gitRemoteRead(remoteArgs) {
			for _, sub := range remoteArgs {
				if in(RemoteWrite, sub) {
					return a.repoCfgRefuse("git remote "+sub, cwd, cwdOK, gitDir, workTree, nil)
				}
			}
		}
		return nil
	}
	if i >= len(rest) || rest[i] != "config" {
		return nil
	}
	var args, files []string
	scope := ""
	restCfg := rest[i+1:]
	stripping, first, action := true, "", false
	for k := 0; k < len(restCfg); {
		a := restCfg[k]
		k++
		name, val, eq := strings.Cut(a, "=")
		if !stripping {
			args = append(args, a)
			continue
		}
		if (in(configParseValueOpts, a) && a != "--file" && a != "-f") || configValueOptAbbrev(a) {
			args = append(args, a)
			if k < len(restCfg) {
				args = append(args, restCfg[k])
				k++
			}
			continue
		}
		if strings.HasPrefix(a, "--") && len(name) >= 4 {
			if strings.HasPrefix("--global", name) || strings.HasPrefix("--system", name) {
				scope = name
				continue
			}
			if strings.HasPrefix("--file", name) && len(name) >= 5 {
				if eq {
					files = append(files, val)
				} else if k < len(restCfg) {
					files = append(files, restCfg[k])
					k++
				}
				continue
			}
		} else if strings.HasPrefix(a, "-f") && !strings.HasPrefix(a, "--") {
			if len(a) > 2 {
				files = append(files, a[2:])
			} else if k < len(restCfg) {
				files = append(files, restCfg[k])
				k++
			}
			continue
		}
		args = append(args, a)
		if in(configActionFlags, a) {
			action = true
		} else if first == "" && (!strings.HasPrefix(a, "-") || a == "-") {
			first = a
			if !action && a != "set" && a != "unset" && a != "edit" && a != "rename-section" && a != "remove-section" &&
				a != "get" && a != "list" {
				stripping = false
			}
		}
	}
	if !configArgsWrite(args) {
		if err := a.configExpansionRefuse(restCfg); err != nil {
			return err
		}
		return nil
	}
	if scope != "" {
		return blockf("`git config " + scope + "` write: " + persistWhy)
	}
	if hasCfgEnvAssign(a.text) { // GIT_CONFIG=<file> acts as --file, HOME= moves --global
		return blockf("a `git config` write in a command that assigns GIT_CONFIG*, HOME or XDG_CONFIG_HOME (it can " +
			"redirect the write to a protected file); set them in a separate command or drop them: " + persistWhy)
	}
	saved, savedOK := a.ccwd, a.ccwdKnown
	a.ccwd, a.ccwdKnown = cwd, cwdOK
	for _, f := range files {
		if a.persistHit(f, false, false) {
			a.ccwd, a.ccwdKnown = saved, savedOK
			return blockf("`git config --file " + f + "` write: " + persistWhy)
		}
	}
	a.ccwd, a.ccwdKnown = saved, savedOK
	if configWorktreeScope(args) && usesLiveCommon(cwd, cwdOK, gitDir, workTree) {
		if a.configTargetsLiveCommonFile(files, cwd, cwdOK, gitDir, workTree) {
			return gitBlockf("`git config --file <common-dir>/config` write: " + repoCfgWhy)
		}
		return nil
	}
	if err := a.repoCfgRefuse("git config", cwd, cwdOK, gitDir, workTree, files); err != nil {
		return err
	}
	return a.configExpansionRefuse(restCfg)
}

// reGitDirEnv is re.search(r"\bGIT_(?:DIR|WORK_TREE|COMMON_DIR|CONFIG\w*)=", text).
func hasGitDirEnv(text string) bool {
	for i := 0; i+4 <= len(text); i++ {
		if text[i:i+4] != "GIT_" || wordBefore(text, i) {
			continue
		}
		rest := text[i+4:]
		for _, lit := range []string{"DIR=", "WORK_TREE=", "COMMON_DIR="} {
			if strings.HasPrefix(rest, lit) {
				return true
			}
		}
		if strings.HasPrefix(rest, "CONFIG") {
			j := len("CONFIG")
			for j < len(rest) && wordAt(rest, j) {
				j += runeLen(rest, j)
			}
			if j < len(rest) && rest[j] == '=' {
				return true
			}
		}
	}
	return false
}

// repoCfgRefuse is a port of Analyzer.repo_cfg_refuse (T-0226): a repo-config write (git config, git remote add/...)
// is allowed only with --file inside the worker's own scratchpad, or when the repository is a clone with its own .git
// inside it. A linked worktree shares the live checkout's config, so it never counts. No key allow-list: no role
// needs a repo-config write. Undecidable: refuse.
func (a *Analyzer) repoCfgRefuse(what, cwd string, cwdOK bool, gitDir, workTree *string, files []string) error {
	why := gitBlockf("`" + what + "` writes repo config: " + repoCfgWhy)
	if len(files) > 0 {
		saved, savedOK := a.ccwd, a.ccwdKnown
		a.ccwd, a.ccwdKnown = cwd, cwdOK
		all := true
		for _, f := range files {
			if !a.cfgInScratch(f) {
				all = false
				break
			}
		}
		a.ccwd, a.ccwdKnown = saved, savedOK
		if all {
			return nil
		}
		return why
	}
	if !cwdOK || hasGitDirEnv(a.text) {
		return why
	}
	if isLiveGitCommon(gitCommonDir(cwd, cwdOK, gitDir, workTree)) {
		return why
	}
	for _, opt := range []*string{gitDir, workTree} {
		if opt != nil && dynamicDir(*opt) {
			return why
		}
	}
	if gitDir != nil {
		gd := pyRealpath(pyJoin(cwd, expandUser(*gitDir)))
		if inScratchpad(gd) && !pathExists(pyJoin(gd, "commondir")) {
			return nil
		}
		return why
	}
	var p string
	if workTree != nil {
		p = pyRealpath(pyJoin(cwd, expandUser(*workTree)))
	} else {
		p = pyRealpath(cwd)
	}
	for {
		g := pyJoin(p, ".git")
		bare := isFile(pyJoin(p, "HEAD")) && isDir(pyJoin(p, "objects"))
		if isDir(g) || (bare && !pathExists(pyJoin(p, "commondir"))) {
			if inScratchpad(p) {
				return nil
			}
			break
		}
		if isFile(g) || pyDirname(p) == p {
			break
		}
		p = pyDirname(p)
	}
	return why
}

// cfgInScratch is a port of Analyzer.cfg_in_scratch.
func (a *Analyzer) cfgInScratch(word string) bool {
	t := expandUser(substVars(a.cfgExpand(word), a.vars))
	if t == "" || strings.ContainsAny(t, "$`*?[{") || (!strings.HasPrefix(t, "/") && !a.ccwdKnown) {
		return false
	}
	if !strings.HasPrefix(t, "/") {
		t = pyJoin(a.ccwd, t)
	}
	return inScratchpad(pyRealpath(t))
}

// gitRunners is a port of Analyzer.git_runners (T-0908): a coder's git may run a command through submodule foreach,
// rebase -x/--exec, bisect run, difftool -x/--extcmd and the filter-branch filter strings (T-1138). The inner command
// is checked as bash -c <inner> would be; a missing, dynamic or unparseable inner command is refused. Coder only.
func (a *Analyzer) gitRunners(rest []string, depth int) error {
	if a.Role != "coder" {
		return nil
	}
	i := 0
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		if in(GitValueOpts, rest[i]) || rest[i] == "--attr-source" {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(rest) {
		return nil
	}
	sub, args := rest[i], rest[i+1:]
	switch sub {
	case "submodule", "bisect":
		j := 0
		for j < len(args) && strings.HasPrefix(args[j], "-") {
			j++
		}
		if j >= len(args) {
			return nil
		}
		word := args[j]
		if IsDynamic(word, true) || hasGlob(word) {
			return blockf("git " + sub + " " + word + ": the " + sub + " subcommand is dynamic and could run a command; write it literally")
		}
		want := "foreach"
		if sub == "bisect" {
			want = "run"
		}
		if word != want {
			return nil
		}
		inner := append([]string(nil), args[j+1:]...)
		if sub == "submodule" {
			for len(inner) > 0 && (inner[0] == "--recursive" || inner[0] == "--quiet" || inner[0] == "-q") {
				inner = inner[1:]
			}
		}
		if len(inner) > 0 && inner[0] == "--" {
			inner = inner[1:]
		}
		return a.gitInner("git "+sub+" "+word, inner, depth, sub == "bisect")
	case "rebase":
		return a.gitExecOpts(sub, args, 'x', "--exec", "XsCS", "", "", []string{"--onto", "--strategy", "--strategy-option",
			"--whitespace", "--empty", "--trailer"}, depth)
	case "difftool":
		// T-1143: difftool reads a value only for its own -t and -x. Any other short option goes to git diff whole,
		// and the word after it is read again by difftool, so -O, -S and -G end their group without taking it.
		return a.gitExecOpts(sub, args, 'x', "--extcmd", "t", "OSG", "dyg", []string{"--tool"}, depth)
	case "filter-branch":
		return a.gitFilterBranch(args, depth)
	}
	return nil
}

// filterBranchCmds are the filter-branch options whose value the script evaluates as shell code.
var filterBranchCmds = set("--setup", "--env-filter", "--tree-filter", "--index-filter", "--parent-filter",
	"--msg-filter", "--commit-filter", "--tag-name-filter")

// filterBranchStdin lists the filters that the script feeds commit data on stdin, and --setup, which reads the
// caller's stdin.
var filterBranchStdin = set("--setup", "--msg-filter", "--commit-filter", "--parent-filter", "--tag-name-filter")

// filterBranchState lists the commands that change the shell all later filters run in: an alias renames a command,
// git-sh-setup's helpers eval a variable.
var filterBranchState = set("alias", "unalias", "git_editor", "git_pager")

// filterBranchShell checks the parsed commands of one filter for what would carry into the filters the script runs
// after it in the same shell, and, in a filter that reads stdin, for an interpreter that would run that input.
func filterBranchShell(name, val string) error {
	refuse := func(what, why string) error {
		return blockf("git filter-branch " + name + " " + pyRepr(val) + ": " + what + why)
	}
	lower := func(w string) bool { // the script keeps its own state in lower-case variables
		n, _, _ := strings.Cut(w, "=")
		n = strings.TrimSuffix(n, "+")
		return n != "" && (n[0] == '_' || n[0] >= 'a' && n[0] <= 'z') && IsAssign(n+"=")
	}
	const setsVar = " sets a lower-case shell variable, which can replace a filter the script runs later; " +
		"use an upper-case name"
	for _, seg := range Segments(val) {
		words := r2SegmentWords(RuneSlice(val, seg.Start, seg.End))
		for len(words) > 0 && (IsAssign(words[0]) || in(Reserved, words[0]) && words[0] != "for" && words[0] != "select" ||
			words[0] == "command" || words[0] == "builtin" || words[0] == "exec" || words[0] == "eval" || words[0] == "env") {
			if IsAssign(words[0]) && lower(words[0]) {
				return refuse(words[0], setsVar)
			}
			if n, _, _ := strings.Cut(words[0], "="); IsAssign(words[0]) && (n == "GIT_EDITOR" || n == "GIT_PAGER") {
				return refuse(n, " is evaluated by the helpers in the script's shell; write the command out")
			}
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		cmd, rest := words[0], words[1:]
		var targets []string
		switch {
		case cmd == "for" || cmd == "select":
			targets = rest[:min(1, len(rest))]
		case cmd == "read":
			for _, w := range rest {
				if !strings.HasPrefix(w, "-") {
					targets = append(targets, w)
				}
			}
		case cmd == "getopts" && len(rest) > 1:
			targets = rest[1:2]
		case in(Declarers, cmd) || cmd == "unset":
			targets = rest
		}
		for _, w := range targets {
			if lower(w) {
				return refuse(cmd+" "+w, setsVar)
			}
		}
		if in(filterBranchState, cmd) {
			return refuse(cmd, " in a filter changes the shell the later filters run in; write the command out")
		}
		if !in(filterBranchStdin, name) {
			continue
		}
		base := filepath.Base(cmd)
		if in(Shells, base) || pythonName(base) || inlineInterpFamily(base) != "" || interpOpts[base].code != nil ||
			base == "xargs" || base == "parallel" || base == "busybox" || cmd == "." || cmd == "source" {
			return refuse(cmd, " could run the data the filter reads on stdin; use a command that only edits text")
		}
		for _, w := range rest {
			if w == "/dev/stdin" || w == "/dev/fd/0" || w == "/proc/self/fd/0" {
				return refuse(cmd+" "+w, " could run the data the filter reads on stdin; use a command that only edits text")
			}
		}
	}
	return nil
}

// filterBranchOrder is the order in which git-filter-branch.sh runs its filters.
var filterBranchOrder = []string{"--setup", "--env-filter", "--tree-filter", "--index-filter", "--parent-filter",
	"--msg-filter", "--commit-filter", "--tag-name-filter"}

// gitFilterBranch checks each filter-branch filter string as an inner command (T-1138). It follows the option loop
// of git-filter-branch.sh: -f, --force, --prune-empty and --remap-to-ancestor take no value, every other option takes
// the next word, and the first word that is not an option ends the options. A dynamic option word could become a
// filter, so it is refused.
func (a *Analyzer) gitFilterBranch(args []string, depth int) error {
	filters := map[string]string{}
	k := 0
scan:
	for k < len(args) {
		tok := args[k]
		k++
		if IsDynamic(tok, true) || hasGlob(tok) {
			return blockf("git filter-branch " + pyRepr(tok) + ": the option is dynamic and could be a filter that runs a command; write it literally")
		}
		if tok == "--" || !strings.HasPrefix(tok, "-") {
			break scan
		}
		if tok == "-f" || tok == "--force" || tok == "--prune-empty" || tok == "--remap-to-ancestor" {
			continue
		}
		name, val, hasEq := strings.Cut(tok, "=")
		if !hasEq {
			val = ""
			if k < len(args) {
				val = args[k]
				k++
			}
		}
		// The words arrive with their quotes removed, so a glob the shell expands cannot be told from a quoted one. A
		// glob in a value could become other words or a file name that the script runs, so every glob is refused.
		isCmd := in(filterBranchCmds, name)
		if IsDynamic(val, true) || hasGlob(val) {
			return blockf("git filter-branch " + name + " " + pyRepr(val) + ": the value is dynamic and could become a " +
				"filter that runs a command; write it literally")
		}
		if !isCmd {
			continue
		}
		if val == "" {
			return a.gitInner("git filter-branch "+name, nil, depth, false)
		}
		if err := filterBranchShell(name, val); err != nil {
			return err
		}
		if err := a.filterBranchInner(name, val, depth); err != nil {
			return err
		}
		filters[name] = val
	}
	// The script evals the filters one after another in one shell, so a cd in one carries into the next filter and
	// into the next commit: they are checked as one script in the order the script runs them, with the per-commit
	// filters twice. They run in its temporary directory, not here, so relative paths are not resolved.
	var loop []string
	for _, name := range filterBranchOrder[1 : len(filterBranchOrder)-1] {
		if v, ok := filters[name]; ok {
			loop = append(loop, v)
		}
	}
	var parts []string
	if v, ok := filters["--setup"]; ok {
		parts = append(parts, v)
	}
	parts = append(append(parts, loop...), loop...)
	if v, ok := filters["--tag-name-filter"]; ok {
		parts = append(parts, v)
	}
	if len(parts) == 0 {
		return nil
	}
	return a.filterBranchInner("filter", strings.Join(parts, "\n"), depth)
}

// filterBranchInner checks one filter script as an inner command run in the script's temporary directory.
func (a *Analyzer) filterBranchInner(name, script string, depth int) error {
	// The filters run in the script's shell, not the caller's: nothing they set or cd into is kept here.
	ccwd, known, unres, gcwd, gdyn := a.ccwd, a.ccwdKnown, a.cwdUnres, a.gcwd, a.gdyn
	vars := make(map[string]string, len(a.vars))
	for k, v := range a.vars {
		vars[k] = v
	}
	a.ccwdKnown, a.cwdUnres = false, true
	err := a.gitInner("git filter-branch "+name, []string{script}, depth, false)
	a.ccwd, a.ccwdKnown, a.cwdUnres, a.gcwd, a.gdyn, a.vars = ccwd, known, unres, gcwd, gdyn, vars
	return err
}

func (a *Analyzer) gitInner(what string, words []string, depth int, quote bool) error {
	if len(words) == 0 {
		return blockf(what + " without a command: the inner command cannot be inspected; give it a literal command")
	}
	for _, w := range words {
		if IsDynamic(w, true) {
			return blockf(what + " " + pyRepr(w) + ": the inner command is built from an expansion and cannot be inspected")
		}
	}
	inner := strings.Join(words, " ")
	if quote {
		parts := make([]string, len(words))
		for i, w := range words {
			parts[i] = shlex.Quote(w)
		}
		inner = strings.Join(parts, " ")
	}
	if err := a.script(inner, depth+1); err != nil {
		var b *Block
		var gb *GitBlock
		if errors.As(err, &b) || errors.As(err, &gb) {
			return err
		}
		return blockf(what + ": the inner command cannot be parsed (" + err.Error() + ")")
	}
	return nil
}

// gitExecOpts finds the exec option of sub. valued lists the short options whose value ends their group or, at the
// end of it, takes the next word; ends lists short options that end their group without taking a word. When known is
// not empty, a short option outside known, valued and short makes git pass the rest of the group on unread, so an
// exec letter after it takes no word: its value is checked, and the next word is still read as an option, and a
// value letter after it takes no word either. longValued lists long options that take the next word as their value:
// that word is read the same unread way, so a value like -t cannot make the scan skip a real exec option after it.
func (a *Analyzer) gitExecOpts(sub string, args []string, short byte, long, valued, ends, known string, longValued []string,
	depth int) error {
	k := 0
	valueNext := false
	for k < len(args) {
		tok := args[k]
		k++
		isValue := valueNext
		valueNext = false
		if tok == "--" && !isValue {
			return nil
		}
		if strings.HasPrefix(tok, "--") {
			name, val, hasEq := strings.Cut(tok, "=")
			if !hasEq && len(name) > 2 && !isValue {
				for _, lv := range longValued {
					if strings.HasPrefix(lv, name) {
						valueNext = true
					}
				}
			}
			if len(name) > 2 && strings.HasPrefix(long, name) {
				if !hasEq {
					if k < len(args) {
						val = args[k]
						if !isValue {
							k++
						}
					} else {
						val = ""
					}
				}
				words := []string(nil)
				if val != "" {
					words = []string{val}
				}
				if err := a.gitInner("git "+sub+" "+long, words, depth, false); err != nil {
					return err
				}
			}
			continue
		}
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			unread := isValue
			for n := 1; n < len(tok); n++ {
				c := tok[n]
				if c == short {
					val := tok[n+1:]
					if val == "" {
						if k < len(args) {
							val = args[k]
							if !unread {
								k++
							}
						} else {
							val = ""
						}
					}
					words := []string(nil)
					if val != "" {
						words = []string{val}
					}
					if err := a.gitInner("git "+sub+" -"+string(short), words, depth, false); err != nil {
						return err
					}
					break
				}
				if strings.ContainsRune(valued, rune(c)) {
					if n == len(tok)-1 && c != 'S' && !unread {
						k++
					}
					break
				}
				if strings.ContainsRune(ends, rune(c)) {
					break
				}
				if known != "" && !strings.ContainsRune(known, rune(c)) {
					unread = true
				}
			}
			continue
		}
	}
	return nil
}

var xargsGitForbidden = set("push", "send-pack", "http-push", "subtree")

// xargsGit is a port of Analyzer.xargs_git (T-0799, T-1035).
func (a *Analyzer) xargsGit(gargs []string) error {
	i := 0
	for i < len(gargs) && strings.HasPrefix(gargs[i], "-") {
		cv := ""
		if gargs[i] == "-c" && i+1 < len(gargs) {
			cv = gargs[i+1]
		} else if strings.HasPrefix(gargs[i], "-c") && !strings.HasPrefix(gargs[i], "--") && len(gargs[i]) > 2 {
			cv = gargs[i][2:]
		}
		if cv != "" && reGitAliasAssign.MatchString(cv) {
			return blockf("xargs git -c alias.<x>=...: the alias could expand to config or push with arguments from stdin; " +
				"run git directly")
		}
		if gargs[i] == "-C" || gargs[i] == "-c" || gargs[i] == "--git-dir" || gargs[i] == "--work-tree" ||
			gargs[i] == "--namespace" || gargs[i] == "--exec-path" {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(gargs) || !reGitSubcommand.MatchString(gargs[i]) || in(xargsGitForbidden, gargs[i]) {
		return blockf("xargs git: the subcommand would come from stdin or could be push; coders push only " +
			"`git push origin HEAD:factory/<task id>` as the whole command: write `git <subcommand> ...` directly")
	}
	if gargs[i] == "config" {
		cargs := gargs[i+1:]
		flags, pos, parsed := configParse(cargs)
		explicit := parsed && (anyInFlags(flags, configActionFlags) || firstPos(pos, "get", "list"))
		mainOK := anyInSlice(cargs, gitConfigReadOnly) && !anyInSlice(cargs, ConfigWrite)
		if !(mainOK && explicit && configIsRead(cargs)) {
			return blockf("xargs git config: stdin adds arguments, so only a read with an explicit action (`--get`, " +
				"`--get-all`, `--get-regexp`, `--list`, `-l`) and exact options is allowed; run `git config` directly")
		}
	}
	sub := gargs[i]
	if sub == "rebase" || sub == "difftool" {
		return blockf("xargs git " + sub + ": stdin adds arguments, so the -x/--exec command cannot be inspected; run git " + sub + " directly")
	}
	if sub == "filter-branch" {
		return blockf("xargs git filter-branch: stdin adds arguments, so a filter command cannot be inspected; run git filter-branch directly")
	}
	if sub == "submodule" || sub == "bisect" {
		run := "foreach"
		if sub == "bisect" {
			run = "run"
		}
		word := ""
		found := false
		for _, w := range gargs[i+1:] {
			if !strings.HasPrefix(w, "-") {
				word = w
				found = true
				break
			}
		}
		if !found || !reGitSubcommand.MatchString(word) || word == run {
			return blockf("xargs git " + sub + ": stdin adds arguments, so without a literal subcommand other than " + run + " the inner " +
				"command cannot be inspected; run git " + sub + " directly")
		}
	}
	return a.gitPushPin(gargs)
}

func anyInFlags(flags []string, s map[string]struct{}) bool {
	for _, f := range flags {
		if in(s, f) {
			return true
		}
	}
	return false
}

func anyInSlice(ss []string, s map[string]struct{}) bool {
	for _, x := range ss {
		if in(s, x) {
			return true
		}
	}
	return false
}

func firstPos(pos []string, want ...string) bool {
	if len(pos) == 0 {
		return false
	}
	for _, w := range want {
		if pos[0] == w {
			return true
		}
	}
	return false
}

// gitPinFlags is worker-guard.py:GIT_PIN_FLAGS (options allowed on any coder git invocation).
var gitPinFlags = set("-p", "--paginate", "-P", "--no-pager", "--no-replace-objects", "--bare", "--literal-pathspecs",
	"--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs", "--no-optional-locks",
	"--no-lazy-fetch", "--no-advice", "--html-path", "--man-path", "--info-path", "--version",
	"--help", "-v", "-h")

func gitPinConfigValue(tok string, rest []string, i int) string {
	if tok == "-c" && i+1 < len(rest) {
		return rest[i+1]
	}
	if len(tok) > 2 && strings.HasPrefix(tok, "-c") && !strings.HasPrefix(tok, "--") {
		return tok[2:]
	}
	return ""
}

func gitPinConfigEnvKey(tok string, rest []string, i int) string {
	if strings.HasPrefix(tok, "--config-env=") {
		return tok[len("--config-env="):]
	}
	if tok == "--config-env" && i+1 < len(rest) {
		return rest[i+1]
	}
	return ""
}

func gitPinAttachedC(o string) bool {
	return len(o) > 2 && strings.HasPrefix(o, "-c") && !strings.HasPrefix(o, "--")
}

// gitPushPin is a port of Analyzer.git_push_pin (T-0689, T-0743): a coder's only allowed push is `git push origin
// HEAD:factory/<own task id>`; the task id comes from FACTORY_AGENT (coder-t-NNNN). No other remote, URL, refspec,
// force/--all/--mirror/--tags/--delete or option; no -c / --git-dir overrides; an unknown own task id refuses. The
// own worktree is the one recorded for the task in the factory DB: with no DB file it cannot be resolved (refuse);
// with one, the guard export's task_worktrees row names it (no row: refuse).
func (a *Analyzer) gitPushPin(rest []string) error {
	if a.Role != "coder" {
		return nil
	}
	i := 0
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		if rest[i] != "-C" && containsStr(rest[i+1:], "push") {
			return blockf("git " + rest[i] + " before push: coder pushes take no git option except -C")
		}
		if cv := gitPinConfigValue(rest[i], rest, i); cv != "" && reGitAliasPushPin.MatchString(cv) {
			return blockf("git -c alias.<x>=...push/send-pack...: an alias can hide a push; coders push only " +
				"`git push origin HEAD:factory/<task id>`")
		}
		if cv := gitPinConfigValue(rest[i], rest, i); cv != "" && reLiveRemoteCfg.MatchString(cv) {
			return blockf("git -c remote.<name>.url=...: cannot override the shared origin for push (T-1200)")
		}
		if ce := gitPinConfigEnvKey(rest[i], rest, i); ce != "" && reGitAliasAssign.MatchString(ce) {
			return blockf("git --config-env alias.<x>=<VAR>: the alias value comes from the environment and could be a push or send-pack; " +
				"coders push only `git push origin HEAD:factory/<task id>`")
		}
		o := rest[i]
		if !strings.Contains(o, "=") && !gitPinAttachedC(o) && !in(gitPinFlags, o) &&
			o != "-C" && o != "-c" && o != "--git-dir" && o != "--work-tree" && o != "--namespace" && o != "--exec-path" {
			return blockf("git " + o + ": coders may use only known git options here; write the command without it")
		}
		if rest[i] == "-C" || rest[i] == "-c" || rest[i] == "--git-dir" || rest[i] == "--work-tree" ||
			rest[i] == "--namespace" || rest[i] == "--exec-path" {
			i += 2
		} else {
			i++
		}
	}
	if i < len(rest) && (rest[i] == "send-pack" || rest[i] == "http-push" || (rest[i] == "subtree" && containsStr(rest[i+1:], "push"))) {
		return blockf("git " + rest[i] + " is a push by another name: coders push only `git push origin HEAD:factory/<task id>`")
	}
	if i < len(rest) && !literalSubcommand(rest[i]) { // T-0775
		return blockf("git " + rest[i] + ": coders may not hide the git subcommand behind a variable, expansion, brace or " +
			"glob word, array, $@/$1 or command substitution; write the literal subcommand (git status, git log ...)")
	}
	if i >= len(rest) || rest[i] != "push" {
		return nil
	}
	args := rest[i+1:]
	task, ok := coderTask(os.Getenv("FACTORY_AGENT"))
	if !ok {
		return blockf("git push: cannot tell this pane's task id (FACTORY_AGENT); ask your lead")
	}
	fac, ferr := factoryRemoteURL()
	if ferr != nil {
		return ferr
	}
	ownTask := task
	task = pushTask(ownTask) // the branch of a re-filed task; the worktree below stays this task's own
	ref := "HEAD:factory/" + task
	pushOK := len(args) == 2 && args[1] == ref && (args[0] == "origin" || (fac != "" && normalizePushURL(args[0]) == normalizePushURL(fac)))
	if !pushOK {
		return blockf("coders push exactly `git push origin HEAD:factory/" + task + "` (no other remote, refspec, " +
			"force, --all/--mirror/--tags/--delete or option)")
	}
	// fail closed: the whole Bash call must be the one push (optionally `-C <static path>`)
	if _, _, ok := wholePush(strings.TrimFunc(a.text, pyIsSpace), task, fac); !ok {
		return blockf("coders push exactly `git push origin HEAD:factory/" + task + "` as the whole command " +
			"(optionally `git -C <own worktree> push ...`): no prefix, env assignment, export, chain, wrapper or quoting")
	}
	// T-0743: the own worktree is the one recorded for this task in the factory DB (the guard export), not whatever
	// dir the pane sits in; the hook cwd and any -C target must be inside / equal to it. Unresolvable -> refuse.
	own, found, err := taskWorktree(ownTask)
	if err != nil {
		return err
	}
	if !found {
		return blockf("git push: cannot resolve the worktree recorded for " + ownTask + " in the factory DB; ask your lead")
	}
	cwd := pyRealpath(a.Cwd)
	if cwd != own && !strings.HasPrefix(cwd, own+"/") {
		return blockf("coders push exactly `git push origin HEAD:factory/" + task + "` from their own worktree " + own +
			"; this pane is in " + cwd + ": cd back to your worktree")
	}
	if dir, hasDir, _ := wholePush(strings.TrimFunc(a.text, pyIsSpace), task, fac); hasDir {
		tgt := dir
		if !strings.HasPrefix(dir, "/") {
			tgt = pyJoin(a.Cwd, dir)
		}
		if pyRealpath(tgt) != own {
			return blockf("coders push exactly `git push origin HEAD:factory/" + task + "`: `-C` must be this task's own " +
				"worktree " + own + ", not " + dir + "; drop -C or fix the path")
		}
	}
	return nil
}

// PushTaskVar is set by the runner on the session of a re-filed task (`task add --refile-of`): that task continues the
// old task's branch, so its one allowed push goes to factory/<that task>. Like FACTORY_AGENT it is read from the hook's
// own environment, which a command cannot change, and workers may not assign it.
const PushTaskVar = "FACTORY_PUSH_TASK"

var rePushTask = regexp.MustCompile(`^t-[0-9]+$`)

// pushTask is the task whose branch the pane of task `own` pushes.
func pushTask(own string) string {
	if v := os.Getenv(PushTaskVar); rePushTask.MatchString(v) {
		return v
	}
	return own
}

// coderTask is re.fullmatch(r"(?:claude-|cursor-)?coder-(t-\d+)(?:-a\d+)?", agent): the task id part.
func coderTask(agent string) (string, bool) {
	if r, ok := strings.CutPrefix(agent, "claude-"); ok {
		agent = r
	} else if r, ok := strings.CutPrefix(agent, "cursor-"); ok {
		agent = r
	}
	body, ok := strings.CutPrefix(agent, "coder-")
	if !ok || !strings.HasPrefix(body, "t-") {
		return "", false
	}
	body = body[2:]
	if body == "" {
		return "", false
	}
	i := 0
	for i < len(body) {
		c, n := utf8.DecodeRuneInString(body[i:])
		if !isDecimal(c) {
			break
		}
		i += n
	}
	if i == 0 {
		return "", false
	}
	digits, rest := body[:i], body[i:]
	if rest == "" {
		return "t-" + digits, true
	}
	if !strings.HasPrefix(rest, "-a") {
		return "", false
	}
	suffix := rest[2:]
	if suffix == "" {
		return "", false
	}
	for _, r := range suffix {
		if !isDecimal(r) {
			return "", false
		}
	}
	return "t-" + digits, true
}

// wholePush matches the coder's one allowed push command (T-0880, T-1200 factory URL).
func wholePush(text, task, fac string) (dir string, hasDir, ok bool) {
	if r, found := strings.CutPrefix(text, "uv run "); found {
		text = strings.TrimPrefix(r, "-- ")
	}
	rest, ok := strings.CutPrefix(text, "git")
	if !ok {
		return "", false, false
	}
	if r, found := strings.CutPrefix(rest, " -C "); found {
		j := 0
		for j < len(r) {
			c, n := utf8.DecodeRuneInString(r[j:])
			if !(isWord(c) || c == '.' || c == '/' || c == '-') {
				break
			}
			j += n
		}
		if j == 0 {
			return "", false, false
		}
		dir, hasDir, rest = r[:j], true, r[j:]
	}
	rest, ok = strings.CutPrefix(rest, " push ")
	if !ok {
		return "", false, false
	}
	wantTail := " HEAD:factory/" + task
	if !strings.HasSuffix(rest, wantTail) {
		return "", false, false
	}
	remote := strings.TrimSuffix(rest, wantTail)
	if remote == "origin" {
		return dir, hasDir, true
	}
	if fac != "" && remote == fac {
		return dir, hasDir, true
	}
	return "", false, false
}

// aliasAssign is re.match(r"(?i)alias\.[^=]+=", val); it returns val[6:].
func aliasAssign(val string) (string, bool) {
	rs := []rune(val)
	if len(rs) < 8 || !strings.EqualFold(string(rs[:6]), "alias.") {
		return "", false
	}
	for k := 6; k < len(rs); k++ {
		if rs[k] == '=' {
			return string(rs[6:]), k > 6
		}
	}
	return "", false
}

// gitHerdrInConfig is the loop at the end of the `git` branch of Analyzer.cmd.
func gitHerdrInConfig(rest []string) error {
	for j, x := range rest {
		if !strings.Contains(x, "herdr") {
			continue
		}
		prevC := j >= 1 && rest[j-1] == "-c"
		cfgBefore := false
		for _, y := range rest[:j] {
			if y == "config" {
				cfgBefore = true
			}
		}
		if prevC || cfgBefore || strings.HasPrefix(x, "-c") {
			return blockf("herdr in git config (alias/pager can run shell commands)")
		}
	}
	return nil
}

// literalSubcommand is re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", word).
func literalSubcommand(w string) bool {
	for i := 0; i < len(w); i++ {
		c := w[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || !strings.ContainsRune("._-", rune(c))) {
			return false
		}
	}
	return w != ""
}
