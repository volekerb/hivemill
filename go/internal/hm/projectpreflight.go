package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"factory/go/internal/shlex"
)

// A project's preflight (gap 7 of the flow study): before a pass dispatches a task of a project, the project's
// environment is checked for what a task session or the gate needs and cannot fix itself. The push token must carry the
// workflow scope when the base branch has .github/workflows, and every program the gate command calls must be on the
// gate's PATH. A project with a problem is not dispatched (Queue, BlockedPreflight), and `hivemill health` names it.

// preflightTTL is how long a passing preflight result holds before the next pass probes the project again; a failing
// one holds preflightFailTTL, so the owner's fix unblocks dispatch within minutes.
const (
	preflightTTL     = time.Hour
	preflightFailTTL = 5 * time.Minute
)

// preflightMeta is the meta key of a project's cached preflight result.
func preflightMeta(project string) string { return "preflight:" + project }

type preflightResult struct {
	At       string   `json:"at"`
	Gate     string   `json:"gate"`
	Problems []string `json:"problems"`
}

// projectPreflight is ProjectPreflight cached in meta for preflightTTL, and probed again at once when the gate changes.
// A project without a row (or a store that is not SQLite) has nothing to check.
func (r *Runner) projectPreflight(project string, now time.Time) []string {
	s, err := r.sq()
	if err != nil || project == "" {
		return nil
	}
	ps, err := s.Projects()
	if err != nil {
		return nil
	}
	i := slices.IndexFunc(ps, func(p Project) bool { return p.ID == project })
	if i < 0 {
		return nil
	}
	gates := r.preflightGates(project)
	// the tool check reads this process's PATH: a probe from another PATH is a different result
	// one row per project whichever process probes: a key on the caller's PATH would make the runner, health and obs
	// probe again on every call and overwrite each other
	key := strings.Join(gates, "\n")
	var c preflightResult
	if json.Unmarshal([]byte(r.Store.Meta(preflightMeta(project))), &c) == nil && c.Gate == key {
		ttl := preflightTTL
		if len(c.Problems) > 0 {
			ttl = preflightFailTTL
		}
		if at, err := time.Parse(time.RFC3339, c.At); err == nil && now.Sub(at) >= 0 && now.Sub(at) < ttl {
			return c.Problems
		}
	}
	problems := r.ProjectPreflight(ps[i])
	if b, err := json.Marshal(preflightResult{At: now.UTC().Format(time.RFC3339), Gate: key, Problems: problems}); err == nil {
		_ = r.Store.SetMeta(preflightMeta(project), string(b))
	}
	return problems
}

// preflightGates are the gate commands of a project: gate_cmd, and pr_gate_cmd when it differs.
// gatePath is where the gate finds its tools: the runner's clean PATH, then the session PATH (~/.local/bin first)
// a Stop-hook gate runs with.
func (r *Runner) gatePath() string {
	return envValue(cleanEnv(), "PATH") + string(os.PathListSeparator) + sessionPath(r.Env.UserHome)
}

func (r *Runner) preflightGates(project string) []string {
	var out []string
	if cmd, _, err := r.readProjectGate(project); err == nil && strings.TrimSpace(cmd) != "" {
		out = append(out, cmd)
	}
	// the PR gate runs only for a project without CI checks (gate.go)
	if none, _ := r.ciMode(project); !none {
		return out
	}
	if cmd, _, err := r.readPRGate(project); err == nil && strings.TrimSpace(cmd) != "" && !slices.Contains(out, cmd) {
		out = append(out, cmd)
	}
	return out
}

// ProjectPreflight probes a project's environment and returns each missing item, worded for the owner (none = ready).
// A probe that cannot tell (no origin ref, gh failing, a token without a scopes header) reports nothing, so a passing
// project is never held on a guess. With session machines other than this one configured, a task's gate and push run
// there, so this runner's PATH and gh login prove nothing: the preflight checks nothing then.
func (r *Runner) ProjectPreflight(p Project) []string {
	if len(r.otherMachines()) > 0 {
		return nil
	}
	var out []string
	if why := r.preflightTokenScope(p); why != "" {
		out = append(out, why)
	}
	path := r.gatePath()
	var seen []string
	for _, gate := range r.preflightGates(p.ID) {
		for _, tool := range gateTools(gate) {
			if slices.Contains(seen, tool) {
				continue
			}
			seen = append(seen, tool)
			if !onPath(tool, path) {
				out = append(out, fmt.Sprintf("gate tool `%s` is not on PATH (gate `%s`): install it on the runner", tool, gate))
			}
		}
	}
	return out
}

// preflightTokenScope names a push token without the workflow scope when the project's base branch has workflow
// files: GitHub refuses a push that changes one. It reads the scopes header of the token gh pushes with.
func (r *Runner) preflightTokenScope(p Project) string {
	// a project without a github.com repo pushes with some other credential
	if r.Tools.Git == nil || r.Tools.GH == nil || p.RepoPath == "" || strings.Count(p.GHRepo, "/") != 1 ||
		strings.Contains(strings.Split(p.GHRepo, "/")[0], ".") {
		return ""
	}
	s, err := r.sq()
	if err != nil {
		return ""
	}
	// task sessions push with a separate worker token, not the gh login probed here
	var roles string
	_ = s.db.QueryRow(`SELECT value FROM config WHERE key='worker_gh_roles'`).Scan(&roles)
	for _, role := range strings.Split(roles, ",") {
		if role = strings.TrimSpace(role); role == "coder" || role == "task" {
			return ""
		}
	}
	base := or(p.Base, "main")
	rc, listed, _ := r.Tools.Git(p.RepoPath, "ls-tree", "--name-only", "origin/"+base, "--", ".github/workflows")
	if rc != 0 || strings.TrimSpace(listed) == "" {
		return ""
	}
	rc, out, _ := r.Tools.GH("", "api", "-i", "user")
	if rc != 0 {
		return ""
	}
	scopes, ok := oauthScopes(out)
	if !ok || slices.Contains(scopes, "workflow") {
		return ""
	}
	return "push token lacks the `workflow` scope and the repo has .github/workflows: a push that changes a workflow file is refused (`gh auth refresh -s workflow`)"
}

// oauthScopes reads the X-OAuth-Scopes header of a `gh api -i` reply; ok is false when the reply has none (a
// fine-grained or app token, whose permissions the header does not list).
func oauthScopes(reply string) (scopes []string, ok bool) {
	for _, line := range strings.Split(reply, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			break // end of the headers
		}
		name, value, found := strings.Cut(line, ":")
		if !found || !strings.EqualFold(strings.TrimSpace(name), "X-OAuth-Scopes") {
			continue
		}
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				scopes = append(scopes, s)
			}
		}
		return scopes, true
	}
	return nil, false
}

// gateShellWords are bash keywords and builtins a gate command may start a command with; none needs PATH.
// The list is bash's `compgen -k` and `compgen -b`.
var gateShellWords = []string{"!", "{", "}", "[", "[[", "]]", ".", ":", "alias", "bg", "bind", "break", "builtin",
	"caller", "case", "cd", "command", "compgen", "complete", "compopt", "continue", "coproc", "declare", "dirs",
	"disown", "do", "done", "echo", "elif", "else", "enable", "esac", "eval", "exec", "exit", "export", "false", "fc",
	"fg", "fi", "for", "function", "getopts", "hash", "help", "history", "if", "in", "jobs", "kill", "let", "local",
	"logout", "mapfile", "popd", "printf", "pushd", "pwd", "read", "readarray", "readonly", "return", "select", "set",
	"shift", "shopt", "source", "suspend", "test", "then", "time", "times", "trap", "true", "type", "typeset", "ulimit",
	"umask", "unalias", "unset", "until", "wait", "while"}

// gateTools are the programs a gate command runs by name: the first word of each simple command, past variable
// assignments, redirections and shell keywords. Paths, words with an expansion and anything the lexer cannot read are
// left out: they are not looked up on PATH. A gate that defines a function or has a case statement is not read at
// all, as its words are not all commands.
func gateTools(cmd string) []string {
	if strings.ContainsAny(cmd, "$`[](){}#\n") || strings.Contains(cmd, "<<") {
		// only a plain command list is read: expansions, tests, subshells, groups, comments, newlines and heredocs
		// are too easy to misread, and a misread holds the whole project on a tool that does not exist
		return nil
	}
	toks, err := shlex.Script(cmd)
	if err != nil || slices.Contains(toks, "case") || slices.Contains(toks, "function") || slices.Contains(toks, "[[") {
		return nil
	}
	for _, t := range toks {
		// a gate that changes PATH or sources a file finds tools the runner's PATH does not
		if t == "exec" || t == "source" || strings.HasPrefix(t, "#") || t == "." || t == "export" || t == "eval" || strings.HasPrefix(t, "PATH=") || strings.HasPrefix(t, "PATH+=") ||
			strings.Contains(t, "=(") || t == "((" {
			return nil
		}
	}
	for i := 0; i+1 < len(toks); i++ {
		if strings.HasSuffix(toks[i], "=") && toks[i+1] == "(" {
			return nil // name=( array )
		}
		if toks[i] == "(" && toks[i+1] == ")" || strings.HasSuffix(toks[i], "()") {
			return nil // name() { ...; }
		}
	}
	var out []string
	start, redirect := true, false
	for _, t := range toks {
		switch {
		case t == "&&" || t == "||" || t == ";" || t == "|" || t == "&" || t == "|&" || t == "(" || t == ")" || t == ";;" ||
			t == "<(" || t == ">(" || t == "$(":
			start, redirect = true, false
			continue
		case strings.Trim(t, "<>&") == "" || strings.HasSuffix(t, ">") || strings.HasSuffix(t, "<"):
			redirect = true // the next word is a file or a descriptor, not a command
			continue
		case redirect:
			redirect = false
			continue
		case !start:
			continue
		case strings.Trim(t, "0123456789") == "":
			continue // the descriptor of a redirection (2>file)
		}
		if !strings.ContainsFunc(t, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }) {
			continue // punctuation the lexer keeps whole, such as (( or <(
		}
		if strings.HasPrefix(t, "-") {
			continue // an option of a prefix keyword (time -p)
		}
		if name, _, ok := strings.Cut(t, "="); ok && name != "" && !strings.ContainsAny(name, "/$") {
			continue // VAR=value before the command
		}
		if slices.Contains(gateShellWords, t) {
			if t == "then" || t == "do" || t == "else" || t == "if" || t == "while" || t == "until" || t == "!" ||
				t == "{" || t == "elif" || t == "time" || t == "exec" {
				continue // a command follows
			}
			start = false
			continue
		}
		start = false
		if strings.ContainsAny(t, "/$`*?~") || slices.Contains(out, t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// onPath reports whether an executable file named tool is in one of path's directories.
func onPath(tool, path string) bool {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			return true // resolves against the gate's worktree, not this process's directory: cannot tell
		}
		if fi, err := os.Stat(filepath.Join(dir, tool)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// envValue is the value of name in env ("" when unset).
func envValue(env []string, name string) string {
	for _, kv := range slices.Backward(env) {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// preflightCheck is `hivemill health`'s line for each configured project whose preflight fails.
func (r *Runner) preflightCheck(now time.Time) *OwnerAlert {
	var refs, lines []string
	for _, p := range csv(r.Store.Cfg("projects")) {
		problems := r.projectPreflight(p, now)
		if len(problems) == 0 {
			continue
		}
		refs = append(refs, p+": "+strings.Join(problems, "; "))
		for _, why := range problems {
			lines = append(lines, "  "+p+": "+why)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return &OwnerAlert{Kind: "hivemill-preflight", Ref: truncate("preflight failed, not dispatched: "+strings.Join(refs, " | "), 1500),
		Text: fmt.Sprintf("%d project(s) not dispatched until their preflight passes:\n%s", len(refs), strings.Join(lines, "\n"))}
}
