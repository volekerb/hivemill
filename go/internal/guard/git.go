package guard

import (
	"errors"
	"os"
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
		if i < len(rest) && (rest[i] == al.name || a.Role == "coder" && strings.EqualFold(rest[i], al.name)) { // git ignores the case of an alias name
			used = rest[i+1:]
		}
		if strings.HasPrefix(al.body, "!") {
			parts := []string{al.body[1:]}
			for _, u := range used {
				parts = append(parts, shlex.Quote(u))
			}
			bodies := []string{strings.Join(parts, " ")}
			if len(used) > 0 && (rest[i] != al.name || a.Role == "coder" && strings.Contains(al.body, "<<")) {
				// only the case differs, or the arguments hide that a here-string is the program: check the body alone too
				bodies = append(bodies, al.body[1:])
			}
			for _, b := range bodies {
				outer := a.inGitAlias
				a.inGitAlias = true
				restore := a.gitPinCarryAliases(rest[:min(i, len(rest))])
				err := a.script(b, depth+1)
				restore()
				a.inGitAlias = outer
				if err != nil {
					return err
				}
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
// rebase -x/--exec, bisect run and difftool -x/--extcmd. The inner command is checked as bash -c <inner> would be;
// a missing, dynamic or unparseable inner command is refused. Coder only.
func (a *Analyzer) gitRunners(rest []string, depth int) error {
	if a.Role != "coder" {
		return nil
	}
	i := 0
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		if rest[i] == "-C" || rest[i] == "-c" || rest[i] == "--git-dir" || rest[i] == "--work-tree" ||
			rest[i] == "--namespace" || rest[i] == "--exec-path" {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(rest) {
		return nil
	}
	if err := a.gitPinAliasRun(rest, i, depth); err != nil {
		return err
	}
	defer a.gitPinCarryAliases(rest[:i])()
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
		return a.gitExecOpts(sub, args, 'x', "--exec", "XsCS", depth)
	case "difftool":
		return a.gitExecOpts(sub, args, 'x', "--extcmd", "tOSG", depth)
	}
	return nil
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

func (a *Analyzer) gitExecOpts(sub string, args []string, short byte, long, valued string, depth int) error {
	k := 0
	for k < len(args) {
		tok := args[k]
		k++
		if tok == "--" {
			return nil
		}
		if strings.HasPrefix(tok, "--") {
			name, val, hasEq := strings.Cut(tok, "=")
			if len(name) > 2 && strings.HasPrefix(long, name) {
				if !hasEq {
					if k < len(args) {
						val = args[k]
						k++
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
			for n := 1; n < len(tok); n++ {
				c := tok[n]
				if c == short {
					val := tok[n+1:]
					if val == "" {
						if k < len(args) {
							val = args[k]
							k++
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
					if n == len(tok)-1 && c != 'S' {
						k++
					}
					break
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
	if i < len(gargs) && in(a.gitAliases, strings.ToLower(gargs[i])) {
		return blockf("xargs git " + gargs[i] + " runs an alias an outer git command sets: " + gitPinAliasAdvice)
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

const gitPinAliasAdvice = "the guard cannot read it, and an alias can hide a push; write the literal git command, " +
	"coders push only `git push origin HEAD:factory/<task id>`"

// gitPinKeyHidden reports whether the section of a git config key (the text before the first `.` or `=`) is built by
// the shell, so that the key could name an alias.
func gitPinKeyHidden(cfg string) bool {
	section := cfg
	if j := strings.IndexAny(cfg, ".="); j >= 0 {
		section = cfg[:j]
	}
	return strings.ContainsAny(section, "$`{*?[")
}

// gitPinAliasReadable refuses a `-c` config value that is, or could be, an alias whose body the coder push pin cannot
// read (T-1015, T-1049). cfg has its shell quoting already removed, so a `$` in it may be an expansion or an ANSI-C
// string: both refuse. An alias with a literal, harmless body stays allowed.
func (a *Analyzer) gitPinAliasReadable(cfg string) error {
	if gitPinKeyHidden(cfg) {
		return blockf("git -c with a key that is not literal: " + gitPinAliasAdvice)
	}
	if !reGitAliasAssign.MatchString(cfg) {
		return nil
	}
	key, body, _ := strings.Cut(cfg, "=")
	if strings.ContainsAny(key, "$`{*?[") {
		return blockf("git -c alias.<x> with a name that is not literal: " + gitPinAliasAdvice)
	}
	if shellBody, ok := strings.CutPrefix(body, "!"); ok { // gitPersist checks the commands of the body
		if gitPinNamedVar(shellBody) {
			return blockf("git -c alias.<x>=!... with a variable in the body: " + gitPinAliasAdvice)
		}
		if strings.ContainsAny(shellBody, "$`") && (a.inFile || !singleQuotedOnce(a.text, cfg)) { // a.text is not the file
			return blockf("git -c alias.<x>=!... with a parameter outside single quotes: " + gitPinAliasAdvice)
		}
		return nil
	}
	if strings.Contains(body, `\`) && strings.Contains(body, `"`) { // git and shlex split these differently
		return blockf("git -c alias.<x> with a backslash and double quotes in the body: " + gitPinAliasAdvice)
	}
	words, err := shlex.Split(body)
	if err != nil {
		return blockf("cannot parse git alias (" + err.Error() + ")")
	}
	if len(words) == 0 || strings.ContainsAny(body, "$`") {
		return blockf("git -c alias.<x> with a body that is empty or not literal: " + gitPinAliasAdvice)
	}
	if words[0] == "subtree" {
		for _, w := range words[1:] {
			if strings.ContainsAny(w, "{*?[") {
				return blockf("git -c alias.<x>=subtree ... with a word that is not literal: " + gitPinAliasAdvice)
			}
		}
	}
	for i := 0; i < len(words) && strings.HasPrefix(words[i], "-"); i++ {
		if reGitAliasAssign.MatchString(gitPinConfigValue(words[i], words, i)) {
			return blockf("git -c alias.<x> whose body sets another alias: " + gitPinAliasAdvice)
		}
		if gitPinBodyRunsConfig(gitPinConfigValue(words[i], words, i), gitPinConfigEnvKey(words[i], words, i)) {
			return blockf("git -c alias.<x> whose body sets a config key that runs a command: " + gitPinAliasAdvice)
		}
		if in(GitValueOpts, words[i]) {
			i++
		}
	}
	return a.gitPushPin(words) // git runs the body as its own arguments: the same options and subcommands refuse
}

// gitPinAliasRun checks the command git runs for a `-c` alias (T-1015): the body with the arguments given after the
// alias name, under the push pin and the runner check. sub is the index of the subcommand in rest. A `!` body is
// gitPersist's; an alias that leads to another alias of the same command is refused.
func (a *Analyzer) gitPinAliasRun(rest []string, sub, depth int) error {
	name := strings.ToLower(rest[sub])
	if in(a.gitAliases, name) { // git hands its `-c` settings to the git commands it starts
		return blockf("git " + rest[sub] + " runs an alias an outer git command sets: " + gitPinAliasAdvice)
	}
	bodies := gitPinAliasBodies(rest[:sub])
	if len(bodies) > 0 && gitPinAutocorrect(rest[:sub]) { // git can run an alias for a misspelled subcommand
		return blockf("git -c alias.<x> with -c help.autocorrect: " + gitPinAliasAdvice)
	}
	body, ok := bodies[name]
	if !ok || strings.HasPrefix(body, "!") {
		return nil
	}
	words, err := shlex.Split(body)
	if err != nil {
		return blockf("cannot parse git alias (" + err.Error() + ")")
	}
	words = append(words, rest[sub+1:]...)
	defer a.gitPinCarryAliases(rest[:sub])()
	i := 0
	for i < len(words) && strings.HasPrefix(words[i], "-") {
		if in(GitValueOpts, words[i]) {
			i++
		}
		i++
	}
	if i < len(words) {
		if _, chained := bodies[strings.ToLower(words[i])]; chained {
			return blockf("git -c alias.<x> whose body runs an alias: " + gitPinAliasAdvice)
		}
	}
	if err := a.gitPushPin(words); err != nil {
		return err
	}
	outer := a.inGitAlias
	a.inGitAlias = true // a command the body hands to a git runner is part of the alias
	err = a.gitRunners(words, depth)
	a.inGitAlias = outer
	return err
}

// gitPinBodyRunsConfig reports whether a `-c` value or `--config-env` key in an alias body sets a key that runs a
// command, so the command would not be inspected (T-1049).
func gitPinBodyRunsConfig(cfg, envKey string) bool {
	key := envKey
	if cfg != "" {
		k, v, _ := strings.Cut(cfg, "=")
		if strings.HasPrefix(strings.TrimSpace(v), "!") {
			return true
		}
		if in(gitPinPlainPagers, v) && strings.EqualFold(k, "core.pager") {
			return false // a literal pager the guard can read
		}
		key = k
	}
	if eq := strings.IndexByte(key, '='); eq >= 0 {
		key = key[:eq]
	}
	key = strings.ToLower(key)
	return key != "" && (in(GitCmdKeys, key) || strings.HasPrefix(key, "pager.") || strings.HasPrefix(key, "include") ||
		strings.HasSuffix(key, ".command") || strings.HasSuffix(key, ".program") || strings.HasSuffix(key, ".helper") ||
		strings.ContainsAny(key, "$`{*?["))
}

var gitPinPlainPagers = set("cat", "less", "more", "")

// gitPinAutocorrect reports whether opts set help.autocorrect, under which git may run an alias for an unknown
// subcommand the alias check never sees.
func gitPinAutocorrect(opts []string) bool {
	for i := 0; i < len(opts); i++ {
		key := gitPinConfigEnvKey(opts[i], opts, i)
		if cfg := gitPinConfigValue(opts[i], opts, i); cfg != "" {
			key = cfg
		}
		if k, _, _ := strings.Cut(key, "="); strings.EqualFold(k, "help.autocorrect") {
			return true
		}
	}
	return false
}

// gitPinAliasBodies maps each alias the `-c` options in opts set, in lower case, to its body.
func gitPinAliasBodies(opts []string) map[string]string {
	bodies := map[string]string{}
	for i := 0; i < len(opts); i++ {
		if cfg := gitPinConfigValue(opts[i], opts, i); reGitAliasAssign.MatchString(cfg) {
			key, body, _ := strings.Cut(cfg, "=")
			bodies[strings.ToLower(key[strings.IndexByte(key, '.')+1:])] = body
		}
		if in(GitValueOpts, opts[i]) {
			i++
		}
	}
	return bodies
}

// gitPinCarryAliases adds the aliases opts set to those known to the git commands this one starts, and returns the
// call that takes them off again.
func (a *Analyzer) gitPinCarryAliases(opts []string) func() {
	outer := a.gitAliases
	if bodies := gitPinAliasBodies(opts); a.Role == "coder" && len(bodies) > 0 {
		names := set()
		for n := range outer {
			names[n] = struct{}{}
		}
		for n := range bodies {
			names[n] = struct{}{}
		}
		a.gitAliases = names
	}
	return func() { a.gitAliases = outer }
}

// singleQuotedOnce reports whether text holds s once, as a whole single-quoted word, with nothing before it (a double
// quote, backslash, backtick, comment, `$'` or here-document) that could put those quotes inside another context: the
// shell then expands nothing in s.
func singleQuotedOnce(text, s string) bool {
	j := strings.Index(text, "'"+s+"'")
	if j < 0 || strings.Count(text, s) != 1 || strings.Contains(s, "'") {
		return false
	}
	pre := text[:j]
	return strings.Count(pre, "'")%2 == 0 && !strings.ContainsAny(pre, "\"\\`#$") && !strings.Contains(pre, "<<")
}

// gitPinNamedVar reports a `$NAME` or `${...}` in a shell alias body. The quoting is gone, so it may be the outer
// shell's value. Positional and special parameters (`$1`, `"$@"`) are how a readable body takes its arguments: they
// stay allowed.
func gitPinNamedVar(body string) bool {
	for i := 0; i+1 < len(body); i++ {
		if body[i] == '$' && (body[i+1] == '{' || body[i+1] == '_' || isASCIILetter(body[i+1])) {
			return true
		}
	}
	return false
}

// gitPinAliasSource refuses, for coders, the two alias forms gitPushPin does not see in git's own words (T-1015): an
// alias set through git's config environment variables, and a shell or interpreter in an alias body that takes its
// program from stdin. A here-document or here-string is text the guard scans as in the plain form: it stays allowed.
func (a *Analyzer) gitPinAliasSource(assigns, words []string, stdin stdinChannel) error {
	if a.Role != "coder" {
		return nil
	}
	names := append([]string(nil), assigns...)
	if len(words) > 0 && in(Declarers, pyBasename(words[0])) {
		names = append(names, words[1:]...)
	}
	if len(words) > 0 && in(gitPinVarSetters, words[0]) { // these set a variable from a value the guard does not follow
		for i, x := range words[1:] {
			if words[0] == "printf" { // printf sets only the variable -v names
				if attached, ok := strings.CutPrefix(x, "-v"); ok && i == 0 {
					x = attached
				} else if i != 1 || words[1] != "-v" {
					continue
				}
			}
			if gitPinConfigVar(x) {
				return blockf(words[0] + " " + x + " could set a git alias: " + gitPinAliasAdvice)
			}
		}
	}
	for _, x := range append(append([]string(nil), assigns...), words...) {
		if reGitPinExpandAssign.MatchString(x) {
			return blockf("an expansion that assigns a git config variable could set a git alias: " + gitPinAliasAdvice)
		}
	}
	for _, x := range names {
		name, val, ok := strings.Cut(x, "=")
		if !ok {
			if gitPinConfigVar(x) { // export NAME: something set the value before, out of the guard's sight
				return blockf("exporting " + x + " without its value could set a git alias: " + gitPinAliasAdvice)
			}
			continue
		}
		if gitPinConfigVar(val) { // a variable or nameref that holds the name sets it indirectly
			return blockf(name + " names " + val + ", which could set a git alias: " + gitPinAliasAdvice)
		}
		name, appended := strings.CutSuffix(name, "+")
		loadsAlias := reGitAliasAssign.MatchString(val) || strings.HasPrefix(strings.ToLower(val), "include")
		hidden := false
		switch {
		case strings.ContainsAny(name, "$`{"): // export "$N=..." and brace words that build the name
			hidden = strings.Contains(name, "GIT_CONFIG") || loadsAlias ||
				gitPinKeyHidden(val) && reXargsGitToken.MatchString(a.text+"\n"+a.fileSrc) // the variable ends with the call
		case strings.HasPrefix(name, "GIT_CONFIG_KEY_"):
			hidden = appended || gitPinKeyHidden(val) || loadsAlias
		case name == "GIT_CONFIG_PARAMETERS":
			plain := strings.ToLower(strings.NewReplacer("'", "", `"`, "", `\`, "").Replace(val))
			hidden = appended || strings.ContainsAny(val, "$`{") || strings.Contains(plain, "alias.") ||
				strings.Contains(plain, "include.") || strings.Contains(plain, "includeif.")
		}
		if hidden {
			return blockf(name + " that sets, or could set, a git alias: " + gitPinAliasAdvice)
		}
	}
	unread := len(stdin.hs) == 0 || stdin.replaced || anyOf(stdin.hs, func(t string) bool { return strings.ContainsAny(t, "$`") })
	if a.inGitAlias && unread && len(words) > 0 && readsProgramFromStdin(pyBasename(words[0]), words[1:]) {
		return blockf(pyBasename(words[0]) + " in a git alias body takes its program from stdin: " + gitPinAliasAdvice)
	}
	return nil
}

// interactiveInterp reports whether python, pypy, lua or node gets -i: stdin is then read as code after the script, or
// instead of it. Words after the script, or after python's -m or -c, belong to the program.
func interactiveInterp(name string, args []string) bool {
	value, last := "elr", "" // options that take a value; last: the rest of the line is the program's
	if strings.HasPrefix(name, "py") {
		value, last = "WX", "mc"
	}
	for i := 0; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		if args[i] == "--interactive" {
			return true
		}
		if strings.HasPrefix(args[i], "--") {
			continue
		}
		for k := 1; k < len(args[i]); k++ {
			c := args[i][k]
			if c == 'i' {
				return true
			}
			if strings.IndexByte(last, c) >= 0 {
				return false
			}
			if strings.IndexByte(value, c) >= 0 {
				if k+1 == len(args[i]) {
					i++ // the value is the next word
				}
				break
			}
		}
	}
	return false
}

// gitPinConfigVar reports whether x starts with the name of a variable that gives git a config key.
func gitPinConfigVar(x string) bool {
	return strings.HasPrefix(x, "GIT_CONFIG_KEY_") || strings.HasPrefix(x, "GIT_CONFIG_PARAMETERS")
}

// reGitPinExpandAssign matches an expansion that assigns such a variable: the := and = forms inside braces.
var reGitPinExpandAssign = regexp.MustCompile(`\$\{(?:GIT_CONFIG_KEY_[A-Za-z0-9_]*|GIT_CONFIG_PARAMETERS):?=`)

// programUnread reports whether a program file operand is stdin, or holds an expansion that can name it.
func programUnread(x string) bool {
	return x == "-" || strings.ContainsAny(x, "$`") || x != "" && rePTStdinPath.MatchString(ptNormpath(x))
}

// scriptFromParam reports whether the script file an interpreter runs is a parameter of the alias, which can be `-`.
// Options it does not know may take a value, so after one any parameter counts.
func scriptFromParam(name string, args []string) bool {
	if strings.HasPrefix(name, "nodejs") {
		name = "node"
	}
	si, _, unknown := InterpArgs(name, args)
	if unknown {
		return anyOf(args, programUnread)
	}
	return si >= 0 && programUnread(args[si])
}

// otherInterpStdin is readsProgramFromStdin for the interpreters inlineCodeInterp leaves out (lua, php, deno, java).
func otherInterpStdin(name string, args []string) bool {
	if anyOf(args, func(x string) bool { return x == "-" || rePTStdinPath.MatchString(ptNormpath(x)) }) {
		return true
	}
	php := strings.HasPrefix(name, "php")
	for i, x := range args {
		if php && (x == "-f" || x == "-F") && i+1 < len(args) {
			return programUnread(args[i+1])
		}
	}
	if si, ci, unknown := InterpArgs(name, args); !unknown {
		if si < 0 && ci < 0 {
			return true
		}
		if php && ci >= 0 { // the words after php -r are data
			return false
		}
	}
	afterOpt, program := false, false // the word before is an option that may take this one; it names the program
	operand := false
	for _, x := range args {
		if strings.HasPrefix(x, "-") {
			afterOpt, program = true, x == "-jar" || x == "-f" || x == "-m"
			continue
		}
		if programUnread(x) {
			return true
		}
		operand = true
		if x != "run" && (!afterOpt || program) {
			break
		}
		afterOpt = false
	}
	return !operand
}

// reShellName matches the shells of the rePrefixRunner family (mksh, yash, ksh93, tclsh8.6).
var reShellName = regexp.MustCompile(`^[A-Za-z0-9_.+\-]*sh[0-9.\-]*$`)

// reScriptFileName matches a script file (build.sh, x.bash), which is not a shell.
var reScriptFileName = regexp.MustCompile(`\.[a-z]*sh$`)

// stdinPyModules are the `python -m` modules that run the code stdin holds.
var stdinPyModules = set("code", "asyncio", "IPython", "ptpython", "bpython", "pdb")

// stdinRunners run each line of stdin as a command, or an editor script that can.
var stdinRunners = set("at", "batch", "ed", "ex", "gdb", "lldb", "dc", "ftp", "sftp", "lftp", "sqlite3")

// stdinREPLs read code from stdin unless their first word is a script or -c or -m with its value.
var stdinREPLs = set("ipython", "bpython", "ptpython", "ptipython", "irb", "pry", "ghci", "iex", "gnuplot", "octave", "m4",
	"R", "Rscript", "pwsh", "powershell", "swift", "osascript", "jshell", "kotlinc")

// replReadsStdin reports whether a stdinREPLs command reads its code from stdin.
func replReadsStdin(args []string) bool {
	if len(args) == 0 || programUnread(args[0]) || anyOf(args, func(x string) bool { return x == "-i" }) {
		return true
	}
	if args[0] == "-c" || args[0] == "-m" {
		return len(args) == 1 || args[0] == "-m" && in(stdinPyModules, args[1])
	}
	return strings.HasPrefix(args[0], "-")
}

// gitPinVarSetters set the variable a later word names.
var gitPinVarSetters = set("read", "printf", "mapfile", "readarray", "for", "select")

// xargsPassOn are the commands that run their own first argument: after xargs that argument can come from stdin.
var xargsPassOn = set("env", "nice", "nohup", "timeout", "command", "exec", "setsid", "stdbuf", "ionice", "time", "heavy")

// xargsPassOnOpts are the options of the xargsPassOn commands that wrapOptModels leaves out.
var xargsPassOnOpts = map[string]wrapOptModel{
	"command": {value: set(), flag: set("-p")},
	"setsid":  {value: set(), flag: set("-c", "-f", "-w", "--ctty", "--fork", "--wait")},
	"ionice":  {value: set("-c", "-n", "--class", "--classdata"), flag: set("-t", "--ignore")},
	"time":    {value: set("-f", "-o", "--format", "--output"), flag: set("-p", "-v", "-a", "-q", "--portability", "--verbose", "--append", "--quiet")},
}

// xargsOpts and parallelOpts are the options before the command word.
var xargsOpts = wrapOptModel{
	value: set("-I", "-J", "-n", "-P", "-d", "-L", "-s", "-E", "-a", "-R", "-S", "--max-args", "--max-procs",
		"--delimiter", "--max-chars", "--arg-file", "--process-slot-var"),
	flag: set("-0", "-r", "-t", "-p", "-x", "-o", "-i", "-e", "-l", "--null", "--no-run-if-empty", "--verbose",
		"--interactive", "--exit", "--open-tty", "--replace", "--eof", "--max-lines", "--show-limits"),
}

var parallelOpts = wrapOptModel{
	value: set("-j", "-P", "-n", "-N", "-L", "-I", "-d", "-a", "-C", "-S", "-s", "--jobs", "--max-procs", "--procs",
		"--max-args", "--max-replace-args", "--max-chars", "--delimiter", "--arg-file", "--joblog", "--results",
		"--timeout", "--delay", "--retries", "--halt", "--halt-on-error", "--colsep", "--tagstring", "--load",
		"--memfree", "--nice", "--workdir", "--wd", "--tmpdir", "--sshlogin", "--env", "--block", "--recstart",
		"--recend", "--arg-sep", "--arg-file-sep"),
	flag: set("-0", "-k", "-u", "-t", "-v", "-m", "-X", "-x", "-r", "-q", "--null", "--keep-order", "--ungroup",
		"--group", "--line-buffer", "--linebuffer", "--lb", "--verbose", "--xargs", "--no-run-if-empty", "--quote",
		"--bar", "--eta", "--progress", "--dry-run", "--dryrun", "--tag", "--pipe", "--silent", "--no-notice",
		"--will-cite", "--shuf", "--resume", "--resume-failed", "--files", "--plain"),
}

// skipOpts returns the index of the first word of args after the options of m, and false for an option m does not hold.
func skipOpts(m wrapOptModel, args []string) (int, bool) {
	for i := 0; i < len(args); i++ {
		x := args[i]
		long, _, hasVal := strings.Cut(x, "=")
		switch {
		case x == "--":
			return i + 1, true
		case !strings.HasPrefix(x, "-") || x == "-":
			return i, true
		case in(m.value, x):
			i++
		case in(m.flag, x):
		case strings.HasPrefix(x, "--") && hasVal && (in(m.value, long) || in(m.flag, long)):
		case !strings.HasPrefix(x, "--") && len(x) > 2 && (in(m.value, x[:2]) || in(m.flag, x[:2])): // -n4, -0r, -I%
			if in(m.flag, x[:2]) && in(m.value, "-"+x[len(x)-1:]) && !strings.HasPrefix(x, "-i") { // -0n 4
				i++
			}
		default:
			return i, false
		}
	}
	return len(args), true
}

// wordsRunStdin reports whether the command that xargs or parallel starts, cmd, is named by what stdin holds: only
// wrappers are left, the word is a replacement string (repl) or dynamic, or a wrapper option is not known.
func wordsRunStdin(cmd []string, repl string) bool {
	for len(cmd) > 0 {
		if f := strings.Fields(cmd[0]); len(f) > 1 { // parallel takes the whole command as one word
			cmd = append(f, cmd[1:]...)
		}
		w, name := cmd[0], pyBasename(cmd[0])
		if strings.ContainsAny(w, "{$`") || repl != "" && strings.Contains(w, repl) {
			return true
		}
		if !in(xargsPassOn, name) {
			return false
		}
		m, ok := wrapOptModels[name]
		if !ok {
			m = xargsPassOnOpts[name]
		}
		args := cmd[1:]
		if name == "nice" && len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' && allDigits(args[0][1:]) {
			args = args[1:]
		}
		k, known := skipOpts(m, args)
		if !known {
			return true
		}
		for name == "env" && k < len(args) && IsAssign(args[k]) {
			k++
		}
		if name == "timeout" {
			k++ // the duration
		}
		cmd = args[min(k, len(args)):]
	}
	return true
}

// xargsRunsStdin reports whether stdin names the command xargs or parallel starts. Without a command xargs runs echo,
// and parallel runs each line.
func xargsRunsStdin(m wrapOptModel, args []string, bare bool) bool {
	k, known := skipOpts(m, args)
	if !known {
		return true
	}
	if k >= len(args) || strings.HasPrefix(args[k], ":::") {
		return bare
	}
	repl := ""
	for i, x := range args[:k] {
		switch {
		case x == "-I" || x == "-J":
			repl = args[i+1]
		case strings.HasPrefix(x, "-I") || strings.HasPrefix(x, "-J") || strings.HasPrefix(x, "-i"):
			repl = x[2:]
		case strings.HasPrefix(x, "--replace="):
			repl = x[len("--replace="):]
		}
	}
	return wordsRunStdin(args[k:], repl)
}

// programFileOpt is the value of the option x when it names the program file: -f, also at the end of a cluster of
// short options, --file or --makefile (and -E or --exec for awk). next is the word after it.
func programFileOpt(x, next string, awk bool) string {
	if strings.HasPrefix(x, "--") {
		opt, val, hasVal := strings.Cut(x, "=")
		if opt != "--file" && opt != "--makefile" && !(awk && opt == "--exec") {
			return ""
		}
		if hasVal {
			return val
		}
		return next
	}
	letters := "f"
	if awk {
		letters = "fE"
	}
	k := strings.IndexAny(x, letters)
	if !strings.HasPrefix(x, "-") || k < 0 {
		return ""
	}
	if k+1 < len(x) {
		return x[k+1:]
	}
	return next
}

// readsProgramFromStdin reports whether a shell or interpreter called with these arguments runs what stdin holds.
func readsProgramFromStdin(name string, args []string) bool {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "--help") {
		return false
	}
	if reScriptFileName.MatchString(name) || name == "hash" {
		return false
	}
	if strings.HasPrefix(name, "python") && len(args) == 1 && args[0] == "-V" {
		return false
	}
	if in(stdinRunners, name) {
		return true
	}
	if in(stdinREPLs, trimDigitsDots(name)) {
		return replReadsStdin(args)
	}
	switch name {
	case "script": // without a command it starts a shell
		return !anyOf(args, func(x string) bool { return dashLetters(x, "c") || strings.HasPrefix(x, "--command") })
	case "vi", "vim", "nvim", "view": // ex mode reads its commands from stdin
		return anyOf(args, func(x string) bool { return dashLetters(x, "eE") })
	}
	if name == "parallel" {
		return xargsRunsStdin(parallelOpts, args, true)
	}
	if name == "xargs" {
		return xargsRunsStdin(xargsOpts, args, false)
	}
	if strings.HasPrefix(name, "python") || strings.HasPrefix(name, "pypy") || strings.HasPrefix(name, "lua") ||
		strings.HasPrefix(name, "node") {
		if interactiveInterp(name, args) {
			return true
		}
	}
	if inlineCodeInterp(name) {
		if scriptFromParam(name, args) {
			return true
		}
		if strings.HasPrefix(name, "python") && len(args) > 1 && args[0] == "-m" {
			return in(stdinPyModules, args[1])
		}
		if strings.HasPrefix(name, "python") && len(args) > 0 && len(args[0]) > 2 && strings.HasPrefix(args[0], "-m") {
			return in(stdinPyModules, args[0][2:])
		}
		return stdinProgram(name, args)
	}
	if name == "source" || name == "." {
		return len(args) > 0 && programUnread(args[0])
	}
	if in(Awks, name) || name == "make" || name == "gmake" || name == "sed" { // an option that names the program file
		for i, x := range args {
			next := ""
			if i+1 < len(args) {
				next = args[i+1]
			}
			val := programFileOpt(x, next, in(Awks, name))
			if programUnread(val) {
				return true
			}
		}
		return false
	}
	shell := in(Shells, name) || reShellName.MatchString(name)
	if !shell && (interpreterFull(name) || rePrefixRunner.MatchString(name)) { // no operand, or `-`
		return otherInterpStdin(name, args)
	}
	if !shell {
		return false
	}
	for i := 0; i < len(args); i++ {
		x := args[i]
		switch {
		case x == "-" || x == "--": // end of options: the next word is the script
			return i+1 >= len(args) || programUnread(args[i+1])
		case x == "--rcfile" || x == "--init-file":
			i++
		case strings.HasPrefix(x, "--"):
		case dashLetters(x, "c"):
			return false
		case dashLetters(x, "s"):
			return true
		case strings.HasPrefix(x, "-") || strings.HasPrefix(x, "+"):
			if strings.HasSuffix(x, "o") || strings.HasSuffix(x, "O") { // -o/-O <option name>
				i++
			}
		default:
			return programUnread(x)
		}
	}
	return true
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
		if err := a.gitPinAliasReadable(gitPinConfigValue(rest[i], rest, i)); err != nil {
			return err
		}
		if gitPinKeyHidden(gitPinConfigEnvKey(rest[i], rest, i)) {
			return blockf("git --config-env with a key that is not literal: " + gitPinAliasAdvice)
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
